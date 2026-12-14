package commands

import (
	"fmt"

	"github.com/spf13/cobra"
)

func newList(g *globals) *cobra.Command {
	var long bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "Print the stacks under the root, one per line",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			w, err := g.load(cmd.Context())
			if err != nil {
				return err
			}
			for _, s := range w.Stacks {
				if !long {
					fmt.Fprintln(cmd.OutOrStdout(), s.Name)
					continue
				}
				state := "enabled"
				if !s.Enabled() {
					state = "disabled"
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%d service(s)\n", s.Name, state, len(s.ServiceOrder))
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&long, "long", "l", false, "also print enabled/disabled and the service count")
	return cmd
}
