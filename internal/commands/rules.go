package commands

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/lint"
	"github.com/zblach/stacks/internal/ui"
)

func newRules(g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "rules",
		Short: "List, explain and test lint rules (built-in and from lint.rules_dirs)",
	}
	list := &cobra.Command{
		Use:   "list [ruleset...]",
		Short: "One row per rule: ID, level, scope, ruleset and what it's for",
		RunE: func(cmd *cobra.Command, args []string) error {
			set, err := lint.LoadSet(g.cfg.Lint.RulesDirs)
			if err != nil {
				return err
			}
			off := map[string]bool{}
			for _, d := range g.cfg.Lint.Disable {
				off[d] = true
			}
			var rows [][]string
			seen := map[string]bool{}
			for _, r := range set.Rules {
				if len(args) > 0 && !contains(args, r.Ruleset) || seen[r.ID] {
					continue
				}
				seen[r.ID] = true
				lvl := strings.ToUpper(r.Level)
				if l, ok := g.cfg.Lint.Levels[r.ID]; ok {
					lvl = strings.ToUpper(l) + "*"
				}
				if off[r.ID] || off[r.Ruleset] {
					lvl = "off"
				}
				rows = append(rows, []string{r.ID, lvl, string(r.Scope), r.Ruleset, firstSentence(r.Doc)})
			}
			ui.Table(cmd.OutOrStdout(), []string{"ID", "LEVEL", "SCOPE", "RULESET", "DOC"}, rows)
			return nil
		},
	}
	show := &cobra.Command{
		Use:   "show <rule-id>",
		Short: "Print a rule: doc, check, message and examples",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			set, err := lint.LoadSet(g.cfg.Lint.RulesDirs)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			found := false
			for _, r := range set.Rules {
				if r.ID != args[0] {
					continue
				}
				found = true
				ui.Heading(out, r.ID)
				fmt.Fprintf(out, "level: %s  scope: %s  ruleset: %s  file: %s\n", r.Level, r.Scope, r.Ruleset, r.File)
				if !r.CanIgnore() {
					fmt.Fprintln(out, "not ignorable")
				}
				if len(r.Needs) > 0 {
					fmt.Fprintf(out, "needs: %s\n", strings.Join(r.Needs, ", "))
				}
				fmt.Fprintf(out, "\n%s\n\ncheck:   %s\nmessage: %s\n", strings.TrimSpace(r.Doc), strings.TrimSpace(r.Check), strings.TrimSpace(r.Message))
				if r.Examples.Fires != "" {
					fmt.Fprintf(out, "\nfires on:\n%s", indent(r.Examples.Fires))
				}
				if r.Examples.Passes != "" {
					fmt.Fprintf(out, "\npasses:\n%s", indent(r.Examples.Passes))
				}
			}
			if !found {
				return fmt.Errorf("no rule %s (stacks rules list)", args[0])
			}
			return nil
		},
	}
	test := &cobra.Command{
		Use:   "test",
		Short: "Run every rule's examples: fires must fire, passes must not",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			set, err := lint.LoadSet(g.cfg.Lint.RulesDirs)
			if err != nil {
				return err
			}
			rs, err := lint.RunExamples(cmd.Context(), set, g.cfg)
			if err != nil {
				return err
			}
			bad := 0
			for _, r := range rs {
				if r.OK {
					ui.PrintLevel(cmd.OutOrStdout(), ui.LevelOK, fmt.Sprintf("ok    %s (%s)", r.Rule, r.Kind))
					continue
				}
				bad++
				ui.PrintLevel(cmd.OutOrStdout(), ui.LevelError, fmt.Sprintf("FAIL  %s (%s)\n%s", r.Rule, r.Kind, r.Detail))
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%d example(s), %d failed\n", len(rs), bad)
			if bad > 0 {
				return exitError{1}
			}
			return nil
		},
	}
	cmd.AddCommand(list, show, test)
	return cmd
}

func firstSentence(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if i := strings.Index(s, ". "); i >= 0 {
		return s[:i+1]
	}
	return s
}

func indent(s string) string {
	var b strings.Builder
	for _, l := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		b.WriteString("  " + l + "\n")
	}
	return b.String()
}
