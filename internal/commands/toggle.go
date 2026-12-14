package commands

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/workspace"
	"github.com/zblach/stacks/internal/yamledit"
)

// newToggle builds disable (on) and enable (!on): set or clear x-stacks.disabled,
// then offer to bring the running state in line. Neither starts nor stops anything
// without a yes.
func newToggle(g *globals, on bool) *cobra.Command {
	verb, follow := "enable", "up"
	if on {
		verb, follow = "disable", "down"
	}
	var act bool
	var noAct bool
	cmd := &cobra.Command{
		Use:   verb + " <stack>...",
		Short: map[bool]string{true: "Set x-stacks.disabled: 'all', lint and the picker skip it", false: "Clear x-stacks.disabled"}[on],
		Long: fmt.Sprintf(`%s edits only the compose file: x-stacks.disabled, keeping the rest of the
file byte for byte. Afterwards it offers to %s the stack so what runs matches the
file; --%s does that without asking, --no-%s never does.`, verb, follow, follow, follow),
		Args:              cobra.MinimumNArgs(1),
		ValidArgsFunction: g.completeStacks(func(s *workspace.Stack) bool { return s.Enabled() == on }, false, false),
		RunE: func(cmd *cobra.Command, args []string) error {
			w, err := g.load(cmd.Context())
			if err != nil {
				return err
			}
			var rs results
			for _, name := range args {
				st := w.Get(name)
				if st == nil || st.File == "" {
					fmt.Fprintf(stderr(cmd), "no stack named %s in %s\n", name, w.Root)
					rs.add(name, "failed")
					continue
				}
				if err := toggle(st, on); err != nil {
					fmt.Fprintf(stderr(cmd), "%s: %v\n", name, err)
					rs.add(name, "failed")
					continue
				}
				if st.Settings.Disabled == on {
					fmt.Fprintf(cmd.OutOrStdout(), "%s: already %sd\n", name, verb)
				} else {
					fmt.Fprintf(cmd.OutOrStdout(), "%s: %sd\n", name, verb)
				}
				st.Settings.Disabled = on
				a := ""
				if act {
					a = follow
				} else if noAct {
					a = "no"
				}
				if err := g.transition(cmd, st, a); err != nil {
					fmt.Fprintf(stderr(cmd), "%s: %v\n", name, err)
					rs.add(name, "failed")
					continue
				}
				rs.add(name, "ok")
			}
			rs.print(stderr(cmd))
			return rs.err()
		},
	}
	cmd.Flags().BoolVar(&act, follow, false, follow+" the stack afterwards without asking")
	cmd.Flags().BoolVar(&noAct, "no-"+follow, false, "never "+follow+" the stack; just edit the file")
	cmd.MarkFlagsMutuallyExclusive(follow, "no-"+follow)
	return cmd
}

func toggle(st *workspace.Stack, on bool) error {
	data, err := os.ReadFile(st.File)
	if err != nil {
		return err
	}
	if yamledit.Disabled(data) == on {
		return nil
	}
	out, err := yamledit.SetDisabled(data, on)
	if err != nil {
		return err
	}
	return writeKeepMode(st.File, out)
}

// writeKeepMode replaces path atomically (temp file in the same directory, then
// rename), keeping its permissions.
func writeKeepMode(path string, data []byte) error {
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	tmp, err := os.CreateTemp(dirOf(path), ".stacks-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
