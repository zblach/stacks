package commands

import (
	"encoding/json"

	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/workspace"
)

// newDebug is a hidden command group for inspecting the model while the rewrite
// lands. It prints facts and settings, with label values that may carry credentials
// removed from the JSON output.
func newDebug(g *globals) *cobra.Command {
	debug := &cobra.Command{Use: "debug", Hidden: true, Short: "Inspect the loaded workspace"}
	debug.AddCommand(&cobra.Command{
		Use:   "facts",
		Short: "Print stacks, diagnostics and derived facts as JSON",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			w, err := workspace.Load(cmd.Context(), g.cfg.Root, workspace.Options{Env: g.env})
			if err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(Dump(w, facts.Derive(w)))
		},
	})
	debug.AddCommand(newDebugMonitor(g))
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
	stacks := make([]*workspace.Stack, 0, len(w.Stacks))
	for _, stack := range w.Stacks {
		if stack == nil {
			stacks = append(stacks, nil)
			continue
		}
		copy := *stack
		copy.Diagnostics = append([]workspace.Diagnostic(nil), stack.Diagnostics...)
		for i := range copy.Diagnostics {
			copy.Diagnostics[i].Message = "redacted in debug output"
		}
		stacks = append(stacks, &copy)
	}
	return DumpOut{Root: w.Root, Stacks: stacks, Facts: redactFacts(f)}
}

// redactFacts copies the derived facts before removing fields sourced directly from
// labels that commonly contain credentials or bearer tokens. The live facts remain
// intact for lint and update logic.
func redactFacts(f *facts.Facts) *facts.Facts {
	if f == nil {
		return nil
	}
	out := *f
	out.Services = make([]*facts.Service, 0, len(f.Services))
	for _, s := range f.Services {
		if s == nil {
			out.Services = append(out.Services, nil)
			continue
		}
		c := *s
		if s.Ports != nil {
			c.Ports = append([]facts.PublishedPort(nil), s.Ports...)
		}
		if s.Traefik != nil {
			t := *s.Traefik
			t.Routers = make([]*facts.Router, 0, len(s.Traefik.Routers))
			for _, router := range s.Traefik.Routers {
				if router == nil {
					t.Routers = append(t.Routers, nil)
					continue
				}
				r := *router
				r.Rule, r.Hosts = "", nil
				t.Routers = append(t.Routers, &r)
			}
			t.Services = append([]*facts.LoadBalance(nil), s.Traefik.Services...)
			t.Middlewares = make([]*facts.Middleware, 0, len(s.Traefik.Middlewares))
			for _, mw := range s.Traefik.Middlewares {
				t.Middlewares = append(t.Middlewares, redactMiddleware(mw))
			}
			c.Traefik = &t
		}
		if s.Watch != nil {
			watch := *s.Watch
			watch.TagInclude, watch.TagExclude = "", ""
			watch.DisplayName, watch.DisplayIcon = "", ""
			c.Watch = &watch
		}
		if s.Tile != nil {
			tile := *s.Tile
			tile.Href, tile.SiteMonitor, tile.Description, tile.Server = "", "", "", ""
			tile.Widget = nil
			c.Tile = &tile
		}
		out.Services = append(out.Services, &c)
	}
	if f.Middlewares != nil {
		out.Middlewares = make(map[string]*facts.Middleware, len(f.Middlewares))
		for name, mw := range f.Middlewares {
			out.Middlewares[name] = redactMiddleware(mw)
		}
	}
	return &out
}

func redactMiddleware(mw *facts.Middleware) *facts.Middleware {
	if mw == nil {
		return nil
	}
	c := *mw
	c.Options, c.Address = nil, ""
	if mw.Chain != nil {
		c.Chain = append([]facts.Ref(nil), mw.Chain...)
	}
	if mw.ResponseHeaders != nil {
		c.ResponseHeaders = append([]string(nil), mw.ResponseHeaders...)
	}
	return &c
}
