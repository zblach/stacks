package commands

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/compose"
	"github.com/zblach/stacks/internal/deps"
	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/lint"
	"github.com/zblach/stacks/internal/ui"
	"github.com/zblach/stacks/internal/workspace"
)

func newApply(g *globals) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "apply [stack...|all]",
		Short: "Bring what runs in line with the files, stacks in dependency order",
		Long: `apply does the one deploy job Compose can't: order between stacks, and taking
down what no file asks for any more. Compose still decides what changed.

  1. lint gate: any ERROR in the targets or the workspace and nothing runs
  2. down: disabled stacks that still run, and projects under the root whose
     directory has no compose file any more (dependents first)
  3. up -d, each stack after the stacks it needs (a stack whose containers still
     run under an old project name stops here: see stacks adopt), with --wait when a stack that
     needs it asks for stack_healthy. A stack whose required dependency failed is
     skipped; independent stacks carry on.

Dependencies come from references (a router using a middleware another stack
defines, a container name, a URL host) and from x-stacks.depends_on; see
'stacks refs --graph'. Health is whatever the file's own healthchecks say.
--dry-run prints the plan. Without --yes it asks once, after the plan.`,
		ValidArgsFunction: g.completeStacks(nil, true, false),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			w, err := g.load(ctx)
			if err != nil {
				return err
			}
			ts, err := g.targets(cmd, w, args, pickMode{defaultAll: true, disabled: true})
			if err != nil {
				return err
			}
			errw, out := stderr(cmd), cmd.OutOrStdout()
			fmt.Fprintln(errw, g.composeLine(cmd))
			res, err := lint.Check(w, g.cfg, g.lintOptions(cmd))
			if err != nil {
				return err
			}
			blocked := false
			for _, t := range ts {
				if t.Stack.Enabled() && !gate(errw, res, t.Stack) {
					blocked = true
				}
			}
			if blocked {
				return exitError{1}
			}

			r := g.compose(cmd)
			gr, _ := deps.Build(w, facts.Derive(w))
			var up, down []string
			inTargets := map[string]bool{}
			for _, t := range ts {
				inTargets[t.Stack.Name] = true
				if t.Stack.Enabled() {
					up = append(up, t.Stack.Name)
					continue
				}
				if n, err := running(cmd, r, t.Stack); err != nil {
					return err
				} else if n > 0 {
					down = append(down, t.Stack.Name)
				}
			}
			orphans, err := orphanProjects(cmd, r, w)
			if err != nil {
				fmt.Fprintf(errw, "can't list compose projects (%v); skipping removed stacks\n", err)
			}
			full := len(args) == 0 || (len(args) == 1 && args[0] == "all")
			if !full {
				orphans = nil // a removed stack is never a named target
			}
			upOrder, cycle := gr.Order(up)
			if cycle != nil {
				return fmt.Errorf("stacks depend on each other in a loop: %s", strings.Join(cycle, " -> "))
			}
			downOrder, _ := gr.Order(down)
			for i, j := 0, len(downOrder)-1; i < j; i, j = i+1, j-1 { // dependents first
				downOrder[i], downOrder[j] = downOrder[j], downOrder[i]
			}
			wait := map[string]bool{}
			for _, e := range gr.Edges {
				if e.Condition == workspace.StackHealthy && inTargets[e.From] {
					wait[e.To] = true
				}
			}

			ui.Bold(out, "plan:")
			for _, n := range downOrder {
				fmt.Fprintf(out, "  down  %s (disabled)\n", n)
			}
			for _, p := range orphans {
				fmt.Fprintf(out, "  down  %s (no compose file in %s)\n", p.Name, filepath.Dir(firstFile(p)))
			}
			for _, n := range upOrder {
				var needs []string
				for _, e := range gr.Needs(n) {
					needs = append(needs, e.To)
				}
				line := "  up    " + n
				if wait[n] {
					line += " --wait"
				}
				if len(needs) > 0 {
					line += "  (after " + strings.Join(needs, ", ") + ")"
				}
				fmt.Fprintln(out, line)
			}
			if dryRun {
				return nil
			}
			if !g.yes {
				ok, err := ui.Confirm("Apply?")
				if errors.Is(err, ui.ErrNoTTY) {
					return fmt.Errorf("no terminal to ask; pass --yes, or --dry-run to only see the plan")
				}
				if err != nil || !ok {
					return err
				}
			}

			var rs results
			for _, n := range downOrder {
				ui.Heading(errw, "== "+n)
				if err := r.Run(ctx, w.Get(n).Dir, "down"); err != nil {
					rs.add(n, "failed")
					continue
				}
				rs.add(n, "down")
			}
			for _, p := range orphans {
				ui.Heading(errw, "== "+p.Name)
				if err := r.Run(ctx, "", "-p", p.Name, "down"); err != nil {
					rs.add(p.Name, "failed")
					continue
				}
				rs.add(p.Name, "down")
			}
			state := map[string]string{}
			for _, n := range upOrder {
				var broken []string
				for _, e := range gr.Needs(n) {
					if s, ok := state[e.To]; ok && s != "ok" && e.Required {
						broken = append(broken, e.To)
					}
				}
				if len(broken) > 0 {
					state[n] = "skipped"
					rs.add(n, "skipped (needs "+strings.Join(broken, ", ")+")")
					continue
				}
				ui.Heading(errw, "== "+n)
				if tk := g.preflight(ctx, w.Get(n)); !tk.empty() {
					tk.report(errw, n)
					state[n] = "failed"
					rs.add(n, "failed")
					continue
				}
				a := []string{"up", "-d"}
				if wait[n] {
					a = append(a, "--wait")
				}
				if err := r.Run(ctx, w.Get(n).Dir, a...); err != nil {
					state[n] = "failed"
					rs.add(n, "failed")
					continue
				}
				state[n] = "ok"
				rs.add(n, "ok")
			}
			rs.print(errw)
			return rs.err()
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print the plan and run nothing")
	return cmd
}

func running(cmd *cobra.Command, r *compose.Runner, st *workspace.Stack) (int, error) {
	cs, err := r.PS(cmd.Context(), st.Dir)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", st.Name, err)
	}
	n := 0
	for _, c := range cs {
		if c.State == "running" {
			n++
		}
	}
	return n, nil
}

// orphanProjects are compose projects whose files sit in a directory under the
// root that no longer holds a stack: the file was removed, the containers weren't.
func orphanProjects(cmd *cobra.Command, r *compose.Runner, w *workspace.Workspace) ([]compose.Project, error) {
	ps, err := r.Ls(cmd.Context())
	if err != nil {
		return nil, err
	}
	stackDirs := map[string]bool{}
	for _, st := range w.Stacks {
		if st.File != "" {
			stackDirs[filepath.Clean(st.Dir)] = true
		}
	}
	var out []compose.Project
	for _, p := range ps {
		f := firstFile(p)
		if f == "" {
			continue
		}
		dir := filepath.Clean(filepath.Dir(f))
		if filepath.Dir(dir) != filepath.Clean(w.Root) || stackDirs[dir] {
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func firstFile(p compose.Project) string {
	f, _, _ := strings.Cut(p.ConfigFiles, ",")
	return strings.TrimSpace(f)
}
