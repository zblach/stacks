// Package fixes holds the actions a lint rule's fix: list is made of, and applies
// them to one service of one compose file as line edits (internal/yamledit), so
// comments and untouched bytes survive. Every action states an end state, so
// applying it twice changes nothing the second time.
//
// String fields are templates: literal text with {expr} parts, where expr is CEL
// over the same bindings as the rule's check (service, stack, workspace, config,
// item) plus vars from config. {{ and }} are literal braces, and ${VAR} is left for
// Compose to interpolate.
package fixes

import (
	"fmt"
	"regexp"
	"strings"

	"cel.dev/cel-go/cel"
	"github.com/zblach/stacks/internal/yamledit"
)

// Action is one entry of a rule's fix: list. Exactly one field is set.
type Action struct {
	LabelRm       *string      `yaml:"label.rm"`
	LabelSet      *LabelSet    `yaml:"label.set"`
	LabelRename   *LabelRename `yaml:"label.rename"`
	MiddlewareAdd *Middleware  `yaml:"traefik.middleware.add"`
	MiddlewareRm  *Middleware  `yaml:"traefik.middleware.rm"`
	XStacksSet    *XStacksSet  `yaml:"xstacks.set"`

	kind string
	t    map[string]*Template // compiled string fields
	from *regexp.Regexp       // label.rename / label.rm pattern
}

// LabelSet sets one label. Mode "default" only adds a missing label; "force" (the
// default) also overwrites a different value. Raw allows a value with its own
// grammar (a router rule, a middleware list) to be set as a plain string.
type LabelSet struct {
	Key   string `yaml:"key"`
	Value string `yaml:"value"`
	Mode  string `yaml:"mode"`
	Raw   bool   `yaml:"raw"`
}

// XStacksSet sets one key in the service's x-stacks block (a dotted path, such as
// update.tag). An empty value is no change, so a template can decide to skip;
// mode works as in label.set.
type XStacksSet struct {
	Key   string `yaml:"key"`
	Value string `yaml:"value"`
	Mode  string `yaml:"mode"`
}

// LabelRename moves labels matching From to To. {name} in From captures one dotted
// segment, and {name} in To puts it back.
type LabelRename struct {
	From string `yaml:"from"`
	To   string `yaml:"to"`
}

// Middleware adds or removes middleware references on a service's routers: Name is
// one reference or a comma list, Router (a template) picks one router, and empty
// means every router the service defines.
type Middleware struct {
	Name     string `yaml:"name"`
	Router   string `yaml:"router"`
	Position string `yaml:"position"` // add: first | last (default last)
}

// Compile checks an action once, when its rule loads.
func (a *Action) Compile(env *cel.Env) error {
	a.t = map[string]*Template{}
	n := 0
	tpl := func(name, src string, captures []string) error {
		t, err := Parse(env, src, captures)
		if err != nil {
			return fmt.Errorf("%s: %s: %w", a.kind, name, err)
		}
		a.t[name] = t
		return nil
	}
	if a.LabelRm != nil {
		n++
		a.kind = "label.rm"
		if *a.LabelRm == "" {
			return fmt.Errorf("label.rm: empty pattern")
		}
		a.from = glob(*a.LabelRm)
	}
	if s := a.LabelSet; s != nil {
		n++
		a.kind = "label.set"
		switch s.Mode {
		case "", "force", "default":
		default:
			return fmt.Errorf("label.set: mode must be force or default")
		}
		if err := tpl("key", s.Key, nil); err != nil {
			return err
		}
		if err := tpl("value", s.Value, nil); err != nil {
			return err
		}
		if !s.Raw && a.t["key"].Static() {
			if g := Grammar(s.Key); g != "" {
				return fmt.Errorf("label.set: %s is a %s; use the typed action, or raw: true", s.Key, g)
			}
		}
	}
	if x := a.XStacksSet; x != nil {
		n++
		a.kind = "xstacks.set"
		switch x.Mode {
		case "", "force", "default":
		default:
			return fmt.Errorf("xstacks.set: mode must be force or default")
		}
		if x.Key == "" || strings.ContainsAny(x.Key, "{} ") {
			return fmt.Errorf("xstacks.set: key must be a plain dotted path, like update.tag")
		}
		if err := tpl("value", x.Value, nil); err != nil {
			return err
		}
	}
	if r := a.LabelRename; r != nil {
		n++
		a.kind = "label.rename"
		re, caps, err := pattern(r.From)
		if err != nil {
			return fmt.Errorf("label.rename: from: %w", err)
		}
		a.from = re
		if err := tpl("to", r.To, caps); err != nil {
			return err
		}
	}
	for _, m := range []struct {
		kind string
		mw   *Middleware
	}{{"traefik.middleware.add", a.MiddlewareAdd}, {"traefik.middleware.rm", a.MiddlewareRm}} {
		if m.mw == nil {
			continue
		}
		n++
		a.kind = m.kind
		switch m.mw.Position {
		case "", "first", "last":
		default:
			return fmt.Errorf("%s: position must be first or last", m.kind)
		}
		if err := tpl("name", m.mw.Name, nil); err != nil {
			return err
		}
		if err := tpl("router", m.mw.Router, nil); err != nil {
			return err
		}
	}
	if n != 1 {
		return fmt.Errorf("a fix action needs exactly one of label.rm, label.set, label.rename, traefik.middleware.add, traefik.middleware.rm, xstacks.set")
	}
	return nil
}

// Kind names the action, for notes.
func (a *Action) Kind() string { return a.kind }

// Apply runs the action on one service. vars are the finding's CEL bindings.
// It returns the new file and one note per change; no change returns data as is.
func (a *Action) Apply(data []byte, service string, vars map[string]any) ([]byte, []string, error) {
	eval := func(name string, caps map[string]string) (string, error) {
		return a.t[name].Eval(vars, caps)
	}
	switch a.kind {
	case "label.rm":
		out, removed, err := yamledit.RemoveLabels(data, service, a.from.MatchString)
		if err != nil || len(removed) == 0 {
			return data, nil, err
		}
		return out, []string{service + ": removed " + strings.Join(removed, ", ")}, nil

	case "label.set":
		key, err := eval("key", nil)
		if err != nil {
			return nil, nil, err
		}
		if g := Grammar(key); g != "" && !a.LabelSet.Raw {
			return nil, nil, fmt.Errorf("label.set: %s is a %s; use the typed action, or raw: true", key, g)
		}
		value, err := eval("value", nil)
		if err != nil {
			return nil, nil, err
		}
		cur, have, err := label(data, service, key)
		if err != nil {
			return nil, nil, err
		}
		if have && (cur == value || a.LabelSet.Mode == "default") {
			return data, nil, nil
		}
		if have && strings.Contains(cur, "${") {
			return nil, nil, fmt.Errorf("label.set: %s holds a ${VAR}; refusing to replace it with a literal", key)
		}
		out, err := yamledit.SetLabel(data, service, key, value)
		if err != nil {
			return nil, nil, err
		}
		return out, []string{fmt.Sprintf("%s: %s=%s", service, key, value)}, nil

	case "xstacks.set":
		value, err := eval("value", nil)
		if err != nil {
			return nil, nil, err
		}
		if value == "" {
			return data, nil, nil
		}
		path := strings.Split(a.XStacksSet.Key, ".")
		if cur, have := yamledit.ServiceXStacks(data, service, path); have && (cur == value || a.XStacksSet.Mode == "default") {
			return data, nil, nil
		}
		out, err := yamledit.SetServiceXStacks(data, service, path, value)
		if err != nil {
			return nil, nil, err
		}
		if string(out) == string(data) {
			return data, nil, nil
		}
		return out, []string{fmt.Sprintf("%s: x-stacks.%s=%s", service, a.XStacksSet.Key, value)}, nil

	case "label.rename":
		ls, err := yamledit.Labels(data, service)
		if err != nil {
			return nil, nil, err
		}
		out := data
		var notes []string
		for _, l := range ls {
			m := a.from.FindStringSubmatch(l.Key)
			if m == nil {
				continue
			}
			caps := map[string]string{}
			for i, n := range a.from.SubexpNames() {
				if n != "" {
					caps[n] = m[i]
				}
			}
			to, err := eval("to", caps)
			if err != nil {
				return nil, nil, err
			}
			if to == l.Key {
				continue
			}
			if out, err = yamledit.RenameLabel(out, service, l.Key, to); err != nil {
				return nil, nil, err
			}
			notes = append(notes, fmt.Sprintf("%s: %s -> %s", service, l.Key, to))
		}
		return out, notes, nil

	case "traefik.middleware.add", "traefik.middleware.rm":
		mw := a.MiddlewareAdd
		if mw == nil {
			mw = a.MiddlewareRm
		}
		name, err := eval("name", nil)
		if err != nil {
			return nil, nil, err
		}
		if name == "" {
			return data, nil, nil // nothing to add (say, a kind several middlewares match)
		}
		router, err := eval("router", nil)
		if err != nil {
			return nil, nil, err
		}
		routers := []string{router}
		if router == "" {
			if routers, err = Routers(data, service); err != nil {
				return nil, nil, err
			}
		}
		names := SplitList(name)
		if mw.Position == "first" { // a,b first: add b, then a in front of it
			for i, j := 0, len(names)-1; i < j; i, j = i+1, j-1 {
				names[i], names[j] = names[j], names[i]
			}
		}
		out := data
		var notes []string
		for _, r := range routers {
			for _, n := range names {
				var note string
				if out, note, err = middleware(out, service, r, n, a.kind == "traefik.middleware.add", mw.Position == "first"); err != nil {
					return nil, nil, err
				}
				if note != "" {
					notes = append(notes, note)
				}
			}
		}
		return out, notes, nil
	}
	return nil, nil, fmt.Errorf("uncompiled fix action")
}

func label(data []byte, service, key string) (string, bool, error) {
	ls, err := yamledit.Labels(data, service)
	if err != nil {
		return "", false, err
	}
	for _, l := range ls {
		if l.Key == key {
			return l.Value, true, nil
		}
	}
	return "", false, nil
}

var routerKey = regexp.MustCompile(`^traefik\.http\.routers\.([^.]+)\.`)

// Routers lists the routers a service's labels define, in file order.
func Routers(data []byte, service string) ([]string, error) {
	ls, err := yamledit.Labels(data, service)
	if err != nil {
		return nil, err
	}
	var out []string
	seen := map[string]bool{}
	for _, l := range ls {
		if m := routerKey.FindStringSubmatch(l.Key); m != nil && !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out, nil
}

func middleware(data []byte, service, router, name string, add, first bool) ([]byte, string, error) {
	key := "traefik.http.routers." + router + ".middlewares"
	cur, _, err := label(data, service, key)
	if err != nil {
		return nil, "", err
	}
	if strings.Contains(cur, "${") {
		return nil, "", fmt.Errorf("%s holds a ${VAR}; edit it by hand", key)
	}
	list := SplitList(cur)
	has := -1
	for i, m := range list {
		if m == name {
			has = i
		}
	}
	switch {
	case add && has >= 0, !add && has < 0:
		return data, "", nil
	case add && first:
		list = append([]string{name}, list...)
	case add:
		list = append(list, name)
	default:
		list = append(list[:has], list[has+1:]...)
	}
	verb := map[bool]string{true: "added", false: "removed"}[add]
	note := fmt.Sprintf("%s: %s %s on router %s", service, verb, name, router)
	if len(list) == 0 {
		out, _, err := yamledit.RemoveLabels(data, service, func(k string) bool { return k == key })
		return out, note, err
	}
	out, err := yamledit.SetLabel(data, service, key, strings.Join(list, ","))
	return out, note, err
}

// SplitList splits a Traefik comma list, trimming blanks.
func SplitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

var grammars = []struct {
	re   *regexp.Regexp
	name string
}{
	{regexp.MustCompile(`^traefik\.(http|tcp|udp)\.routers\.[^.]+\.rule$`), "Traefik rule expression"},
	{regexp.MustCompile(`^traefik\.(http|tcp)\.routers\.[^.]+\.middlewares$`), "middleware list (traefik.middleware.add/rm)"},
	{regexp.MustCompile(`^traefik\.(http|tcp|udp)\.routers\.[^.]+\.entrypoints$`), "entrypoint list"},
}

// Grammar names the value grammar of a label key, or "" for a plain string.
func Grammar(key string) string {
	for _, g := range grammars {
		if g.re.MatchString(key) {
			return g.name
		}
	}
	return ""
}

// glob turns a label pattern with * wildcards into an anchored regexp.
func glob(p string) *regexp.Regexp {
	parts := strings.Split(p, "*")
	for i := range parts {
		parts[i] = regexp.QuoteMeta(parts[i])
	}
	return regexp.MustCompile("^" + strings.Join(parts, ".*") + "$")
}

var capture = regexp.MustCompile(`\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// pattern turns "traefik.http.routers.{r}.middlewares" into a regexp whose named
// groups each match one dotted segment; * matches anything.
func pattern(p string) (*regexp.Regexp, []string, error) {
	var caps []string
	var b strings.Builder
	b.WriteString("^")
	last := 0
	for _, m := range capture.FindAllStringSubmatchIndex(p, -1) {
		b.WriteString(strings.ReplaceAll(regexp.QuoteMeta(p[last:m[0]]), `\*`, ".*"))
		name := p[m[2]:m[3]]
		caps = append(caps, name)
		b.WriteString("(?P<" + name + ">[^.=]+)")
		last = m[1]
	}
	b.WriteString(strings.ReplaceAll(regexp.QuoteMeta(p[last:]), `\*`, ".*"))
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	return re, caps, err
}
