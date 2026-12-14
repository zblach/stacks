// Package workspace discovers stacks under a root and loads each one twice: a resolved
// view from compose-go (what Compose will run) and a source view (what's in the file,
// with lines and comments). Every command reads the same Workspace.
package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/compose-spec/compose-go/v2/interpolation"
	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/compose-spec/compose-go/v2/types"
	"github.com/zblach/stacks/internal/composeconfig"
	"go.yaml.in/yaml/v3"
)

// Workspace is every stack under Root.
type Workspace struct {
	Root   string   `json:"root"`
	Stacks []*Stack `json:"stacks"`
}

// Stack is one directory under the root with a compose file.
type Stack struct {
	Name  string   `json:"name"`
	Dir   string   `json:"dir"`
	File  string   `json:"file"` // absolute path; empty when the directory has none
	Files []string `json:"-"`    // Compose files in merge order, including an override

	// Resolved is the compose-go project: interpolated, env_file merged. It holds
	// secrets: never print it. Nil when the stack doesn't load at all.
	Resolved *types.Project `json:"-"`
	// Partial is set when Resolved came from the fallback load without interpolation
	// (for example a required variable is unset). Facts from it are best effort.
	Partial bool    `json:"partial,omitempty"`
	Source  *Source `json:"-"`

	Settings        StackSettings              `json:"settings"`
	ServiceSettings map[string]ServiceSettings `json:"service_settings,omitempty"`
	ServiceOrder    []string                   `json:"services"` // file order
	Diagnostics     []Diagnostic               `json:"diagnostics,omitempty"`
}

// Enabled reports whether `all`, the default lint, the picker and update include it.
func (s *Stack) Enabled() bool { return !s.Settings.Disabled }

// Get returns the named stack, or nil.
func (w *Workspace) Get(name string) *Stack {
	for _, s := range w.Stacks {
		if s.Name == name {
			return s
		}
	}
	return nil
}

// Options control loading.
type Options struct {
	// Env replaces the process environment for Compose file selection and interpolation
	// (tests). Nil: os.Environ().
	Env []string
}

// Load discovers and loads every stack under root. A stack that fails to load is
// still returned, with diagnostics, so the workspace is always complete.
func Load(ctx context.Context, root string, opt Options) (*Workspace, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("stacks root: %w", err)
	}
	w := &Workspace{Root: root}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dir := filepath.Join(root, e.Name())
		files := composeconfig.Files(dir, opt.Env)
		if len(files) == 0 {
			continue // not a stack: the bash version skips these too
		}
		w.Stacks = append(w.Stacks, loadStack(ctx, e.Name(), dir, files, opt))
	}
	sort.Slice(w.Stacks, func(i, j int) bool { return w.Stacks[i].Name < w.Stacks[j].Name })
	return w, nil
}

// LoadStack loads one stack from file.
func LoadStack(ctx context.Context, name, dir, file string, opt Options) *Stack {
	files := composeconfig.Files(dir, opt.Env)
	if len(files) == 0 || files[0] != file {
		files = []string{file}
	}
	return loadStack(ctx, name, dir, files, opt)
}

// LoadStackFiles loads one stack from an explicit ordered list of Compose files.
// This is useful for commands that lint staged edits while preserving the same
// multi-file merge that Compose will use.
func LoadStackFiles(ctx context.Context, name, dir string, files []string, opt Options) *Stack {
	if len(files) == 0 {
		return &Stack{Name: name, Dir: dir}
	}
	return loadStack(ctx, name, dir, files, opt)
}

func loadStack(ctx context.Context, name, dir string, files []string, opt Options) *Stack {
	file := files[0]
	s := &Stack{Name: name, Dir: dir, File: file, Files: files}
	diag := func(level Level, rule string, pos Pos, msg string) {
		s.Diagnostics = append(s.Diagnostics, Diagnostic{Level: level, Rule: rule, Stack: name, Pos: pos, Message: msg})
	}

	_, err := os.ReadFile(file)
	if err != nil {
		diag(Error, "yaml/missing", Pos{}, err.Error())
		return s
	}
	src, err := ParseFiles(files)
	if err != nil {
		diag(Error, "yaml/parse", parseErrorPos(err), err.Error())
		return s
	}
	s.Source = src
	if n := src.Node("services"); n == nil || n.Kind != yaml.MappingNode {
		diag(Error, "compose/services", Pos{}, "no services map")
		return s
	}
	s.ServiceOrder = src.ServiceNames()

	// x-stacks from the source view, so disabled works even if the load below fails.
	var top any
	if n := src.Node("x-stacks"); n != nil {
		if err := n.Decode(&top); err == nil {
			top = normalize(top)
		}
	}
	var ds []Diagnostic
	s.Settings, ds = decodeStack(name, src, top)
	s.Diagnostics = append(s.Diagnostics, ds...)
	for _, svc := range s.ServiceOrder {
		n := src.Node("services", svc, "x-stacks")
		if n == nil {
			continue
		}
		var v any
		if err := n.Decode(&v); err != nil {
			continue
		}
		ss, ds := decodeService(name, svc, src, normalize(v))
		s.Diagnostics = append(s.Diagnostics, ds...)
		if s.ServiceSettings == nil {
			s.ServiceSettings = map[string]ServiceSettings{}
		}
		s.ServiceSettings[svc] = ss
	}

	proj, warnings, err := composeconfig.Load(ctx, name, composeconfig.LoadOptions{
		Dir: dir, Files: files, Env: opt.Env, Interpolate: true,
	})
	// compose-go warns once per reference, in map order: one finding per variable, sorted.
	unset := map[string]bool{}
	for _, w := range warnings {
		if m := reUnsetVar.FindStringSubmatch(w); m != nil {
			unset[m[1]] = true
		}
	}
	vars := make([]string, 0, len(unset))
	for v := range unset {
		vars = append(vars, v)
	}
	sort.Strings(vars)
	for _, v := range vars {
		pos := Pos{}
		for _, path := range files {
			if source, readErr := os.ReadFile(path); readErr == nil {
				pos = varPos(source, v)
				if pos.Line > 0 {
					break
				}
			}
		}
		diag(Warn, "compose/unset-variable", pos, v+" is not set; Compose uses an empty string")
	}
	if err != nil {
		s.resolveErrors(ctx, err, opt)
		// Best effort: load without interpolation or consistency checks, so facts
		// still see labels. Warnings from this pass are noise and dropped.
		proj, _, err = composeconfig.Load(ctx, name, composeconfig.LoadOptions{
			Dir: dir, Files: files, Env: opt.Env, Interpolate: false,
		})
		if err == nil {
			s.Partial = true
		}
	}
	s.Resolved = proj
	return s
}

// resolveErrors turns a failed load into every diagnostic it can, not just the
// first: compose-go joins interpolation errors, but stops at the first schema or
// consistency error, so those are recomputed here.
func (s *Stack) resolveErrors(ctx context.Context, err error, opt Options) {
	add := func(svc string, pos Pos, msg string) {
		s.Diagnostics = append(s.Diagnostics, Diagnostic{Level: Error, Rule: "compose/resolve", Stack: s.Name, Service: svc, Pos: pos, Message: msg})
	}
	var lines []string
	for _, l := range strings.Split(err.Error(), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	interp := false
	for _, l := range lines {
		if strings.Contains(l, "error while interpolating") {
			interp = true
			break
		}
	}
	if !interp {
		if errs := s.schemaErrors(opt); len(errs) > 0 {
			for _, e := range errs {
				svc := ""
				if len(e.Path) >= 2 && e.Path[0] == "services" {
					svc = e.Path[1]
				}
				add(svc, s.Source.KeyPos(e.Path...), e.Message)
			}
			return
		}
	}
	start := len(s.Diagnostics)
	for _, l := range lines {
		l = s.explain(l)
		svc, pos := s.locate(l)
		add(svc, pos, l)
	}
	found := s.Diagnostics[start:]
	sort.SliceStable(found, func(i, j int) bool { return found[i].Pos.Line < found[j].Pos.Line })
}

// schemaErrors interpolates the source the way compose-go does (same lookup, same
// type casts) and validates all of it. It runs only after interpolation succeeded.
func (s *Stack) schemaErrors(opt Options) []SchemaError {
	env, err := composeconfig.Environment(s.Dir, s.Files, opt.Env)
	if err != nil {
		return nil
	}
	var raw any
	if err := s.Source.Doc.Decode(&raw); err != nil {
		return nil
	}
	cfg, ok := stringKeys(raw).(map[string]any)
	if !ok {
		return nil
	}
	lo := loader.ToOptions(&types.ConfigDetails{WorkingDir: s.Dir, Environment: env}, nil)
	if cfg, err = interpolation.Interpolate(cfg, *lo.Interpolate); err != nil {
		return nil
	}
	errs, _ := validateAll(cfg)
	return errs
}

// stringKeys converts yaml.v3 maps to map[string]any. A non-string key makes the
// file invalid for Compose anyway; it returns nil and compose-go's error stands.
func stringKeys(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, e := range t {
			if t[k] = stringKeys(e); t[k] == nil && e != nil {
				return nil
			}
		}
		return t
	case map[any]any:
		return nil
	case []any:
		for i, e := range t {
			if t[i] = stringKeys(e); t[i] == nil && e != nil {
				return nil
			}
		}
		return t
	}
	return v
}

// normalize turns yaml.v3's map[any]any (non-string keys, such as ports) into
// map[string]any, recursively.
func normalize(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, e := range t {
			t[k] = normalize(e)
		}
		return t
	case map[any]any:
		m := make(map[string]any, len(t))
		for k, e := range t {
			m[fmt.Sprint(k)] = normalize(e)
		}
		return m
	case []any:
		for i, e := range t {
			t[i] = normalize(e)
		}
		return t
	}
	return v
}

// varPos is the first line that references ${name} or $name, skipping $$ escapes.
func varPos(data []byte, name string) Pos {
	for i, line := range strings.Split(string(data), "\n") {
		for _, pat := range []string{"${" + name, "$" + name} {
			j := strings.Index(line, pat)
			if j < 0 || (j > 0 && line[j-1] == '$') {
				continue
			}
			if end := j + len(pat); end < len(line) && isIdent(line[end]) {
				continue // $TOKENX is not $TOKEN
			}
			return Pos{Line: i + 1, Col: j + 1}
		}
	}
	return Pos{}
}

func isIdent(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}
