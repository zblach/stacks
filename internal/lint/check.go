package lint

import (
	"fmt"
	"strings"

	"github.com/zblach/stacks/internal/config"
	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/workspace"
)

// Result is one full lint of a workspace: load diagnostics and rule findings, sorted.
type Result struct {
	Findings []Finding
	Facts    *facts.Facts
	Set      *Set
}

// Check lints the whole workspace. Rules are workspace-wide, so a single stack is
// linted by filtering the result, never by loading it alone.
func Check(w *workspace.Workspace, cfg *config.Config, opt Options) (*Result, error) {
	set, err := LoadSet(cfg.Lint.RulesDirs)
	if err != nil {
		return nil, err
	}
	for _, o := range opt.Only {
		if !contains(set.Rulesets(), o) {
			return nil, fmt.Errorf("unknown ruleset %s (have: %s)", o, strings.Join(set.Rulesets(), ", "))
		}
	}
	f := facts.Derive(w)
	m := BuildModel(w, f, cfg, facts.LoadHomepageConfig(cfg.Homepage.Config))
	all := Run(set, m, opt)
	for _, st := range w.Stacks {
		all = append(all, st.Diagnostics...)
	}
	Sort(all)
	return &Result{Findings: all, Facts: f, Set: set}, nil
}

// Counts returns errors and warnings in fs.
func Counts(fs []Finding) (errs, warns int) {
	for _, f := range fs {
		switch f.Level {
		case workspace.Error:
			errs++
		case workspace.Warn:
			warns++
		}
	}
	return
}

// For returns the findings for one stack (and optionally one service), plus
// workspace-level findings ("*") that name nothing in particular.
func For(fs []Finding, stack, service string) []Finding {
	var out []Finding
	for _, f := range fs {
		if f.Stack != stack {
			continue
		}
		if service != "" && f.Service != "" && f.Service != service {
			continue
		}
		out = append(out, f)
	}
	return out
}
