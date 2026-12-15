package commands

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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
		Short: "Edit Compose files in $VISUAL/$EDITOR, lint before saving, then apply",
		Long: `edit works on copies next to the files (so .env and relative paths resolve), lints
the merged copies against the whole workspace, and only saves them when they're clean or you say
so, like visudo. The first copy's fixed name is the lock: one edit per stack at a time.
After saving it runs apply on the stack: fmt, the lint gate, then a plan to bring
what runs in line with the file (asks first).`,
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
			return g.apply(cmd, []string{st.Name}, applyOptions{})
		},
	}
}

// editLoop runs the editor until the merged copies lint clean, or the user saves
// anyway or discards. It reports whether the source files were replaced.
func (g *globals) editLoop(cmd *cobra.Command, w *workspace.Workspace, st *workspace.Stack) (bool, error) {
	errw := stderr(cmd)
	type stagedFile struct {
		originalPath string
		tempPath     string
		original     []byte
	}
	files := st.Files
	if len(files) == 0 {
		files = []string{st.File}
	}
	staged := make([]stagedFile, 0, len(files))
	cleanup := func() {
		for _, file := range staged {
			_ = os.Remove(file.tempPath)
		}
	}
	defer cleanup()
	for i, path := range files {
		original, err := os.ReadFile(path)
		if err != nil {
			return false, err
		}
		fi, err := os.Stat(path)
		if err != nil {
			return false, err
		}
		tempName := editCopy
		if i > 0 {
			tempName = ".compose.edit." + strconv.Itoa(i+1) + ".yaml"
		}
		tempPath := filepath.Join(st.Dir, tempName)
		lock, err := os.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fi.Mode().Perm())
		if errors.Is(err, os.ErrExist) {
			return false, fmt.Errorf("%s exists: another edit is running, or remove it if one died", tempPath)
		}
		if err != nil {
			return false, err
		}
		staged = append(staged, stagedFile{originalPath: path, tempPath: tempPath, original: original})
		if _, err := lock.Write(original); err != nil {
			lock.Close()
			return false, err
		}
		if err := lock.Close(); err != nil {
			return false, err
		}
	}
	tempFiles := make([]string, len(staged))
	for i, file := range staged {
		tempFiles[i] = file.tempPath
	}

	for {
		if err := runEditor(cmd.Context(), tempFiles...); err != nil {
			return false, fmt.Errorf("editor failed; Compose files unchanged")
		}
		changed := false
		for i := range staged {
			edited, err := os.ReadFile(staged[i].tempPath)
			if err != nil {
				return false, err
			}
			if !bytes.Equal(edited, staged[i].original) {
				changed = true
			}
		}
		if !changed {
			fmt.Fprintf(cmd.OutOrStdout(), "%s: no changes\n", st.Name)
			return false, nil
		}
		// Lint the copy in place of the file, against the rest of the workspace.
		var editedFiles []string
		for _, file := range staged {
			editedFiles = append(editedFiles, file.tempPath)
		}
		trial := *w
		trial.Stacks = append([]*workspace.Stack{}, w.Stacks...)
		for i, s := range trial.Stacks {
			if s.Name == st.Name {
				trial.Stacks[i] = workspace.LoadStackFiles(cmd.Context(), st.Name, st.Dir, editedFiles, workspace.Options{Env: g.env})
			}
		}
		res, err := lint.Check(&trial, g.cfg, g.lintOptions(cmd))
		if err != nil {
			return false, err
		}
		if printReport(cmd.OutOrStdout(), st.Name, forStackAndWorkspace(res.Findings, st.Name), false) == 0 {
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
			fmt.Fprintln(errw, "discarded; Compose files unchanged")
			return false, exitError{1}
		}
	}
	for i := range staged {
		now, err := os.ReadFile(staged[i].originalPath)
		if err != nil {
			return false, err
		}
		if !bytes.Equal(now, staged[i].original) {
			for _, file := range staged {
				kept := file.originalPath + ".edited"
				if err := os.Rename(file.tempPath, kept); err != nil {
					return false, err
				}
			}
			return false, fmt.Errorf("Compose files changed while you were editing; your versions are kept beside them as .edited files")
		}
	}
	var saved []int
	for i, file := range staged {
		edited, err := os.ReadFile(file.tempPath)
		if err == nil {
			err = writeKeepMode(file.originalPath, edited)
		}
		if err != nil {
			for j := len(saved) - 1; j >= 0; j-- {
				prior := staged[saved[j]]
				if rollbackErr := writeKeepMode(prior.originalPath, prior.original); rollbackErr != nil {
					return false, fmt.Errorf("save %s: %v; rollback %s: %w", file.originalPath, err, prior.originalPath, rollbackErr)
				}
			}
			return false, fmt.Errorf("save %s: %w; earlier files were restored", file.originalPath, err)
		}
		saved = append(saved, i)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "saved %d Compose file(s) for %s\n", len(staged), st.Name)
	return true, nil
}

// runEditor opens paths in $VISUAL, else $EDITOR, else vi (arguments in the
// variable are fine, such as "code -w").
func runEditor(ctx context.Context, paths ...string) error {
	editor := strings.Fields(firstNonEmpty(os.Getenv("VISUAL"), os.Getenv("EDITOR"), "vi"))
	c := exec.CommandContext(ctx, editor[0], append(editor[1:], paths...)...)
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
