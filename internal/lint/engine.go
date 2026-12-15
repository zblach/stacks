package lint

import (
	"fmt"
	"sort"
	"strings"

	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"github.com/zblach/stacks/internal/config"
	"github.com/zblach/stacks/internal/workspace"
)

// Finding has the same shape as a load diagnostic.
type Finding = workspace.Diagnostic

// Options select what runs.
type Options struct {
	Only    []string          // ruleset names; empty: every applicable ruleset not disabled
	Disable []string          // ruleset names or rule IDs
	Levels  map[string]string // rule ID -> level override
	// ComposeVersion is the configured compose's version, for compose/host-version.
	// Empty: unknown, and the check is skipped.
	ComposeVersion string
}

// FromConfig builds Options from config lint settings.
func FromConfig(c *config.Config) Options {
	return Options{Disable: c.Lint.Disable, Levels: c.Lint.Levels}
}

// Run evaluates every selected rule over the model and returns findings, ignores
// applied. Load diagnostics are not included; callers merge them.
func Run(set *Set, m *Model, opt Options) []Finding {
	off := map[string]bool{}
	for _, d := range opt.Disable {
		off[d] = true
	}
	only := map[string]bool{}
	integrations := map[string]bool{}
	for name, active := range m.Integrations {
		integrations[name] = active
	}
	for _, o := range opt.Only {
		only[o] = true
		if integration := set.Integrations[o]; integration != "" {
			integrations[integration] = true // --only explicitly requests it
		}
	}
	active := func(r *Rule) bool {
		if r.WhenDisabled != "" {
			return off[r.WhenDisabled] && !off[r.ID] && (len(only) == 0 || only[r.Ruleset])
		}
		if off[r.ID] || off[r.Ruleset] {
			return false
		}
		if integration := set.Integrations[r.Ruleset]; integration != "" && !integrations[integration] {
			return false
		}
		if len(only) > 0 && !only[r.Ruleset] {
			selectedByNeed := false
			for _, n := range r.Needs {
				if only[n] {
					selectedByNeed = true
					break
				}
			}
			if !selectedByNeed {
				return false
			}
		}
		for _, n := range r.Needs {
			if off[n] || (len(only) > 0 && !only[n]) {
				return false
			}
			if integration := set.Integrations[n]; integration != "" && !integrations[integration] {
				return false
			}
		}
		return true
	}
	known := map[string]bool{}
	for _, id := range engineIDs {
		known[id] = true
	}
	for _, id := range set.IDs() {
		known[id] = true
	}

	var out []Finding
	emit := func(r *Rule, stack, service string, f Finding) {
		f.Rule, f.Stack, f.Service = r.ID, stack, service
		f.Level = workspace.Level(r.Level)
		if lv, ok := opt.Levels[r.ID]; ok {
			f.Level = workspace.Level(strings.ToUpper(lv))
		}
		out = append(out, f)
	}
	crashed := func(r *Rule, stack, service string, err error) {
		out = append(out, Finding{Level: workspace.Error, Rule: "lint/rule-crashed", Stack: stack, Service: service,
			Message: fmt.Sprintf("%s (%s): %v", r.ID, r.File, err)})
	}

	if u, _ := m.Workspace["require_unmet"].([]any); len(u) > 0 && integrations["traefik"] && (len(only) == 0 || only["traefik"]) && !off["traefik"] {
		var names []string
		for _, x := range u {
			names = append(names, x.(string))
		}
		out = append(out, Finding{Level: workspace.Info, Rule: "lint/require-unmet", Stack: "*",
			Message: "traefik.require wants " + strings.Join(names, ", ") + " but none is defined; auth checks are off"})
	}

	for _, r := range set.Rules {
		if !active(r) {
			continue
		}
		switch r.Scope {
		case ScopeWorkspace:
			vars := map[string]any{"workspace": m.Workspace, "config": m.Config, "vars": m.Vars, "stack": map[string]any{}, "service": map[string]any{}}
			evalRule(r, vars, func(f Finding) { emit(r, "*", "", f) }, func(err error) { crashed(r, "*", "", err) }, nil)
		case ScopeStack:
			for _, st := range m.Stacks {
				vars := map[string]any{"workspace": m.Workspace, "config": m.Config, "vars": m.Vars, "stack": st.Value, "service": map[string]any{}}
				evalRule(r, vars, func(f Finding) { emit(r, st.Stack.Name, "", f) }, func(err error) { crashed(r, st.Stack.Name, "", err) }, nil)
			}
		default:
			for _, st := range m.Stacks {
				for _, sv := range st.Services {
					vars := map[string]any{"workspace": m.Workspace, "config": m.Config, "vars": m.Vars, "stack": st.Value, "service": sv.Value}
					evalRule(r, vars,
						func(f Finding) { emit(r, st.Stack.Name, sv.Name, f) },
						func(err error) { crashed(r, st.Stack.Name, sv.Name, err) },
						func(path []string) workspace.Pos { return servicePos(st.Stack, sv.Name, path) })
				}
			}
		}
	}

	// Positions for findings that didn't name one: the service key.
	byName := map[string]*workspace.Stack{}
	for _, st := range m.Stacks {
		byName[st.Stack.Name] = st.Stack
	}
	for i := range out {
		if out[i].Pos.Line == 0 && out[i].Service != "" {
			if st := byName[out[i].Stack]; st != nil {
				out[i].Pos = st.Source.ServicePos(out[i].Service)
			}
		}
	}
	// x-stacks schema ownership does not depend on policy activation.
	out = append(out, unknownKeys(set, m)...)
	if !off["compose/host-unsupported"] {
		out = append(out, hostUnsupported(m, opt.ComposeVersion)...)
	}
	if !off["compose/host-version"] {
		for _, f := range hostVersion(opt.ComposeVersion) {
			if lv, ok := opt.Levels[f.Rule]; ok {
				f.Level = workspace.Level(strings.ToUpper(lv))
			}
			out = append(out, f)
		}
	}
	return applyIgnores(set, m, out, known)
}

func evalRule(r *Rule, vars map[string]any, emit func(Finding), crash func(error), pos func([]string) workspace.Pos) {
	val, _, err := r.check.Eval(vars)
	if err != nil {
		crash(err)
		return
	}
	one := func(item any) {
		v := copyVars(vars)
		v["item"] = item
		msg, _, err := r.message.Eval(v)
		if err != nil {
			crash(fmt.Errorf("message: %w", err))
			return
		}
		f := Finding{Message: fmt.Sprint(msg.Value())}
		if len(r.Fix) > 0 {
			f.Fix = &Fixable{Rule: r, Vars: v}
		}
		if r.at != nil && pos != nil {
			if at, _, err := r.at.Eval(v); err == nil {
				f.Pos = pos(toStrings(at))
			}
		}
		emit(f)
	}
	switch t := val.(type) {
	case types.Bool:
		if t {
			one(nil)
		}
	default:
		lst, ok := val.Value().([]ref.Val)
		if !ok {
			nv, err := val.ConvertToNative(sliceType)
			if err != nil {
				crash(fmt.Errorf("check must return a bool or a list, got %s", val.Type().TypeName()))
				return
			}
			for _, item := range nv.([]any) {
				one(item)
			}
			return
		}
		for _, item := range lst {
			one(item.Value())
		}
	}
}

func copyVars(v map[string]any) map[string]any {
	c := make(map[string]any, len(v)+1)
	for k, x := range v {
		c[k] = x
	}
	return c
}

func toStrings(v ref.Val) []string {
	nv, err := v.ConvertToNative(sliceType)
	if err != nil {
		return nil
	}
	var out []string
	for _, x := range nv.([]any) {
		out = append(out, fmt.Sprint(x))
	}
	return out
}

// servicePos resolves an `at` path under a service to a line.
func servicePos(st *workspace.Stack, svc string, path []string) workspace.Pos {
	if len(path) == 2 {
		switch path[0] {
		case "labels":
			return st.Source.LabelPos(svc, path[1])
		case "environment":
			return st.Source.EnvPos(svc, path[1])
		}
	}
	return st.Source.KeyPos(append([]string{"services", svc}, path...)...)
}

// engineIDs are findings the engine emits itself; none can be ignored.
var engineIDs = []string{"x-stacks/unknown-key", "compose/host-version", "compose/host-unsupported", "lint/rule-crashed", "lint/require-unmet", "lint/ignored", "lint/ignore-unknown",
	"x-stacks/depends-unknown", "x-stacks/depends-self", "x-stacks/depends-cycle", "x-stacks/depends-disabled"}

// applyIgnores drops findings named in x-stacks.lint.ignore (service or stack level)
// and reports each suppression as INFO lint/ignored. Unknown IDs get WARN
// lint/ignore-unknown; non-ignorable rules are never suppressed.
func applyIgnores(set *Set, m *Model, in []Finding, known map[string]bool) []Finding {
	ignorable := map[string]bool{}
	for _, r := range set.Rules {
		ignorable[r.ID] = r.CanIgnore()
	}
	type key struct{ stack, svc string }
	ign := map[key][]string{}
	var out []Finding
	for _, st := range m.Stacks {
		s := st.Stack
		for _, id := range s.Settings.LintIgnore {
			ign[key{s.Name, "*"}] = append(ign[key{s.Name, "*"}], id)
			if msg := ignoreProblem(id, known, ignorable); msg != "" {
				out = append(out, Finding{Level: workspace.Warn, Rule: "lint/ignore-unknown", Stack: s.Name,
					Pos: s.Source.KeyPos("x-stacks", "lint", "ignore"), Message: msg})
			}
		}
		for _, svc := range s.ServiceOrder {
			for _, id := range s.ServiceSettings[svc].LintIgnore {
				ign[key{s.Name, svc}] = append(ign[key{s.Name, svc}], id)
				if msg := ignoreProblem(id, known, ignorable); msg != "" {
					out = append(out, Finding{Level: workspace.Warn, Rule: "lint/ignore-unknown", Stack: s.Name, Service: svc,
						Pos: s.Source.KeyPos("services", svc, "x-stacks", "lint", "ignore"), Message: msg})
				}
			}
		}
	}
	for _, f := range in {
		ids := append(append([]string{}, ign[key{f.Stack, "*"}]...), ign[key{f.Stack, f.Service}]...)
		suppressed := false
		for _, id := range ids {
			if id == f.Rule && ignorable[f.Rule] {
				suppressed = true
			}
		}
		if suppressed {
			out = append(out, Finding{Level: workspace.Info, Rule: "lint/ignored", Stack: f.Stack, Service: f.Service, Pos: f.Pos,
				Message: f.Rule + " suppressed by x-stacks.lint.ignore (" + string(f.Level) + ": " + f.Message + ")"})
			continue
		}
		out = append(out, f)
	}
	return out
}

func ignoreProblem(id string, known, ignorable map[string]bool) string {
	switch {
	case !known[id]:
		return "x-stacks.lint.ignore names unknown rule " + id
	case !ignorable[id]:
		return "x-stacks.lint.ignore names " + id + ", which can't be ignored"
	}
	return ""
}

// Sort orders findings by stack, then level (ERROR, WARN, INFO), then line.
func Sort(fs []Finding) {
	rank := map[workspace.Level]int{workspace.Error: 0, workspace.Warn: 1, workspace.Info: 2}
	sort.SliceStable(fs, func(i, j int) bool {
		a, b := fs[i], fs[j]
		if a.Stack != b.Stack {
			return a.Stack < b.Stack
		}
		if rank[a.Level] != rank[b.Level] {
			return rank[a.Level] < rank[b.Level]
		}
		return a.Pos.Line < b.Pos.Line
	})
}
