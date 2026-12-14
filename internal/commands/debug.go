package commands

import (
	"encoding/json"

	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/workspace"
)

// newDebug is a hidden command group for inspecting the model while the rewrite
// lands. It prints facts and settings, never the resolved config (which holds secrets).
func newDebug(g *globals) *cobra.Command {
	debug := &cobra.Command{Use: "debug", Hidden: true, Short: "Inspect the loaded workspace"}
	debug.AddCommand(&cobra.Command{
		Use:   "facts",
		Short: "Print stacks, diagnostics and derived facts as JSON",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			w, err := workspace.Load(cmd.Context(), g.root, workspace.Options{})
			if err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(Dump(w, facts.Derive(w)))
		},
	})
	return debug
}

// DumpOut is the JSON shape of `stacks debug facts`.
type DumpOut struct {
	Root   string             `json:"root"`
	Stacks []*workspace.Stack `json:"stacks"`
	Facts  *facts.Facts       `json:"facts"`
}

// Dump pairs the workspace with its facts for printing.
func Dump(w *workspace.Workspace, f *facts.Facts) DumpOut {
	return DumpOut{Root: w.Root, Stacks: w.Stacks, Facts: f}
}
