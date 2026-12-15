// Package lint loads rules (CEL expressions in YAML), evaluates them over the
// workspace model and returns findings. Built-in rulesets are embedded files of the
// same shape as house rules, so the engine can't tell them apart.
package lint

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"cel.dev/cel-go/cel"
	"github.com/zblach/stacks/internal/fixes"
	"go.yaml.in/yaml/v3"
)

//go:embed rules/*.yaml
var builtin embed.FS

// Scope is what a rule runs over.
type Scope string

const (
	ScopeService   Scope = "service"
	ScopeStack     Scope = "stack"
	ScopeWorkspace Scope = "workspace"
)

// Rule is one entry of a rules file. Several entries may share an ID (variants, for
// example the same rule at two levels); overriding an ID replaces all of them.
type Rule struct {
	ID        string   `yaml:"id"`
	Level     string   `yaml:"level"`
	Scope     Scope    `yaml:"scope"`
	Doc       string   `yaml:"doc"`
	Ignorable *bool    `yaml:"ignorable"`
	Needs     []string `yaml:"needs"`
	Check     string   `yaml:"check"`
	Message   string   `yaml:"message"`
	// At optionally points a finding at a key: a list of strings under the service
	// (["labels", "<label key>"], ["environment", KEY], ["ports"]). Sees item.
	At string `yaml:"at"`
	// Fix lists the actions that resolve a finding (service scope only). They see
	// the same bindings as check and message, item included, plus vars.
	Fix []*fixes.Action `yaml:"fix"`
	// WhenDisabled makes the rule run only while the named ruleset is disabled in
	// config: for leftovers of an integration that has been turned off.
	WhenDisabled string `yaml:"when_disabled"`
	Examples     struct {
		Fires  string `yaml:"fires"`
		Passes string `yaml:"passes"`
		// Fixed is the fires example after the rule's fix: stacks rules test applies
		// the fix, compares, and checks that a second pass changes nothing.
		Fixed string `yaml:"fixed"`
	} `yaml:"examples"`

	Ruleset string `yaml:"-"`
	File    string `yaml:"-"`

	check, message, at cel.Program
}

// CanIgnore reports whether x-stacks.lint.ignore may suppress this rule.
func (r *Rule) CanIgnore() bool { return r.Ignorable == nil || *r.Ignorable }

// File is one rules file.
type File struct {
	Ruleset string `yaml:"ruleset"`
	// Integration makes this ruleset conditional on the named integration being
	// selected or detected in the workspace. Empty means always active.
	Integration string  `yaml:"integration"`
	Rules       []*Rule `yaml:"rules"`
	// XStacks lists the x-stacks keys this ruleset owns, as dotted paths
	// ("auth", "routers"), for x-stacks/unknown-key.
	XStacks []string `yaml:"x-stacks"`
}

// Set is every loaded rule, in load order.
type Set struct {
	Rules        []*Rule
	XStacks      map[string]string // owned x-stacks key -> ruleset
	Integrations map[string]string // ruleset -> optional integration
	order        []string          // ruleset names in load order
}

// Rulesets lists ruleset names in load order.
func (s *Set) Rulesets() []string { return s.order }

// IDs lists every rule ID, sorted.
func (s *Set) IDs() []string {
	seen := map[string]bool{}
	var ids []string
	for _, r := range s.Rules {
		if !seen[r.ID] {
			seen[r.ID] = true
			ids = append(ids, r.ID)
		}
	}
	sort.Strings(ids)
	return ids
}

// LoadSet loads the embedded rulesets, then every *.yaml in dirs. A later file's rule
// ID replaces every earlier rule with that ID.
func LoadSet(dirs []string) (*Set, error) {
	s := &Set{XStacks: map[string]string{}, Integrations: map[string]string{}}
	var files []struct {
		name string
		data []byte
	}
	entries, _ := fs.ReadDir(builtin, "rules")
	for _, e := range entries {
		data, _ := builtin.ReadFile("rules/" + e.Name())
		files = append(files, struct {
			name string
			data []byte
		}{"builtin:" + e.Name(), data})
	}
	for _, d := range dirs {
		matches, _ := filepath.Glob(filepath.Join(d, "*.yaml"))
		sort.Strings(matches)
		for _, m := range matches {
			data, err := os.ReadFile(m)
			if err != nil {
				return nil, err
			}
			files = append(files, struct {
				name string
				data []byte
			}{m, data})
		}
	}
	env, err := newEnv()
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		var rf File
		dec := yaml.NewDecoder(strings.NewReader(string(f.data)))
		dec.KnownFields(true)
		if err := dec.Decode(&rf); err != nil {
			return nil, fmt.Errorf("%s: %w", f.name, err)
		}
		if rf.Ruleset == "" {
			return nil, fmt.Errorf("%s: no ruleset name", f.name)
		}
		if !contains(s.order, rf.Ruleset) {
			s.order = append(s.order, rf.Ruleset)
		}
		if rf.Integration != "" {
			s.Integrations[rf.Ruleset] = rf.Integration
		}
		for _, k := range rf.XStacks {
			s.XStacks[k] = rf.Ruleset
		}
		replaced := map[string]bool{}
		for _, r := range rf.Rules {
			r.Ruleset, r.File = rf.Ruleset, f.name
			if err := r.compile(env); err != nil {
				return nil, fmt.Errorf("%s: %s: %w", f.name, r.ID, err)
			}
			if !replaced[r.ID] {
				replaced[r.ID] = true
				kept := s.Rules[:0]
				for _, old := range s.Rules {
					if old.ID != r.ID {
						kept = append(kept, old)
					}
				}
				s.Rules = kept
			}
			s.Rules = append(s.Rules, r)
		}
	}
	return s, nil
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func (r *Rule) compile(env *cel.Env) error {
	if r.ID == "" || !strings.Contains(r.ID, "/") {
		return fmt.Errorf("id must be ruleset/name")
	}
	switch strings.ToUpper(r.Level) {
	case "ERROR", "WARN", "INFO":
		r.Level = strings.ToUpper(r.Level)
	default:
		return fmt.Errorf("level must be error, warn or info")
	}
	if r.Scope == "" {
		r.Scope = ScopeService
	}
	switch r.Scope {
	case ScopeService, ScopeStack, ScopeWorkspace:
	default:
		return fmt.Errorf("scope must be service, stack or workspace")
	}
	var err error
	if r.check, err = program(env, r.Check); err != nil {
		return fmt.Errorf("check: %w", err)
	}
	if r.message, err = program(env, r.Message); err != nil {
		return fmt.Errorf("message: %w", err)
	}
	if r.At != "" {
		if r.at, err = program(env, r.At); err != nil {
			return fmt.Errorf("at: %w", err)
		}
	}
	if len(r.Fix) > 0 && r.Scope != ScopeService {
		return fmt.Errorf("fix: only service-scope rules can carry a fix")
	}
	for i, a := range r.Fix {
		if a == nil {
			return fmt.Errorf("fix[%d]: empty action", i)
		}
		if err := a.Compile(env); err != nil {
			return fmt.Errorf("fix[%d]: %w", i, err)
		}
	}
	return nil
}
