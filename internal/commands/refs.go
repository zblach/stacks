package commands

import (
	"strings"

	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/ui"
)

func newRefs(g *globals) *cobra.Command {
	var dangling bool
	cmd := &cobra.Command{
		Use:   "refs [name]",
		Short: "Show cross-stack references: who points at a name, and what it points at",
		Long: `refs lists every reference the workspace makes: router middlewares, traefik
networks, homepage.container, and URLs whose host is a bare container or service
name (in labels and env; values are never printed).

With a name (a stack, stack/service, container, middleware or network), it shows
the edges into and out of it: run it before a rename, rename by hand, then
'stacks settle' and 'stacks refs --dangling' to catch what you missed.
EXACT is "yes" when a label's grammar says it's a reference, "guess" for URL hosts.`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: g.completeStacks(nil, false, true),
		RunE: func(cmd *cobra.Command, args []string) error {
			w, err := g.load(cmd.Context())
			if err != nil {
				return err
			}
			f := facts.Derive(w)
			edges := facts.Edges(w, f)
			names := facts.Names(w, f)
			for k := range f.Middlewares {
				names[k] = true
			}
			want := ""
			if len(args) == 1 {
				want = strings.ToLower(args[0])
			}
			var rows [][]string
			for _, e := range edges {
				missing := !resolves(e, names)
				if dangling && !missing {
					continue
				}
				if want != "" && !touches(e, want) {
					continue
				}
				exact, state := "guess", "ok"
				if e.Exact {
					exact = "yes"
				}
				if missing {
					state = "dangling"
				}
				rows = append(rows, []string{e.From, e.Kind, e.To, e.Via, exact, state})
			}
			if len(rows) == 0 {
				return nil
			}
			ui.Table(cmd.OutOrStdout(), []string{"FROM", "KIND", "TO", "VIA", "EXACT", "TARGET"}, rows)
			if dangling {
				return exitError{1}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&dangling, "dangling", false, "only references whose target doesn't exist; exit 1 if any")
	return cmd
}

// resolves reports whether an edge's target exists in the workspace. External
// networks and providers other than docker live outside it, so they always resolve.
func resolves(e facts.Edge, names map[string]bool) bool {
	switch e.Kind {
	case "network":
		return true
	case "middleware":
		if !strings.HasSuffix(e.To, "@docker") {
			return true
		}
		return names[e.To]
	}
	return names[strings.ToLower(e.To)]
}

func touches(e facts.Edge, want string) bool {
	from := strings.ToLower(e.From)
	stack, _, _ := strings.Cut(from, "/")
	to := strings.ToLower(e.To)
	toName, _, _ := strings.Cut(to, "@")
	return from == want || stack == want || to == want || toName == want
}
