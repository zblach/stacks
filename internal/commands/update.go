package commands

import (
	"fmt"
	"os"
	"sort"

	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/lint"
	"github.com/zblach/stacks/internal/ui"
	"github.com/zblach/stacks/internal/updates"
	"github.com/zblach/stacks/internal/workspace"
	"github.com/zblach/stacks/internal/yamledit"
)

func newUpdate(g *globals) *cobra.Command {
	var noLint, dryRun bool
	var source string
	cmd := &cobra.Command{
		Use:   "update [stack...|all]",
		Short: "Bump image tags in compose.yaml, then pull and up (asks once)",
		Long: `update finds newer tags (updates.source: registry, the default, or wud), writes
them into compose.yaml and shows the diff, asks once for the whole batch, then
lint-gates and pulls every stack before any stack is recreated. A stack that fails
the gate or the pull keeps running as it was (its file stays bumped: fix it, or
git checkout it).

Tags are compared number by number. Candidates must match wud.tag.include (or
x-stacks.update.tag), else the current tag's own shape: 1.27.0 only moves to
d.d.d tags, v2.5.0-alpine only to vd.d.d-alpine. Digest-pinned and :latest
images are left to 'stacks pull'.`,
		ValidArgsFunction: g.completeStacks(nil, true, false),
		RunE: func(cmd *cobra.Command, args []string) error {
			w, err := g.load(cmd.Context())
			if err != nil {
				return err
			}
			if len(args) == 0 {
				args = []string{"all"}
			}
			ts, err := g.targets(cmd, w, args, pickMode{})
			if err != nil {
				return err
			}
			if source == "" {
				source = g.cfg.Updates.Source
			}
			var src updates.Source
			switch source {
			case "registry":
				src = updates.Registry{}
			case "wud":
				src = updates.WUD{URL: g.cfg.Updates.WUD.URL, AuthHeaderFile: g.cfg.Updates.WUD.AuthHeaderFile}
			default:
				return fmt.Errorf("updates.source: want registry or wud, got %q", source)
			}
			errw, out := stderr(cmd), cmd.OutOrStdout()
			f := facts.Derive(w)
			targets := updateTargets(ts, f)
			fmt.Fprintf(errw, "checking %d image(s) via %s\n", len(targets), src.Name())
			bumps, notes, err := src.Check(cmd.Context(), targets)
			if err != nil {
				return err
			}
			for _, n := range notes {
				fmt.Fprintf(errw, "  %s/%s: %s\n", n.Stack, n.Service, n.Why)
			}
			if len(bumps) == 0 {
				fmt.Fprintln(out, "nothing to update")
				return nil
			}
			var rows [][]string
			for _, b := range bumps {
				rows = append(rows, []string{b.Stack, b.Service, b.Current, b.Latest})
			}
			ui.Table(out, []string{"STACK", "SERVICE", "CURRENT", "LATEST"}, rows)

			// Edit in memory and show every diff before anything is written.
			edits, order, err := applyBumps(w, bumps)
			if err != nil {
				return err
			}
			for _, name := range order {
				ui.Heading(out, "== "+name)
				st := w.Get(name)
				old, _ := os.ReadFile(st.File)
				showDiff(out, st.File, old, edits[name])
			}
			if dryRun {
				return nil
			}
			if !g.yes {
				ok, err := ui.Confirm("Apply?")
				if err != nil {
					return err
				}
				if !ok {
					return nil
				}
			}
			var rs results
			for _, name := range order {
				if err := writeKeepMode(w.Get(name).File, edits[name]); err != nil {
					fmt.Fprintf(errw, "%s: %v\n", name, err)
					rs.add(name, "failed")
				}
			}
			// Gate and pull everything before recreating anything.
			w, err = g.load(cmd.Context())
			if err != nil {
				return err
			}
			var res *lint.Result
			if !noLint {
				if res, err = lint.Check(w, g.cfg, g.lintOptions(cmd)); err != nil {
					return err
				}
			}
			r := g.compose(cmd)
			ready := map[string]bool{}
			for _, name := range order {
				st := w.Get(name)
				ui.Heading(errw, "== "+name+" (pull)")
				if res != nil && !gate(errw, res, st) {
					rs.add(name, "failed")
					continue
				}
				if err := r.Run(cmd.Context(), st.Dir, "pull"); err != nil {
					rs.add(name, "failed")
					continue
				}
				ready[name] = true
			}
			for _, name := range order {
				if !ready[name] {
					continue
				}
				ui.Heading(errw, "== "+name)
				if err := r.Run(cmd.Context(), w.Get(name).Dir, "up", "-d"); err != nil {
					rs.add(name, "failed")
					continue
				}
				rs.add(name, "ok")
			}
			rs.print(errw)
			return rs.err()
		},
	}
	f := cmd.Flags()
	f.BoolVar(&noLint, "no-lint", false, "skip the lint gate")
	f.BoolVarP(&dryRun, "dry-run", "n", false, "show the bumps and diffs, write nothing")
	f.StringVar(&source, "source", "", "registry or wud (default: updates.source in the config)")
	_ = cmd.RegisterFlagCompletionFunc("source", cobra.FixedCompletions([]string{"registry", "wud"}, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

// updateTargets lists every service with an image in the target stacks, carrying
// its tag filters. A service with wud.watch=false is skipped: it opted out.
func updateTargets(ts []target, f *facts.Facts) []updates.Target {
	var out []updates.Target
	for _, t := range ts {
		st := t.Stack
		for _, svc := range st.ServiceOrder {
			s := f.Service(st.Name, svc)
			if s == nil || s.Image == "" {
				continue
			}
			ut := updates.Target{Stack: st.Name, Service: svc, Container: s.ContainerName, Image: s.Image}
			if s.Watch != nil {
				if s.Watch.WatchSet && !s.Watch.Watch {
					continue
				}
				ut.Include, ut.Exclude, ut.Digest = s.Watch.TagInclude, s.Watch.TagExclude, s.Watch.Digest
			}
			if tag := st.ServiceSettings[svc].UpdateTag; tag != "" {
				ut.Include = tag
			}
			out = append(out, ut)
		}
	}
	return out
}

// applyBumps rewrites each stack's file in memory. The image in the file must be
// the resolved one (no ${VARS}); otherwise the bump is refused, not guessed.
func applyBumps(w *workspace.Workspace, bumps []updates.Bump) (map[string][]byte, []string, error) {
	edits := map[string][]byte{}
	for _, b := range bumps {
		st := w.Get(b.Stack)
		data, ok := edits[b.Stack]
		if !ok {
			var err error
			if data, err = os.ReadFile(st.File); err != nil {
				return nil, nil, err
			}
		}
		written := yamledit.Image(data, b.Service)
		if written != b.Target.Image {
			return nil, nil, fmt.Errorf("%s/%s: image is %q in the file but %q resolved; bump it by hand", b.Stack, b.Service, written, b.Target.Image)
		}
		next, err := yamledit.SetImage(data, b.Service, b.Image())
		if err != nil {
			return nil, nil, fmt.Errorf("%s/%s: %w", b.Stack, b.Service, err)
		}
		edits[b.Stack] = next
	}
	order := make([]string, 0, len(edits))
	for k := range edits {
		order = append(order, k)
	}
	sort.Strings(order)
	return edits, order, nil
}
