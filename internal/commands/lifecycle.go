package commands

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/lint"
	"github.com/zblach/stacks/internal/ui"
	"github.com/zblach/stacks/internal/workspace"
)

// newCompose builds up, down and pull: compose in each stack, with up gated on lint
// and down asking first.
func newCompose(g *globals, verb string) *cobra.Command {
	var noLint bool
	short := map[string]string{
		"up":   "Lint, then docker compose up -d, in each stack",
		"down": "Run docker compose down in each stack (asks first)",
		"pull": "Run docker compose pull in each stack",
	}[verb]
	cmd := &cobra.Command{
		Use:               verb + " [stack...|all]",
		Short:             short,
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
			if verb == "down" && !g.yes {
				ok, err := ui.Confirm("Take down: " + strings.Join(targetNames(ts), " ") + "?")
				if err != nil {
					return err
				}
				if !ok {
					return nil
				}
			}
			var res *lint.Result
			if verb == "up" && !noLint {
				if res, err = lint.Check(w, g.cfg, g.lintOptions(cmd)); err != nil {
					return err
				}
			}
			errw := stderr(cmd)
			fmt.Fprintf(errw, "+ stacks %s %s\n", verb, strings.Join(targetNames(ts), " "))
			r := g.compose(cmd)
			var rs results
			for _, t := range ts {
				ui.Heading(errw, "== "+t.Stack.Name)
				if res != nil && !gate(errw, res, t.Stack) {
					rs.add(t.Stack.Name, "failed")
					continue
				}
				a := []string{verb}
				if verb == "up" {
					a = append(a, "-d")
				}
				if err := r.Run(cmd.Context(), t.Stack.Dir, a...); err != nil {
					rs.add(t.Stack.Name, "failed")
					continue
				}
				rs.add(t.Stack.Name, "ok")
			}
			rs.print(errw)
			return rs.err()
		},
	}
	if verb == "up" {
		cmd.Flags().BoolVar(&noLint, "no-lint", false, "skip the lint gate")
	}
	return cmd
}

func newPrune(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "prune",
		Short: "Run docker image prune (asks, as docker does)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a := []string{"image", "prune"}
			if g.yes {
				a = append(a, "--force")
			}
			fmt.Fprintln(stderr(cmd), "+ docker "+strings.Join(a, " "))
			c := exec.CommandContext(cmd.Context(), "docker", a...)
			c.Stdin, c.Stdout, c.Stderr = os.Stdin, cmd.OutOrStdout(), stderr(cmd)
			return c.Run()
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
// disable, enable, edit or settle changed the file. It never acts silently:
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
			fmt.Fprintf(errw, "%s: to match, run: stacks %s %s\n", st.Name, verb, st.Name)
			return nil
		}
		if err != nil || !ok {
			return err
		}
	default:
		fmt.Fprintf(errw, "%s: to match, run: stacks %s %s\n", st.Name, verb, st.Name)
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
