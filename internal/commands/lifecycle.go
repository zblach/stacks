package commands

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/deps"
	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/lint"
	"github.com/zblach/stacks/internal/ui"
	"github.com/zblach/stacks/internal/workspace"
)

// newDown takes stacks down, dependents first, asking first.
func newDown(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:               "down [stack...|all]",
		Short:             "Run docker compose down in each stack, dependents first (asks first)",
		ValidArgsFunction: g.completeStacks(nil, true, false),
		RunE: func(cmd *cobra.Command, args []string) error {
			w, err := g.load(cmd.Context())
			if err != nil {
				return err
			}
			ts, err := g.targets(cmd, w, args, pickMode{})
			if err != nil {
				return err
			}
			ts = orderTargets(w, ts, true)
			if !g.yes {
				ok, err := ui.Confirm("Take down: " + strings.Join(targetNames(ts), " ") + "?")
				if err != nil {
					return err
				}
				if !ok {
					return nil
				}
			}
			errw := stderr(cmd)
			fmt.Fprintln(errw, g.composeLine(cmd))
			r := g.compose(cmd)
			var rs results
			for _, t := range ts {
				ui.Heading(errw, "== "+t.Stack.Name)
				if err := r.Run(cmd.Context(), t.Stack.Dir, "down"); err != nil {
					rs.add(t.Stack.Name, "failed")
					continue
				}
				rs.add(t.Stack.Name, "ok")
			}
			rs.print(errw)
			return rs.err()
		},
	}
}

func targetNames(ts []target) []string {
	var out []string
	for _, t := range ts {
		out = append(out, t.String())
	}
	return out
}

// transition settles a stack's running state against its declared one, after
// disable or enable changed the file. It never acts silently:
// disabling offers a down, enabling offers an up (lint-gated). Without a terminal it
// only says what to run. act is the verb already agreed to ("down", "up"), "no" to
// only say what to run, or "" to ask.
func (g *globals) transition(cmd *cobra.Command, st *workspace.Stack, act string) error {
	errw := stderr(cmd)
	cs, err := g.compose(cmd).PS(cmd.Context(), st.Dir)
	if err != nil {
		return fmt.Errorf("%s: %w", st.Name, err)
	}
	running := 0
	for _, c := range cs {
		if c.State == "running" {
			running++
		}
	}
	var verb, q string
	switch {
	case !st.Enabled() && running > 0:
		verb, q = "down", fmt.Sprintf("%s is disabled but %d container(s) are running. Take it down now?", st.Name, running)
	case st.Enabled() && running == 0:
		verb, q = "up", fmt.Sprintf("%s is enabled but not running. Bring it up now?", st.Name)
	default:
		return nil
	}
	switch act {
	case verb:
	case "":
		ok, err := ui.Confirm(q)
		if errors.Is(err, ui.ErrNoTTY) {
			fmt.Fprintf(errw, "%s: to match, run: stacks %s %s\n", st.Name, map[string]string{"up": "apply", "down": "down"}[verb], st.Name)
			return nil
		}
		if err != nil || !ok {
			return err
		}
	default:
		fmt.Fprintf(errw, "%s: to match, run: stacks %s %s\n", st.Name, map[string]string{"up": "apply", "down": "down"}[verb], st.Name)
		return nil
	}
	if verb == "up" {
		w, err := g.load(cmd.Context())
		if err != nil {
			return err
		}
		res, err := lint.Check(w, g.cfg, g.lintOptions(cmd))
		if err != nil {
			return err
		}
		if fresh := w.Get(st.Name); fresh != nil && !gate(errw, res, fresh) {
			return exitError{1}
		}
		return g.compose(cmd).Run(cmd.Context(), st.Dir, "up", "-d")
	}
	return g.compose(cmd).Run(cmd.Context(), st.Dir, "down")
}

// orderTargets puts stack targets in dependency order (each after the stacks it
// needs; see refs --graph), or the reverse for down. A cycle leaves the order as
// it was: lint reports the cycle and the gate stops up.
func orderTargets(w *workspace.Workspace, ts []target, reverse bool) []target {
	g, _ := deps.Build(w, facts.Derive(w))
	var names []string
	by := map[string][]target{}
	for _, t := range ts {
		if _, ok := by[t.Stack.Name]; !ok {
			names = append(names, t.Stack.Name)
		}
		by[t.Stack.Name] = append(by[t.Stack.Name], t)
	}
	order, cycle := g.Order(names)
	if cycle != nil {
		return ts
	}
	if reverse {
		for i, j := 0, len(order)-1; i < j; i, j = i+1, j-1 {
			order[i], order[j] = order[j], order[i]
		}
	}
	var out []target
	for _, n := range order {
		out = append(out, by[n]...)
	}
	return out
}
