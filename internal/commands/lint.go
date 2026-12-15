package commands

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/lint"
	"github.com/zblach/stacks/internal/ui"
	"github.com/zblach/stacks/internal/workspace"
)

func newLint(g *globals) *cobra.Command {
	var (
		verbose bool
		only    []string
		disable []string
		format  string
		fix     string
		dirty   bool
	)
	cmd := &cobra.Command{
		Use:   "lint [stack[/service]...|all]",
		Short: "Check stacks against the rules (default: every enabled stack)",
		Long: `Lint the whole workspace and report every finding, not just the first:
load errors (YAML, schema, unset variables), then rule findings, per stack, ERROR
first. Exits 1 when any shown target has an error.

Rules see the whole workspace (a middleware defined in one stack, used in another),
so naming a stack filters the report; it doesn't lint that stack alone.

--fix applies the fixes rules carry (all of them, or --fix=rule/id,...) to the
named stacks, re-linting between passes. Bare --fix also formats the files (labels
as a sorted map, re-indented, comments kept; shows a diff, asks) and regenerates
the monitor file. It shows one diff, asks once, and writes
every file or none; a fix that would add an ERROR anywhere writes nothing. Files
with uncommitted changes are refused (--dirty to allow), so a fix pass is one commit
to undo. The report afterwards is of the fixed files.`,
		ValidArgsFunction: g.completeStacks(nil, true, true),
		RunE: func(cmd *cobra.Command, args []string) error {
			w, err := g.load(cmd.Context())
			if err != nil {
				return err
			}
			ts, err := g.targets(cmd, w, args, pickMode{defaultAll: true, services: true})
			if err != nil {
				return err
			}
			opt := g.lintOptions(cmd)
			opt.Only = splitCSV(only)
			opt.Disable = append(opt.Disable, splitCSV(disable)...)
			if fix != "" {
				fo := fixOptions{dirty: dirty, lint: &opt}
				if fix != "all" {
					fo.rules = splitCSV([]string{fix})
				}
				fmted := map[string]bool{}
				if !(len(args) == 0 || (len(args) == 1 && args[0] == "all")) {
					for _, t := range ts {
						fo.stacks = append(fo.stacks, t.Stack.Name)
					}
				}
				wrote, err := g.ruleFixes(cmd, fo)
				if err != nil {
					return err
				}
				if fix == "all" {
					if w, err = g.load(cmd.Context()); err != nil {
						return err
					}
					for _, t := range ts {
						if st := w.Get(t.Stack.Name); st != nil && st.Source != nil && !fmted[st.Name] {
							fmted[st.Name] = true
							state, err := g.fmtStack(cmd, st, false)
							if err != nil {
								return fmt.Errorf("%s: %w", st.Name, err)
							}
							wrote = wrote || state == "ok"
						}
					}
					if w, err = g.load(cmd.Context()); err != nil {
						return err
					}
					if err := g.regenMonitor(cmd, w); err != nil {
						return fmt.Errorf("monitor: %w", err)
					}
				}
				if wrote {
					if w, err = g.load(cmd.Context()); err != nil {
						return err
					}
					if ts, err = g.targets(cmd, w, args, pickMode{defaultAll: true, services: true}); err != nil {
						return err
					}
				}
			}
			if verbose {
				fmt.Fprintln(stderr(cmd), g.composeLine(cmd))
			}
			res, err := lint.Check(w, g.cfg, opt)
			if err != nil {
				return err
			}
			groups := groupFindings(res.Findings, stackNames(w.Stacks), ts, len(args) == 0 || (len(args) == 1 && args[0] == "all"))
			out := cmd.OutOrStdout()
			errs := 0
			switch format {
			case "json":
				var all []lint.Finding
				for _, gr := range groups {
					all = append(all, gr.findings...)
					e, _ := lint.Counts(gr.findings)
					errs += e
				}
				if all == nil {
					all = []lint.Finding{}
				}
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				if err := enc.Encode(all); err != nil {
					return err
				}
			case "text":
				for _, gr := range groups {
					errs += printReport(out, gr.label, gr.findings, verbose)
				}
			default:
				return fmt.Errorf("--format: want text or json, got %q", format)
			}
			if errs > 0 {
				return exitError{1}
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.BoolVarP(&verbose, "verbose", "v", false, "also show INFO findings")
	f.StringSliceVar(&only, "only", nil, "run only these rulesets (comma separated)")
	f.StringSliceVar(&disable, "disable", nil, "skip these rulesets or rule IDs, on top of the config's lint.disable")
	f.StringVar(&format, "format", "text", "text or json")
	f.StringVar(&fix, "fix", "", "apply rule fixes first: all, or rule IDs (comma separated)")
	f.Lookup("fix").NoOptDefVal = "all"
	f.BoolVar(&dirty, "dirty", false, "with --fix, allow files with uncommitted changes")
	_ = cmd.RegisterFlagCompletionFunc("only", g.completeRulesets)
	_ = cmd.RegisterFlagCompletionFunc("format", cobra.FixedCompletions([]string{"text", "json"}, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

type findingGroup struct {
	label    string
	findings []lint.Finding
}

// groupFindings splits findings per target. Workspace-level findings (stack "*")
// show on a full run; on a targeted one, those that name a target stack, and those
// that name no stack at all (they concern every stack, like compose/host-version).
func groupFindings(fs []lint.Finding, all []string, ts []target, full bool) []findingGroup {
	names := func(msg string, stacks []string) bool {
		for _, s := range stacks {
			if strings.Contains(msg, s+"/") {
				return true
			}
		}
		return false
	}
	var want []string
	for _, t := range ts {
		want = append(want, t.Stack.Name)
	}
	var ws []lint.Finding
	for _, f := range fs {
		if f.Stack != "*" {
			continue
		}
		if full || names(f.Message, want) || !names(f.Message, all) {
			ws = append(ws, f)
		}
	}
	var out []findingGroup
	if len(ws) > 0 {
		out = append(out, findingGroup{"workspace", ws})
	}
	for _, t := range ts {
		out = append(out, findingGroup{t.String(), lint.For(fs, t.Stack.Name, t.Service)})
	}
	return out
}

// printReport prints one group, ERROR then WARN then INFO (INFO only when verbose),
// and the count line. It returns the number of errors.
func printReport(w io.Writer, label string, fs []lint.Finding, verbose bool) int {
	for _, f := range fs {
		if f.Level == workspace.Info && !verbose {
			continue
		}
		ui.PrintLevel(w, uiFindingLevel(f.Level), f.String())
	}
	e, wn := lint.Counts(fs)
	fmt.Fprintf(w, "%s: %d error(s), %d warning(s)\n", label, e, wn)
	return e
}

// gate prints a stack's lint errors and reports whether it may go up.
func gate(w io.Writer, res *lint.Result, st *workspace.Stack) bool {
	var errs []lint.Finding
	for _, f := range forStackAndWorkspace(res.Findings, st.Name) {
		if f.Level == workspace.Error {
			errs = append(errs, f)
		}
	}
	if len(errs) == 0 {
		return true
	}
	for _, f := range errs {
		ui.PrintLevel(w, ui.LevelError, f.String())
	}
	fmt.Fprintf(w, "%s: %d lint error(s); fix them or pass --no-lint\n", st.Name, len(errs))
	return false
}

func uiFindingLevel(level workspace.Level) ui.Level {
	switch level {
	case workspace.Error:
		return ui.LevelError
	case workspace.Warn:
		return ui.LevelWarn
	default:
		return ui.LevelInfo
	}
}

// forStackAndWorkspace includes cross-stack findings in every stack's gate. A
// workspace rule has no single owner, so allowing any stack to proceed would
// bypass the lint gate for that finding.
func forStackAndWorkspace(fs []lint.Finding, stack string) []lint.Finding {
	var out []lint.Finding
	for _, f := range fs {
		if f.Stack == "*" || f.Stack == stack {
			out = append(out, f)
		}
	}
	return out
}

func splitCSV(in []string) []string {
	var out []string
	for _, s := range in {
		for _, p := range strings.Split(s, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

func (g *globals) completeRulesets(cmd *cobra.Command, _ []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
	if err := g.init(cmd); err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	set, err := lint.LoadSet(g.cfg.Lint.RulesDirs)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return set.Rulesets(), cobra.ShellCompDirectiveNoFileComp
}

// lintOptions is the config's lint settings plus the compose version, asked once
// per run (it execs compose).
func (g *globals) lintOptions(cmd *cobra.Command) lint.Options {
	opt := lint.FromConfig(g.cfg)
	if g.composeVersion == nil {
		v := g.compose(cmd).Version(cmd.Context())
		g.composeVersion = &v
	}
	opt.ComposeVersion = *g.composeVersion
	return opt
}
