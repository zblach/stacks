package commands

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/ui"
)

var stackName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

const pasteHint = "# Paste a compose file here (an upstream sample is fine), save and quit.\n# stacks then applies house style, configured tracker metadata, socket proxy, and hardening.\n"

func newNew(g *globals) *cobra.Command {
	var (
		from   string
		noEdit bool
	)
	cmd := &cobra.Command{
		Use:   "new <name>",
		Short: "Create a stack: paste a compose sample, fix it up to house style, apply",
		Long: `new opens your editor on a scratch file. Paste an upstream compose sample, save
and quit, and stacks fixes it up to the house style it learned from your other
stacks (see 'stacks apply --fix'): the HTTP port routed through Traefik behind your
middlewares instead of published, configured tracker metadata where applicable,
docker.sock swapped for a read-only
socket proxy, hardening, literal secrets moved to .env. You see one diff and the
notes, then write, edit the paste again, or discard.

The stack is built in a scratch directory and moved into place only once written,
with .env (0600, holding any moved secrets) and data/; then apply runs (lint,
and a plan to bring it up). --from FILE seeds the editor; with --no-edit the file
is fixed and written without an editor or a question (for scripts).`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if !stackName.MatchString(name) || name == "all" {
				return fmt.Errorf("invalid stack name %s: lowercase letters, digits, - and _; not 'all'", name)
			}
			if noEdit && from == "" {
				return errors.New("--no-edit needs --from FILE")
			}
			if !noEdit && !ui.Interactive() {
				return errors.New("new opens an editor, which needs a terminal; for scripts use --from FILE --no-edit")
			}
			root := g.cfg.Root
			if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
				return fmt.Errorf("%s does not exist: create it, or set root in the config", root)
			}
			dir := filepath.Join(root, name)
			if _, err := os.Lstat(dir); err == nil {
				return fmt.Errorf("%s already exists in %s", name, root)
			}
			seed := []byte(pasteHint)
			if from != "" {
				b, err := os.ReadFile(from)
				if err != nil {
					return err
				}
				seed = b
			}
			work, err := os.MkdirTemp(root, ".new-"+name+"-")
			if err != nil {
				return err
			}
			defer os.RemoveAll(work)
			file := filepath.Join(work, "compose.yaml")
			if err := os.WriteFile(file, seed, 0o644); err != nil {
				return err
			}

			var fixed *fixed
			for {
				if !noEdit {
					if err := runEditor(cmd.Context(), file); err != nil {
						return errors.New("editor failed; nothing created")
					}
				}
				input, err := os.ReadFile(file)
				if err != nil {
					return err
				}
				if onlyComments(input) {
					fmt.Fprintln(stderr(cmd), "nothing pasted; nothing created")
					return exitError{1}
				}
				fixed, err = g.fixUp(cmd, name, input, map[string]string{}, !noEdit)
				if err == nil {
					showDiff(cmd.OutOrStdout(), "pasted", redacted(input, fixed.env), fixed.data)
					printNotes(cmd, fixed.notes)
					if noEdit || g.yes {
						break
					}
					choice, cerr := ui.Choose("Create "+name+"?", "write it", "edit the paste again", "discard")
					if cerr != nil {
						return cerr
					}
					if choice == "write it" {
						break
					}
					if choice == "discard" {
						fmt.Fprintln(stderr(cmd), "discarded; nothing created")
						return exitError{1}
					}
					continue
				}
				fmt.Fprintf(stderr(cmd), "%s: %v\n", name, err)
				if noEdit {
					return exitError{1}
				}
				choice, cerr := ui.Choose(name+": that doesn't read as a compose file", "edit again", "discard")
				if cerr != nil || choice == "discard" {
					fmt.Fprintln(stderr(cmd), "discarded; nothing created")
					return exitError{1}
				}
			}
			if err := os.WriteFile(file, fixed.data, 0o644); err != nil {
				return err
			}
			if err := appendEnv(filepath.Join(work, ".env"), fixed.env); err != nil {
				return err
			}
			if err := os.Mkdir(filepath.Join(work, "data"), 0o755); err != nil {
				return err
			}
			if err := os.Chmod(work, 0o755); err != nil {
				return err
			}
			if err := os.Rename(work, dir); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "created %s: compose.yaml, .env, data/\n", dir)
			// A first draft: lint findings are a to-do list for edit, not a failure.
			if err := g.apply(cmd, []string{name}, applyOptions{}); err != nil && !Quiet(err) {
				fmt.Fprintf(stderr(cmd), "%s: not brought up: %v\n", name, err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "next: stacks edit %s\n", name)
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&from, "from", "", "seed the editor with this compose file")
	f.BoolVar(&noEdit, "no-edit", false, "fix and write --from without an editor or a question (for scripts)")
	return cmd
}

func onlyComments(b []byte) bool {
	for _, l := range strings.Split(string(b), "\n") {
		if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "#") && !strings.HasPrefix(t, "```") {
			return false
		}
	}
	return true
}
