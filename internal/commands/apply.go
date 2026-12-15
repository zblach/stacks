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

// applyOptions are apply's flags; edit and new call apply with the zero value.
type applyOptions struct {
	fix    bool // house-style fixes first (what new does to a pasted sample)
	pull   bool // up --pull always: pick up moved :latest and digest-following tags
	dryRun bool
}

func newApply(g *globals) *cobra.Command {
	var o applyOptions
	cmd := &cobra.Command{
		Use:   "apply [stack...|all]",
		Short: "Bring files and what runs in line: fmt, fixes, monitor, then up in dependency order",
		Long: `apply is the one verb for "make it so", after a hand edit, a git pull or a
disable. Compose still decides what changed inside a stack; apply adds what it
can't: the files, order between stacks, and what no file asks for any more.

  1. files: fmt (shows a diff, asks); with --fix first the house style (the HTTP
     port routed through Traefik behind your middlewares, socket proxies,
     cap_drop, secrets moved to .env) and the fixes lint rules carry (see lint
     --fix). Then the monitor file is regenerated.
  2. lint gate: any ERROR in the targets or the workspace and nothing runs
  3. down: disabled stacks that still run, and projects under the root whose
     directory has no compose file any more (dependents first)
  4. up -d, each stack after the stacks it needs, with --wait when a stack that
     needs it asks for stack_healthy. A stack whose required dependency failed
     is skipped; independent stacks carry on. A stack whose containers still run
     under an old compose project name (a name: added, a directory renamed) is
     offered a takeover: the old project down (never -v) and its volume names
     pinned, so the data comes along.

Dependencies come from references (a router using a middleware another stack
defines, a container name, a URL host) and from x-stacks.depends_on; see
'stacks refs --graph'. Health is whatever the file's own healthchecks say.
--pull also pulls (up --pull always), for :latest and digest-following images.
--dry-run prints the plan and writes nothing. With no stacks named, on a
terminal and without --yes, it first offers every stack ticked (untick to skip
some); then it asks once, after the plan.`,
		ValidArgsFunction: g.completeStacks(nil, true, false),
		RunE: func(cmd *cobra.Command, args []string) error {
			return g.apply(cmd, args, o)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&o.fix, "fix", false, "first fix files up to house style and apply rule fixes (shows a diff, asks)")
	f.BoolVar(&o.pull, "pull", false, "pull images too (up --pull always)")
	f.BoolVar(&o.dryRun, "dry-run", false, "print the plan; write and run nothing")
	return cmd
}

// prepareFiles is apply's step 1: fixes, fmt and the monitor file. It returns the
// workspace as the files now are.
func (g *globals) prepareFiles(cmd *cobra.Command, w *workspace.Workspace, names []string, o applyOptions) (*workspace.Workspace, error) {
	errw := stderr(cmd)
	if o.fix && !o.dryRun {
		for _, n := range names {
			if st := w.Get(n); st != nil && st.Source != nil {
				if err := g.fixStack(cmd, st); err != nil {
					return nil, fmt.Errorf("%s: %w", n, err)
				}
			}
		}
		// apply often runs right after an edit, so the files may differ from HEAD.
		if _, err := g.ruleFixes(cmd, fixOptions{stacks: names, dirty: true}); err != nil {
			return nil, err
		}
		var err error
		if w, err = g.load(cmd.Context()); err != nil {
			return nil, err
		}
	}
	g.quietFmt = true
	defer func() { g.quietFmt = false }()
	canonical := 0
	for _, n := range names {
		st := w.Get(n)
		if st == nil || st.Source == nil { // fmt needs a file that parses; lint says why
			continue
		}
		state, err := g.fmtStack(cmd, st, o.dryRun)
		if state == "unchanged" {
			canonical++
		}
		if errors.Is(err, ui.ErrNoTTY) {
			fmt.Fprintf(errw, "%s: not formatted (no terminal to ask; pass --yes)\n", n)
		} else if err != nil {
			return nil, fmt.Errorf("%s: %w", n, err)
		}
	}
	if canonical > 0 {
		ui.PrintLevel(errw, ui.LevelInfo, fmt.Sprintf("fmt: %d of %d files already canonical", canonical, len(names)))
	}
	w, err := g.load(cmd.Context())
	if err != nil {
		return nil, err
	}
	if !o.dryRun {
		// The monitor file follows the compose files: regenerate it before the
		// gate checks it.
		if err := g.regenMonitor(cmd, w); err != nil {
			return nil, fmt.Errorf("monitor: %w", err)
		}
	}
	return w, nil
}

func (g *globals) apply(cmd *cobra.Command, args []string, o applyOptions) error {
	ctx := cmd.Context()
	w, err := g.load(ctx)
	if err != nil {
		return err
	}
	ts, err := g.targets(cmd, w, args, pickMode{defaultAll: true, disabled: true, pickAll: true})
	if err != nil {
		return err
	}
	if len(args) == 0 && len(ts) < len(w.Stacks) {
		args = targetNames(ts) // a subset was picked; don't ask again below
	}
	errw, out := stderr(cmd), cmd.OutOrStdout()
	if w, err = g.prepareFiles(cmd, w, targetNames(ts), o); err != nil {
		return err
	}
	if ts, err = g.targets(cmd, w, args, pickMode{defaultAll: true, disabled: true}); err != nil {
		return err
	}
	ui.PrintLevel(errw, ui.LevelInfo, g.composeLine(cmd))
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

	takeovers := map[string]*takeover{}
	for _, n := range upOrder {
		if tk := g.preflight(ctx, w.Get(n)); !tk.empty() {
			if err := g.planTakeover(cmd, w.Get(n), tk); err != nil {
				return fmt.Errorf("%s: %w", n, err)
			}
			takeovers[n] = tk
		}
	}

	ui.Bold(out, "plan:")
	downW := ui.Styled(ui.LevelError, "down")
	upW := ui.Styled(ui.LevelOK, "up  ")
	note := func(s string) string { return ui.Styled(ui.LevelInfo, s) }
	for _, n := range downOrder {
		ui.Println(out, "  "+downW+"  "+ui.Strong(n)+note(" (disabled)"))
	}
	for _, p := range orphans {
		ui.Println(out, "  "+downW+"  "+ui.Strong(p.Name)+note(" (no compose file in "+filepath.Dir(firstFile(p))+")"))
	}
	for _, n := range upOrder {
		var needs []string
		for _, e := range gr.Needs(n) {
			needs = append(needs, e.To)
		}
		line := "  " + upW + "  " + ui.Strong(n)
		if wait[n] {
			line += " --wait"
		}
		if len(needs) > 0 {
			line += note("  (after " + strings.Join(needs, ", ") + ")")
		}
		if tk := takeovers[n]; tk != nil {
			line += ui.Styled(ui.LevelWarn, "  (first: down project "+strings.Join(tk.old, ", ")+", volumes kept)")
		}
		ui.Println(out, line)
	}
	if len(downOrder)+len(orphans)+len(upOrder) == 0 {
		ui.PrintLevel(out, ui.LevelInfo, "  nothing to do")
	}
	if o.dryRun {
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
		st := w.Get(n)
		if tk := takeovers[n]; tk != nil {
			if err := g.takeOver(cmd, st, tk); err != nil {
				fmt.Fprintf(errw, "%s: %v\n", n, err)
				state[n] = "failed"
				rs.add(n, "failed")
				continue
			}
		}
		a := []string{"up", "-d"}
		if wait[n] {
			a = append(a, "--wait")
		}
		if o.pull {
			a = append(a, "--pull", "always")
		}
		if err := r.Run(ctx, st.Dir, a...); err != nil {
			state[n] = "failed"
			rs.add(n, "failed")
			continue
		}
		state[n] = "ok"
		rs.add(n, "ok")
	}
	rs.print(errw)
	return rs.err()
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
