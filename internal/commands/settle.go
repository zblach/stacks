package commands

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/lint"
	"github.com/zblach/stacks/internal/ui"
	"github.com/zblach/stacks/internal/workspace"
	"github.com/zblach/stacks/internal/yamledit"
)

func newSettle(g *globals) *cobra.Command {
	var fixIt bool
	cmd := &cobra.Command{
		Use:   "settle [stack...|all]",
		Short: "After a hand edit: fmt, lint, and bring what runs in line with the file",
		Long: `settle is what edit runs after saving, for files changed any other way (vim, git
pull, a patch): fmt (shows a diff, asks), the monitor file regenerated (see
'stacks monitor'), lint (exit 1 on errors), then the
enable/disable transition. A stack disabled but still running is offered a down; one
enabled but not running is offered an up (lint-gated). Nothing starts or stops
without a yes.

--fix first brings the file up to the house style learned from your other stacks
(what 'stacks new' does to a pasted sample): the HTTP port routed through Traefik
behind your middlewares instead of published, configured tracker metadata where applicable,
docker.sock swapped for a read-only socket proxy, cap_drop/no-new-privileges, literal secrets moved to .env,
bare ${VARS} guarded. Learned values can be pinned in the config's style section.
Then it applies the fixes lint rules carry (see lint --fix), such as removing
homepage.* labels once the homepage ruleset is disabled.
It never touches a service that's already routed, and running it twice changes
nothing.

With no stacks it settles the ones whose compose file differs from git HEAD in the
root's repository; outside a repository, name them or pass 'all'.`,
		ValidArgsFunction: g.completeStacks(nil, true, false),
		RunE: func(cmd *cobra.Command, args []string) error {
			w, err := g.load(cmd.Context())
			if err != nil {
				return err
			}
			var names []string
			if len(args) == 0 {
				changed, err := changedSinceHead(cmd.Context(), w)
				if err != nil {
					return fmt.Errorf("%v; name the stacks to settle, or 'all'", err)
				}
				if len(changed) == 0 {
					fmt.Fprintln(cmd.OutOrStdout(), "nothing changed since HEAD")
					return nil
				}
				names = changed
			} else {
				ts, err := g.targets(cmd, w, args, pickMode{disabled: true})
				if err != nil {
					return err
				}
				names = targetNames(ts)
			}
			var rs results
			for _, n := range names {
				if err := g.settle(cmd, n, len(names) > 1, fixIt); err != nil {
					if !Quiet(err) {
						fmt.Fprintf(stderr(cmd), "%s: %v\n", n, err)
					}
					rs.add(n, "failed")
					continue
				}
				rs.add(n, "ok")
			}
			rs.print(stderr(cmd))
			return rs.err()
		},
	}
	cmd.Flags().BoolVar(&fixIt, "fix", false, "first fix the file up to house style (shows a diff, asks)")
	return cmd
}

// settle runs fmt, lint and the transition for one stack, reloading in between so
// each step sees the file as the previous one left it.
func (g *globals) settle(cmd *cobra.Command, name string, heading, fixIt bool) error {
	w, err := g.load(cmd.Context())
	if err != nil {
		return err
	}
	st := w.Get(name)
	if st == nil {
		return fmt.Errorf("no stack named %s", name)
	}
	if heading {
		fmt.Fprintf(stderr(cmd), "== %s\n", name)
	}
	if fixIt && st.Source != nil {
		if err := g.fixStack(cmd, st); err != nil {
			return err
		}
		// Then the fixes lint rules carry. settle runs after an edit, so the file is
		// expected to differ from HEAD.
		if _, err := g.ruleFixes(cmd, fixOptions{stacks: []string{name}, dirty: true}); err != nil {
			return err
		}
		if w, err = g.load(cmd.Context()); err != nil {
			return err
		}
		st = w.Get(name)
	}
	if st.Source != nil { // fmt needs a file that parses; lint will say why it doesn't
		if _, err := g.fmtStack(cmd, st, false); errors.Is(err, ui.ErrNoTTY) {
			fmt.Fprintf(stderr(cmd), "%s: not formatted (no terminal to ask; stacks --yes fmt %s)\n", name, name)
		} else if err != nil {
			return err
		}
		if w, err = g.load(cmd.Context()); err != nil {
			return err
		}
		st = w.Get(name)
	}
	// The monitor file follows the compose files, so regenerate it before the
	// gate checks it.
	if err := g.settleMonitor(cmd, w); err != nil {
		return fmt.Errorf("monitor: %w", err)
	}
	res, err := lint.Check(w, g.cfg, g.lintOptions(cmd))
	if err != nil {
		return err
	}
	if printReport(cmd.OutOrStdout(), name, forStackAndWorkspace(res.Findings, name), false) > 0 {
		return exitError{1}
	}
	if was, ok := disabledAtHead(cmd.Context(), st); ok && was != st.Settings.Disabled {
		state := map[bool]string{true: "disabled", false: "enabled"}[st.Settings.Disabled]
		fmt.Fprintf(cmd.OutOrStdout(), "%s: %s since HEAD\n", name, state)
	}
	return g.transition(cmd, st, "")
}

// changedSinceHead lists stacks whose compose file differs from HEAD (or is new).
func changedSinceHead(ctx context.Context, w *workspace.Workspace) ([]string, error) {
	if err := exec.CommandContext(ctx, "git", "-C", w.Root, "rev-parse", "--verify", "-q", "HEAD").Run(); err != nil {
		return nil, errors.New(w.Root + " is not a git repository with a commit")
	}
	var out []string
	for _, st := range w.Stacks {
		if st.File == "" {
			continue
		}
		rel := filepath.Base(st.File)
		// diff --quiet: 1 when changed. ls-files: untracked files are changes too.
		diff := exec.CommandContext(ctx, "git", "-C", st.Dir, "diff", "--quiet", "HEAD", "--", rel)
		tracked := exec.CommandContext(ctx, "git", "-C", st.Dir, "ls-files", "--error-unmatch", "--", rel)
		if tracked.Run() != nil || diff.Run() != nil {
			out = append(out, st.Name)
		}
	}
	return out, nil
}

// disabledAtHead reads x-stacks.disabled from the committed file.
func disabledAtHead(ctx context.Context, st *workspace.Stack) (bool, bool) {
	data, err := exec.CommandContext(ctx, "git", "-C", st.Dir, "show", "HEAD:./"+filepath.Base(st.File)).Output()
	if err != nil {
		return false, false
	}
	return yamledit.Disabled(data), true
}
