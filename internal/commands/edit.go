package commands

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/lint"
	"github.com/zblach/stacks/internal/ui"
	"github.com/zblach/stacks/internal/workspace"
)

const editCopy = ".compose.edit.yaml"

func newEdit(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "edit <stack>",
		Short: "Edit compose.yaml in $VISUAL/$EDITOR, lint before saving, then settle",
		Long: `edit works on a copy next to the file (so .env and relative paths resolve), lints
the copy against the whole workspace, and only saves it when it's clean or you say
so, like visudo. The copy's fixed name is the lock: one edit per stack at a time.
After saving it settles the stack: fmt, then offers to bring what runs in line with
x-stacks.disabled.`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: g.completeStacks(nil, false, false),
		RunE: func(cmd *cobra.Command, args []string) error {
			w, err := g.load(cmd.Context())
			if err != nil {
				return err
			}
			st := w.Get(args[0])
			if st == nil {
				return fmt.Errorf("no stack named %s in %s (stacks new %s creates one)", args[0], w.Root, args[0])
			}
			if st.File == "" {
				return fmt.Errorf("%s: no compose file", st.Name)
			}
			saved, err := g.editLoop(cmd, w, st)
			if err != nil || !saved {
				return err
			}
			return g.settle(cmd, st.Name, false, false)
		},
	}
}

// editLoop runs the editor until the copy lints clean, or the user saves anyway or
// discards. It reports whether the file was replaced.
func (g *globals) editLoop(cmd *cobra.Command, w *workspace.Workspace, st *workspace.Stack) (bool, error) {
	errw := stderr(cmd)
	tmp := filepath.Join(st.Dir, editCopy)
	orig, err := os.ReadFile(st.File)
	if err != nil {
		return false, err
	}
	fi, err := os.Stat(st.File)
	if err != nil {
		return false, err
	}
	lock, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fi.Mode().Perm())
	if errors.Is(err, os.ErrExist) {
		return false, fmt.Errorf("%s exists: another edit is running, or remove it if one died", tmp)
	}
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp)
	if _, err := lock.Write(orig); err != nil {
		lock.Close()
		return false, err
	}
	lock.Close()

	for {
		if err := runEditor(cmd.Context(), tmp); err != nil {
			return false, fmt.Errorf("editor failed; %s unchanged", st.File)
		}
		edited, err := os.ReadFile(tmp)
		if err != nil {
			return false, err
		}
		if bytes.Equal(edited, orig) {
			fmt.Fprintf(cmd.OutOrStdout(), "%s: no changes\n", st.Name)
			return false, nil
		}
		// Lint the copy in place of the file, against the rest of the workspace.
		trial := *w
		trial.Stacks = append([]*workspace.Stack{}, w.Stacks...)
		for i, s := range trial.Stacks {
			if s.Name == st.Name {
				trial.Stacks[i] = workspace.LoadStack(cmd.Context(), st.Name, st.Dir, tmp, workspace.Options{Env: g.env})
			}
		}
		res, err := lint.Check(&trial, g.cfg, g.lintOptions(cmd))
		if err != nil {
			return false, err
		}
		if printReport(cmd.OutOrStdout(), st.Name, lint.For(res.Findings, st.Name, ""), false) == 0 {
			break
		}
		choice, err := ui.Choose(st.Name+": lint errors", "edit again", "save anyway", "discard")
		if err != nil {
			choice = "discard"
		}
		if choice == "save anyway" {
			break
		}
		if choice == "discard" {
			fmt.Fprintf(errw, "discarded; %s unchanged\n", st.File)
			return false, exitError{1}
		}
	}
	now, err := os.ReadFile(st.File)
	if err != nil {
		return false, err
	}
	if !bytes.Equal(now, orig) {
		kept := st.File + ".edited"
		if err := os.Rename(tmp, kept); err != nil {
			return false, err
		}
		return false, fmt.Errorf("%s changed while you were editing; your version is in %s", st.File, kept)
	}
	if err := os.Rename(tmp, st.File); err != nil {
		return false, err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "saved %s\n", st.File)
	return true, nil
}

// runEditor opens path in $VISUAL, else $EDITOR, else vi (arguments in the
// variable are fine, such as "code -w").
func runEditor(ctx context.Context, path string) error {
	editor := strings.Fields(firstNonEmpty(os.Getenv("VISUAL"), os.Getenv("EDITOR"), "vi"))
	c := exec.CommandContext(ctx, editor[0], append(editor[1:], path)...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	return c.Run()
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}
