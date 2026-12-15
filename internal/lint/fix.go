package lint

import (
	"fmt"

	"github.com/zblach/stacks/internal/config"
)

// Fixable rides on a finding whose rule carries a fix: the rule and the bindings it
// fired with, item included.
type Fixable struct {
	Rule *Rule
	Vars map[string]any
}

// Fixables returns the findings that can be fixed, in order. only, when not empty,
// keeps the named rule IDs. Suppressed findings never get here: ignores are applied
// before Run returns.
func Fixables(fs []Finding, only []string) []Finding {
	keep := map[string]bool{}
	for _, id := range only {
		keep[id] = true
	}
	var out []Finding
	for _, f := range fs {
		if _, ok := f.Fix.(*Fixable); !ok {
			continue
		}
		if len(keep) > 0 && !keep[f.Rule] {
			continue
		}
		out = append(out, f)
	}
	return out
}

func vars(cfg *config.Config) map[string]string {
	out := map[string]string{}
	for k, v := range cfg.Vars {
		out[k] = v
	}
	return out
}

// ApplyFixes runs the fixes of fs over in-memory compose files, keyed by stack name.
// Files missing from files are skipped. It returns the changed files only, with
// notes per stack. A failing action stops that stack's edits and is reported in
// errs; other stacks still apply.
func ApplyFixes(files map[string][]byte, fs []Finding) (changed map[string][]byte, notes map[string][]string, errs []error) {
	changed, notes = map[string][]byte{}, map[string][]string{}
	failed := map[string]bool{}
	for _, f := range fs {
		fx, ok := f.Fix.(*Fixable)
		if !ok || failed[f.Stack] || f.Service == "" {
			continue
		}
		data, ok := changed[f.Stack]
		if !ok {
			if data, ok = files[f.Stack]; !ok {
				continue
			}
		}
		orig := data
		for _, a := range fx.Rule.Fix {
			out, ns, err := a.Apply(data, f.Service, fx.Vars)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s/%s: %s: %s: %w", f.Stack, f.Service, f.Rule, a.Kind(), err))
				failed[f.Stack] = true
				data = orig
				break
			}
			data = out
			for _, n := range ns {
				notes[f.Stack] = append(notes[f.Stack], f.Rule+": "+n)
			}
		}
		if failed[f.Stack] {
			delete(changed, f.Stack)
			delete(notes, f.Stack)
			continue
		}
		if string(data) != string(files[f.Stack]) {
			changed[f.Stack] = data
		} else {
			delete(changed, f.Stack)
		}
	}
	return changed, notes, errs
}
