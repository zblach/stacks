package commands

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/compose-spec/compose-go/v2/dotenv"
	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/fix"
	"github.com/zblach/stacks/internal/fixstyle"
	"github.com/zblach/stacks/internal/monitor"
	"github.com/zblach/stacks/internal/ui"
	"github.com/zblach/stacks/internal/updates"
	"github.com/zblach/stacks/internal/workspace"
)

type fixed struct {
	data  []byte
	env   map[string]string
	notes []string
}

// fixUp runs the house-style fixers over one compose file, with the style learned
// from the rest of the workspace. ask allows the HTTP-port question.
func (g *globals) fixUp(cmd *cobra.Command, stack string, data []byte, env map[string]string, ask bool) (*fixed, error) {
	w, err := g.load(cmd.Context())
	if err != nil && !strings.HasPrefix(err.Error(), "no stacks found") {
		return nil, err
	}
	if w == nil {
		w = &workspace.Workspace{Root: g.cfg.Root}
	}
	// Learn from the other stacks, not from the one being fixed.
	others := *w
	others.Stacks = nil
	for _, s := range w.Stacks {
		if s.Name != stack {
			others.Stacks = append(others.Stacks, s)
		}
	}
	style := fixstyle.Learn(&others, facts.Derive(&others), g.cfg)
	metadata, err := updates.NewTrackingProvider(g.cfg.Updates.Source, g.cfg)
	if err != nil {
		return nil, err
	}
	o := fix.Options{Stack: stack, Style: style, Metadata: metadata, Env: env}
	if monitor.Build(w, facts.Derive(w), g.cfg).Dozzle {
		o.Labels = func(current map[string]string) map[string]string {
			if h := monitor.PublicHostOf(current); h != "" {
				return map[string]string{"dev.dozzle.url": "https://" + h}
			}
			return nil
		}
	}
	if ask && ui.Interactive() {
		o.AskPort = func(service string, options []string) (string, error) {
			c, err := ui.Choose(service+": which container port serves the web UI?", append(options, "none")...)
			if c == "none" {
				c = ""
			}
			return c, err
		}
	}
	r, err := fix.Apply(stripFences(data), o)
	if err != nil {
		return nil, err
	}
	if len(style.Learned) > 0 {
		r.Notes = append([]string{"house style from your stacks: " + strings.Join(style.Learned, ", ")}, r.Notes...)
	}
	return &fixed{r.Data, r.Env, r.Notes}, nil
}

// stripFences drops the ```yaml fence lines a README sample is copied with.
func stripFences(b []byte) []byte {
	var keep []string
	for _, l := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "```") {
			keep = append(keep, l)
		}
	}
	return []byte(strings.Join(keep, "\n"))
}

// redacted hides moved secret values in the "before" side of a diff: they're
// leaving the file and must not reach the terminal on the way out.
func redacted(data []byte, env map[string]string) []byte {
	s := string(data)
	for _, v := range env {
		if v != "" {
			s = strings.ReplaceAll(s, v, "<moved to .env>")
		}
	}
	return []byte(s)
}

func printNotes(cmd *cobra.Command, notes []string) {
	for _, n := range notes {
		fmt.Fprintln(stderr(cmd), "  "+n)
	}
}

// readEnv parses a stack's .env; a missing file is empty.
func readEnv(path string) (map[string]string, error) {
	m, err := dotenv.Read(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	return m, err
}

// appendEnv adds keys to .env (created 0600), never rewriting what's there. Values
// are single-quoted (literal in Compose's .env), or double-quoted with escapes when
// they hold a single quote.
func appendEnv(path string, add map[string]string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Mode().Perm()&0o077 != 0 {
		if err := f.Chmod(0o600); err != nil {
			return err
		}
	}
	keys := make([]string, 0, len(add))
	for k := range add {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := add[k]
		q := "'" + v + "'"
		if strings.Contains(v, "'") {
			q = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`).Replace(v) + `"`
		}
		if _, err := fmt.Fprintf(f, "%s=%s\n", k, q); err != nil {
			return err
		}
	}
	return nil
}

// fixStack applies the fixers to an existing stack: diff, notes, one question.
func (g *globals) fixStack(cmd *cobra.Command, st *workspace.Stack) error {
	data, err := os.ReadFile(st.File)
	if err != nil {
		return err
	}
	envPath := filepath.Join(st.Dir, ".env")
	env, err := readEnv(envPath)
	if err != nil {
		return fmt.Errorf(".env: %w", err)
	}
	r, err := g.fixUp(cmd, st.Name, data, env, true)
	if err != nil {
		return err
	}
	if string(r.data) == string(data) && len(r.env) == 0 {
		fmt.Fprintf(cmd.OutOrStdout(), "%s: already in house style\n", st.Name)
		return nil
	}
	showDiff(cmd.OutOrStdout(), st.File, redacted(data, r.env), r.data)
	printNotes(cmd, r.notes)
	if !g.yes {
		ok, err := ui.Confirm("Write " + st.File + "?")
		if errors.Is(err, ui.ErrNoTTY) {
			fmt.Fprintf(stderr(cmd), "%s: not fixed (no terminal to ask; stacks --yes settle --fix %s)\n", st.Name, st.Name)
			return nil
		}
		if err != nil || !ok {
			return err
		}
	}
	if err := appendEnv(envPath, r.env); err != nil {
		return err
	}
	return writeKeepMode(st.File, r.data)
}
