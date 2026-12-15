package lint

import (
	"fmt"
	"strings"

	"github.com/zblach/stacks/internal/config"
	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/workspace"
	"go.yaml.in/yaml/v3"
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
	hp := facts.LoadHomepageConfig(cfg.Homepage.Config)
	m := BuildModel(w, f, cfg, hp)
	all := Run(set, m, opt)
	if !off(opt, "x-stacks") {
		all = append(all, depFindings(w, f)...)
	}
	for _, st := range w.Stacks {
		all = append(all, st.Diagnostics...)
	}
	Sort(all)
	return &Result{Findings: all, Facts: f, Set: set}, nil
}

// detectedIntegrations keeps provider rules dormant until the provider is selected
// in config or leaves a recognizable marker in the workspace.
func detectedIntegrations(w *workspace.Workspace, f *facts.Facts, cfg *config.Config, hp *facts.HomepageConfig) map[string]bool {
	out := map[string]bool{"homepage": hp.Available}
	for _, svc := range f.Services {
		if svc.Traefik != nil {
			out["traefik"] = true
		}
		if svc.Watch != nil {
			out["wud"] = true
		}
		if svc.Tile != nil {
			out["homepage"] = true
		}
	}
	if cfg.Updates.Source == "wud" {
		out["wud"] = true
	}
	for _, st := range w.Stacks {
		if st.Source == nil {
			continue
		}
		for _, svc := range st.ServiceOrder {
			labels := st.Source.Node("services", svc, "labels")
			if labelsHavePrefix(labels, "traefik.") {
				out["traefik"] = true
			}
			if labelsHavePrefix(labels, "wud.") {
				out["wud"] = true
			}
			if labelsHavePrefix(labels, "homepage.") {
				out["homepage"] = true
			}
		}
	}
	if cfg.Traefik.Enabled != nil {
		out["traefik"] = *cfg.Traefik.Enabled
	} else if cfg.Traefik.Require != nil {
		out["traefik"] = true
	}
	for _, st := range w.Stacks {
		for _, ss := range st.ServiceSettings {
			if _, ok := ss.Raw["auth"]; ok {
				out["traefik"] = cfg.Traefik.Enabled == nil || *cfg.Traefik.Enabled
			}
			if _, ok := ss.Raw["routers"]; ok {
				out["traefik"] = cfg.Traefik.Enabled == nil || *cfg.Traefik.Enabled
			}
		}
	}
	return out
}

func labelsHavePrefix(labels *yaml.Node, prefix string) bool {
	if labels == nil {
		return false
	}
	switch labels.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(labels.Content); i += 2 {
			if strings.HasPrefix(strings.ToLower(labels.Content[i].Value), prefix) {
				return true
			}
		}
	case yaml.SequenceNode:
		for _, item := range labels.Content {
			name, _, _ := strings.Cut(item.Value, "=")
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(name)), prefix) {
				return true
			}
		}
	}
	return false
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

// For returns findings owned by one stack (and optionally one service). Workspace
// findings are returned separately because callers may need to decide whether to
// display them once or apply them to each stack's gate.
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

func off(opt Options, id string) bool {
	for _, d := range opt.Disable {
		if d == id {
			return true
		}
	}
	return false
}
