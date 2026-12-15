package commands

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/pmezard/go-difflib/difflib"
	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/ui"
	"github.com/zblach/stacks/internal/workspace"
	"github.com/zblach/stacks/internal/yamledit"
)

// fmtStack formats one stack's file; the result is ok, unchanged, skipped, or (with
// check) would change.
func (g *globals) fmtStack(cmd *cobra.Command, st *workspace.Stack, check bool) (string, error) {
	out := cmd.OutOrStdout()
	if st.File == "" {
		return "failed", errors.New("no compose file")
	}
	data, err := os.ReadFile(st.File)
	if err != nil {
		return "failed", err
	}
	formatted, err := yamledit.Fmt(data)
	if errors.Is(err, yamledit.ErrComments) {
		fmt.Fprintf(out, "%s: skipping, formatting would drop comments in %s\n", st.Name, filepath.Base(st.File))
		return "skipped", nil
	}
	if err != nil {
		return "failed", err
	}
	if string(formatted) == string(data) {
		if !g.quietFmt {
			fmt.Fprintf(out, "%s: already canonical\n", st.Name)
		}
		return "unchanged", nil
	}
	showDiff(out, st.File, data, formatted)
	if check {
		return "would change", nil
	}
	if !g.yes {
		ok, err := ui.Confirm("Write " + st.File + "?")
		if err != nil {
			return "failed", err
		}
		if !ok {
			return "skipped", nil
		}
	}
	if err := writeKeepMode(st.File, formatted); err != nil {
		return "failed", err
	}
	return "ok", nil
}

func showDiff(w io.Writer, path string, a, b []byte) {
	d, _ := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{
		A: difflib.SplitLines(string(a)), B: difflib.SplitLines(string(b)),
		FromFile: path, ToFile: path + " (new)", Context: 3,
	})
	for _, line := range difflib.SplitLines(d) {
		lvl := ui.LevelUnset
		switch {
		case len(line) > 0 && line[0] == '-' && !isHeader(line):
			lvl = ui.LevelError
		case len(line) > 0 && line[0] == '+' && !isHeader(line):
			lvl = ui.LevelOK
		}
		if lvl == ui.LevelUnset {
			fmt.Fprint(w, line)
			continue
		}
		ui.PrintLevel(w, lvl, trimNL(line))
	}
}

func isHeader(l string) bool { return len(l) >= 3 && (l[:3] == "---" || l[:3] == "+++") }

func trimNL(s string) string {
	if n := len(s); n > 0 && s[n-1] == '\n' {
		return s[:n-1]
	}
	return s
}

func dirOf(p string) string { return filepath.Dir(p) }
