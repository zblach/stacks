package commands

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/config"
	"github.com/zblach/stacks/internal/lint"
)

func newConfig(g *globals) *cobra.Command {
	cmd := &cobra.Command{Use: "config", Short: "Inspect, validate and migrate stacks configuration; show the house style"}
	prompt := &cobra.Command{
		Use:   "prompt",
		Short: "Print a copyable prompt for an agent to propose config.yaml",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			set, err := lint.LoadSet(nil)
			if err != nil {
				return err
			}
			text, err := config.AgentPrompt(set.Rulesets(), set.Integrations)
			if err != nil {
				return err
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), text)
			return err
		},
	}
	prompt.Annotations = map[string]string{"stacks.config-free": "true"}

	schema := &cobra.Command{
		Use:   "schema",
		Short: "Print the JSON Schema for config.yaml",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			text, err := config.Schema()
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), text)
			return err
		},
	}
	schema.Annotations = map[string]string{"stacks.config-free": "true"}

	validate := &cobra.Command{
		Use:   "validate <file>",
		Short: "Validate a config file against the supported schema and settings",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := os.Stat(args[0]); err != nil {
				return err
			}
			if _, err := config.Load(args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s: valid\n", args[0])
			return nil
		},
	}
	validate.Annotations = map[string]string{"stacks.config-free": "true"}
	cmd.AddCommand(prompt, schema, validate, newMigrateConfig(g), newStyle(g))
	return cmd
}
