// Package commands holds one file per stacks command. A command file parses flags,
// loads the workspace, calls one package and prints: no business logic lives here.
package commands

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/compose"
	"github.com/zblach/stacks/internal/config"
	"github.com/zblach/stacks/internal/workspace"
)

// globals are the flags every command shares, and the config they resolve to.
type globals struct {
	root   string
	config string
	yes    bool

	cfg            *config.Config
	env            []string // interpolation env for tests; nil means the process env
	composeVersion *string  // cached compose version; nil until asked
}

// NewRoot builds the stacks command tree.
func NewRoot(version string) *cobra.Command {
	g := &globals{}
	root := &cobra.Command{
		Use:   "stacks",
		Short: "Lint and run a directory of docker compose stacks",
		Long: `stacks keeps a directory of compose stacks (one per subdirectory) honest: one
lint over the whole workspace, a gate in front of up and update, and the edits
(fmt, disable, enable, update) that keep compose.yaml the only state.

Targets are stack names, stack/service (lint), or 'all'. lint and status default to
every enabled stack; other commands ask, or take 'all'.`,
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Annotations["stacks.config-free"] == "true" {
				return nil
			}
			return g.init(cmd)
		},
	}
	root.SetVersionTemplate("stacks {{.Version}}\n")
	f := root.PersistentFlags()
	f.StringVar(&g.root, "root", "", "directory of stacks (default: config root, STACKS_ROOT, ~/custom_apps)")
	f.StringVar(&g.config, "config", "", "config file (default: STACKS_CONFIG, ~/.config/stacks/config.yaml)")
	f.BoolVarP(&g.yes, "yes", "y", false, "answer yes to every question (for scripts)")

	root.AddGroup(
		&cobra.Group{ID: "check", Title: "Check"},
		&cobra.Group{ID: "run", Title: "Run"},
		&cobra.Group{ID: "edit", Title: "Edit"},
	)
	add := func(group string, cs ...*cobra.Command) {
		for _, c := range cs {
			c.GroupID = group
			root.AddCommand(c)
		}
	}
	add("check", newLint(g), newStatus(g), newList(g), newRefs(g), newRules(g))
	add("run", newApply(g), newCompose(g, "up"), newCompose(g, "down"), newCompose(g, "pull"), newUpdate(g), newPrune(g))
	add("edit", newStyle(g), newFmt(g), newToggle(g, true), newToggle(g, false), newNew(g), newEdit(g), newSettle(g), newMonitor(g), newMigrateConfig(g))
	root.AddCommand(newDebug(g))
	root.AddCommand(newConfig())
	return root
}

func (g *globals) init(cmd *cobra.Command) error {
	if g.cfg != nil {
		return nil
	}
	cfg, err := config.Load(g.config)
	if err != nil {
		return err
	}
	if g.root != "" {
		cfg.Root = config.Expand(g.root)
	}
	g.cfg = cfg
	return nil
}

// load reads the whole workspace. Every command loads all of it: rules are
// workspace-wide, and a load is cheap next to anything compose does.
func (g *globals) load(ctx context.Context) (*workspace.Workspace, error) {
	w, err := workspace.Load(ctx, g.cfg.Root, workspace.Options{Env: g.env})
	if err != nil {
		return nil, err
	}
	if len(w.Stacks) == 0 {
		return nil, fmt.Errorf("no stacks found in %s (set root in the config, STACKS_ROOT or --root)", g.cfg.Root)
	}
	return w, nil
}

func (g *globals) compose(cmd *cobra.Command) *compose.Runner {
	r := compose.New(g.cfg.Compose.Command)
	r.Stdout, r.Stderr = cmd.OutOrStdout(), cmd.ErrOrStderr()
	return r
}

func stderr(cmd *cobra.Command) io.Writer { return cmd.ErrOrStderr() }

// exitError carries an exit code without printing anything more: the command has
// already said what went wrong.
type exitError struct{ code int }

func (e exitError) Error() string { return fmt.Sprintf("exit %d", e.code) }

// ExitCode maps an Execute error to a process exit code.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	if e, ok := err.(exitError); ok {
		return e.code
	}
	return 1
}

// Quiet reports whether err has already been reported to the user.
func Quiet(err error) bool {
	_, ok := err.(exitError)
	return ok
}
