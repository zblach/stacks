package commands

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/ui"
	"github.com/zblach/stacks/internal/workspace"
)

// target is one stack, or one service of it (lint only), as named on the command line.
type target struct {
	Stack   *workspace.Stack
	Service string
}

func (t target) String() string {
	if t.Service != "" {
		return t.Stack.Name + "/" + t.Service
	}
	return t.Stack.Name
}

// pickMode says what no arguments means, and whether stack/service is allowed.
type pickMode struct {
	defaultAll bool // no args: every enabled stack (lint, status); else ask
	services   bool // stack/service targets allowed (lint)
	disabled   bool // with defaultAll or 'all', include disabled stacks too (status)
	pickAll    bool // with defaultAll: on a terminal without --yes, offer them all ticked (apply)
}

// targets resolves args. 'all' and the defaults skip disabled stacks (and say so);
// naming a disabled stack works, with a warning.
func (g *globals) targets(cmd *cobra.Command, w *workspace.Workspace, args []string, m pickMode) ([]target, error) {
	errw := stderr(cmd)
	var enabled, off []*workspace.Stack
	for _, s := range w.Stacks {
		if s.Enabled() || m.disabled {
			enabled = append(enabled, s)
		} else {
			off = append(off, s)
		}
	}
	every := func() ([]target, error) {
		if len(off) > 0 {
			fmt.Fprintf(errw, "skipping disabled: %s\n", names(off))
		}
		if len(enabled) == 0 {
			return nil, errors.New("every stack is disabled")
		}
		var ts []target
		for _, s := range enabled {
			ts = append(ts, target{Stack: s})
		}
		return ts, nil
	}
	switch {
	case len(args) == 1 && args[0] == "all":
		return every()
	case len(args) == 0 && m.defaultAll && m.pickAll && !g.yes && ui.Interactive():
		ts, err := every()
		if err != nil {
			return nil, err
		}
		picked, err := ui.ChooseAll("Stacks (x or space to untick, enter to go)", targetNames(ts)...)
		if err != nil {
			return nil, err
		}
		if len(picked) == 0 {
			return nil, errors.New("nothing picked")
		}
		if len(picked) == len(ts) {
			return ts, nil
		}
		args = picked
	case len(args) == 0 && m.defaultAll:
		return every()
	case len(args) == 0:
		if len(enabled) == 0 {
			return nil, errors.New("every stack is disabled")
		}
		picked, err := ui.ChooseMany("Stacks (x or space, then enter)", stackNames(enabled)...)
		if errors.Is(err, ui.ErrNoTTY) {
			return nil, errors.New("name the stacks, or 'all'")
		}
		if err != nil {
			return nil, err
		}
		args = picked
	}
	var ts []target
	seen := map[string]bool{}
	for _, a := range args {
		if a == "all" {
			return nil, errors.New("'all' can't be combined with stack names")
		}
		name, svc, hasSvc := strings.Cut(a, "/")
		st := w.Get(name)
		if st == nil {
			return nil, fmt.Errorf("no stack named %s in %s", name, w.Root)
		}
		if hasSvc {
			if !m.services {
				return nil, fmt.Errorf("%s: service targets only work with lint", a)
			}
			if !contains(st.ServiceOrder, svc) {
				return nil, fmt.Errorf("%s has no service %s (have: %s)", name, svc, strings.Join(st.ServiceOrder, ", "))
			}
		}
		if seen[a] {
			continue
		}
		seen[a] = true
		if !st.Enabled() && !m.disabled {
			fmt.Fprintf(errw, "warning: %s is disabled\n", name)
		}
		ts = append(ts, target{Stack: st, Service: svc})
	}
	return ts, nil
}

func names(ss []*workspace.Stack) string { return strings.Join(stackNames(ss), " ") }

func stackNames(ss []*workspace.Stack) []string {
	var out []string
	for _, s := range ss {
		out = append(out, s.Name)
	}
	return out
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// results is the per-target outcome, printed as a summary block when there are
// several, so a failure isn't lost in the scrollback.
type results struct {
	lines  [][2]string
	failed bool
}

func (r *results) add(target, state string) {
	r.lines = append(r.lines, [2]string{target, state})
	if state == "failed" {
		r.failed = true
	}
}

func (r *results) print(w io.Writer) {
	if len(r.lines) < 2 {
		return
	}
	ui.Bold(w, "summary:")
	for _, l := range r.lines {
		lvl := ui.LevelFailed
		switch l[1] {
		case "ok", "running", "down": // down is a state reached, not a failure
			lvl = ui.LevelOK
		case "no containers", "stopped", "starting", "paused", "skipped", "unchanged":
			lvl = ui.LevelWarnState
		}
		if strings.HasPrefix(l[1], "skipped (") { // apply: skipped (needs auth)
			lvl = ui.LevelWarnState
		}
		ui.PrintLevel(w, lvl, "  "+l[0]+": "+l[1])
	}
}

func (r *results) err() error {
	if r.failed {
		return exitError{1}
	}
	return nil
}

// completeStacks completes stack names (and 'all' unless noAll); with services,
// stack/ completes to stack/service.
func (g *globals) completeStacks(filter func(*workspace.Stack) bool, all, services bool) cobra.CompletionFunc {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if err := g.init(cmd); err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		w, err := g.load(cmd.Context())
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		var out []string
		if services && strings.Contains(toComplete, "/") {
			name, _, _ := strings.Cut(toComplete, "/")
			if st := w.Get(name); st != nil {
				for _, s := range st.ServiceOrder {
					out = append(out, name+"/"+s)
				}
			}
			return out, cobra.ShellCompDirectiveNoFileComp
		}
		for _, s := range w.Stacks {
			if (filter == nil || filter(s)) && !contains(args, s.Name) {
				out = append(out, s.Name)
			}
		}
		sort.Strings(out)
		if all && len(args) == 0 {
			out = append(out, "all")
		}
		return out, cobra.ShellCompDirectiveNoFileComp
	}
}
