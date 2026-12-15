package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/lint"
	"github.com/zblach/stacks/internal/ui"
	"github.com/zblach/stacks/internal/workspace"
)

// maxFixPasses bounds the fix loop: a fix that still fires after this many passes
// is a rule bug (its fix doesn't resolve its own finding), not progress.
const maxFixPasses = 3

type fixOptions struct {
	stacks []string // limit edits to these stacks; empty: every stack
	rules  []string // limit to these rule IDs; empty: every rule with a fix
	dirty  bool     // allow files with uncommitted changes
	lint   *lint.Options
}

// ruleFixes applies lint rule fixes across the workspace in memory, re-linting
// between passes, then gates on the result (no new ERROR anywhere), shows one diff
// and writes every file or none. It reports whether anything was written.
func (g *globals) ruleFixes(cmd *cobra.Command, o fixOptions) (bool, error) {
	ctx := cmd.Context()
	w, err := g.load(ctx)
	if err != nil {
		return false, err
	}
	in := map[string]bool{}
	for _, s := range o.stacks {
		in[s] = true
	}
	opt := g.lintOptions(cmd)
	if o.lint != nil {
		opt = *o.lint
	}
	before, err := lint.Check(w, g.cfg, opt)
	if err != nil {
		return false, err
	}

	orig := map[string][]byte{} // stack -> file on disk
	cur := map[string][]byte{}  // stack -> file with fixes so far
	files := map[string][]byte{}
	for _, st := range w.Stacks {
		if st.File == "" || st.Source == nil || (len(in) > 0 && !in[st.Name]) {
			continue
		}
		data, err := os.ReadFile(st.File)
		if err != nil {
			return false, err
		}
		orig[st.Name] = data
		files[st.Name] = data
	}
	notes := map[string][]string{}
	res := before
	var staged *stagedWorkspace
	defer func() { staged.cleanup() }()
	for pass := 1; ; pass++ {
		fs := lint.Fixables(res.Findings, o.rules)
		changed, ns, errs := lint.ApplyFixes(files, fs)
		for _, e := range errs {
			fmt.Fprintf(stderr(cmd), "fix: %v\n", e)
		}
		if len(changed) == 0 {
			break
		}
		if pass > maxFixPasses {
			var names []string
			for n := range changed {
				names = append(names, n)
			}
			sort.Strings(names)
			return false, fmt.Errorf("fixes still change %s after %d passes; a rule's fix doesn't resolve its own finding", strings.Join(names, ", "), maxFixPasses)
		}
		for n, data := range changed {
			cur[n], files[n] = data, data
			notes[n] = append(notes[n], ns[n]...)
		}
		staged.cleanup()
		if staged, err = stage(ctx, w, cur); err != nil {
			return false, err
		}
		if res, err = lint.Check(staged.w, g.cfg, opt); err != nil {
			return false, err
		}
	}
	var names []string
	for n, data := range cur {
		if string(data) != string(orig[n]) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	out := cmd.OutOrStdout()
	if len(names) == 0 {
		fmt.Fprintln(out, "nothing to fix")
		return false, nil
	}

	// Gate: the fixed workspace may not add an ERROR the current one doesn't have.
	had := map[string]bool{}
	for _, f := range before.Findings {
		if f.Level == workspace.Error {
			had[findingKey(f)] = true
		}
	}
	var introduced []string
	for _, f := range res.Findings {
		if f.Level == workspace.Error && !had[findingKey(f)] {
			introduced = append(introduced, f.String())
		}
	}

	if !o.dirty {
		if dirty := dirtyFiles(ctx, w, names); len(dirty) > 0 {
			return false, fmt.Errorf("uncommitted changes in %s; commit first so the fix is one commit to undo, or pass --dirty", strings.Join(dirty, ", "))
		}
	}
	for _, n := range names {
		st := w.Get(n)
		showDiff(out, st.File, orig[n], cur[n])
		printNotes(cmd, notes[n])
	}
	if len(introduced) > 0 {
		fmt.Fprintln(stderr(cmd), "the fixes would add errors; nothing written:")
		for _, l := range introduced {
			fmt.Fprintln(stderr(cmd), "  "+l)
		}
		return false, exitError{1}
	}
	if !g.yes {
		ok, err := ui.Confirm(fmt.Sprintf("Write %d file(s)?", len(names)))
		if errors.Is(err, ui.ErrNoTTY) {
			fmt.Fprintln(stderr(cmd), "not fixed (no terminal to ask; add --yes)")
			return false, nil
		}
		if err != nil || !ok {
			return false, err
		}
	}
	var written []string
	for _, n := range names {
		if err := writeKeepMode(w.Get(n).File, cur[n]); err != nil {
			for _, m := range written { // all or nothing
				_ = writeKeepMode(w.Get(m).File, orig[m])
			}
			return false, fmt.Errorf("%s: %w (restored the files already written)", n, err)
		}
		written = append(written, n)
	}
	fmt.Fprintf(out, "fixed %s\n", strings.Join(names, ", "))
	return true, nil
}

func findingKey(f lint.Finding) string {
	return f.Rule + "\x00" + f.Stack + "\x00" + f.Service + "\x00" + f.Message
}

// stagedWorkspace is the workspace with some compose files replaced by candidates,
// written beside the originals (so relative paths and .env resolve the same) and
// removed afterwards.
type stagedWorkspace struct {
	w     *workspace.Workspace
	paths []string
}

func (s *stagedWorkspace) cleanup() {
	if s == nil {
		return
	}
	for _, p := range s.paths {
		_ = os.Remove(p)
	}
	s.paths = nil
}

func stage(ctx context.Context, w *workspace.Workspace, files map[string][]byte) (*stagedWorkspace, error) {
	s := &stagedWorkspace{w: &workspace.Workspace{Root: w.Root}}
	for _, st := range w.Stacks {
		data, ok := files[st.Name]
		if !ok {
			s.w.Stacks = append(s.w.Stacks, st)
			continue
		}
		f, err := os.CreateTemp(st.Dir, ".stacks-fix-*.yaml")
		if err != nil {
			s.cleanup()
			return nil, err
		}
		s.paths = append(s.paths, f.Name())
		_, err = f.Write(data)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			s.cleanup()
			return nil, err
		}
		list := append([]string{f.Name()}, st.Files[1:]...)
		loaded := workspace.LoadStackFiles(ctx, st.Name, st.Dir, list, workspace.Options{})
		loaded.File = st.File // findings name the real file
		s.w.Stacks = append(s.w.Stacks, loaded)
	}
	return s, nil
}

// dirtyFiles lists the stacks whose compose file differs from git HEAD. Outside a
// repository nothing counts as dirty: there's no commit to undo to anyway.
func dirtyFiles(ctx context.Context, w *workspace.Workspace, names []string) []string {
	if exec.CommandContext(ctx, "git", "-C", w.Root, "rev-parse", "--verify", "-q", "HEAD").Run() != nil {
		return nil
	}
	var out []string
	for _, n := range names {
		st := w.Get(n)
		rel := filepath.Base(st.File)
		if exec.CommandContext(ctx, "git", "-C", st.Dir, "diff", "--quiet", "HEAD", "--", rel).Run() != nil {
			out = append(out, n)
		}
	}
	return out
}
