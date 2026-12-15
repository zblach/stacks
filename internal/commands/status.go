package commands

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/compose"
	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/ui"
	"github.com/zblach/stacks/internal/workspace"
)

func newStatus(g *globals) *cobra.Command {
	var names bool
	cmd := &cobra.Command{
		Use:   "status [stack...|all]",
		Short: "One table of every container, with drift from compose.yaml",
		Long: `One row per container: stack, service, image, status, ports, host and drift.

DRIFT compares the container with the file, using compose's own config hash:
  changed        compose.yaml (or .env) changed since the container was created
  not created    a service with no container
  orphan         a container for a service the file no longer has
  disabled       the stack is disabled but this container is running
Several stacks end with each one's state (running, stopped, partial, ...).
--names only prints the stack names, one per line, without asking compose.`,
		ValidArgsFunction: g.completeStacks(nil, true, false),
		RunE: func(cmd *cobra.Command, args []string) error {
			w, err := g.load(cmd.Context())
			if err != nil {
				return err
			}
			ts, err := g.targets(cmd, w, args, pickMode{defaultAll: true, disabled: true})
			if err != nil {
				return err
			}
			if names {
				for _, t := range ts {
					fmt.Fprintln(cmd.OutOrStdout(), t.Stack.Name)
				}
				return nil
			}
			f := facts.Derive(w)
			r := g.compose(cmd)
			var rows [][]string
			var res results
			for _, t := range ts {
				st, err := stackStatus(cmd.Context(), r, t.Stack, f)
				if err != nil {
					fmt.Fprintf(stderr(cmd), "%s: %v\n", t.Stack.Name, err)
					res.add(t.Stack.Name, "failed")
					continue
				}
				rows = append(rows, st.rows...)
				res.add(t.Stack.Name, st.state)
			}
			if len(rows) > 0 {
				ui.Table(cmd.OutOrStdout(), []string{"STACK", "SERVICE", "IMAGE", "STATUS", "PORTS", "HOST", "DRIFT"}, rows)
			}
			res.print(stderr(cmd))
			return res.err()
		},
	}
	cmd.Flags().BoolVar(&names, "names", false, "only print stack names, one per line")
	return cmd
}

type statusOut struct {
	rows  [][]string
	state string
}

var shaID = regexp.MustCompile(`^(sha256:[0-9a-f]{12})[0-9a-f]+$`)

func stackStatus(ctx context.Context, r *compose.Runner, st *workspace.Stack, f *facts.Facts) (statusOut, error) {
	var out statusOut
	if st.File == "" {
		return out, fmt.Errorf("no compose file")
	}
	cs, err := r.PS(ctx, st.Dir)
	if err != nil {
		return out, err
	}
	var hashes map[string]string
	if len(cs) > 0 && st.Resolved != nil && !st.Partial {
		hashes, _ = r.ConfigHashes(ctx, st.Dir) // best effort: DRIFT shows ? without it
	}
	have := map[string]bool{}
	var states []string
	for _, c := range cs {
		have[c.Service] = true
		drift := ""
		switch {
		case !st.Enabled() && c.State == "running":
			drift = "disabled"
		case !contains(st.ServiceOrder, c.Service):
			drift = "orphan"
		case hashes == nil:
			drift = "?"
		case hashes[c.Service] != "" && c.Label("com.docker.compose.config-hash") != hashes[c.Service]:
			drift = "changed"
		}
		out.rows = append(out.rows, []string{st.Name, c.Service, shaID.ReplaceAllString(c.Image, "$1"), c.Status,
			ports(c.Publishers), host(f.Service(st.Name, c.Service)), dash(drift)})
		states = append(states, c.Status)
	}
	if len(cs) == 0 {
		out.rows = append(out.rows, []string{st.Name, "-", "-", "no containers", "-", "-", "-"})
		out.state = "no containers"
		return out, nil
	}
	for _, svc := range st.ServiceOrder {
		if !have[svc] && st.Enabled() {
			out.rows = append(out.rows, []string{st.Name, svc, "-", "-", "-", host(f.Service(st.Name, svc)), "not created"})
		}
	}
	out.state = stackState(states)
	return out, nil
}

// stackState sums container statuses into one word for the summary.
func stackState(statuses []string) string {
	var down, bad, starting, paused, restarting int
	for _, s := range statuses {
		switch {
		case strings.HasPrefix(s, "Up"):
			switch {
			case strings.Contains(s, "unhealthy"):
				bad++
			case strings.Contains(s, "health: starting"):
				starting++
			case strings.Contains(s, "Paused"):
				paused++
			}
		case strings.HasPrefix(s, "Restarting"):
			restarting++
		default:
			down++
		}
	}
	n := len(statuses)
	switch {
	case bad > 0:
		return "unhealthy"
	case restarting > 0:
		return "restarting"
	case down == n:
		return "stopped"
	case down > 0:
		return fmt.Sprintf("partial (%d/%d up)", n-down, n)
	case starting > 0:
		return "starting"
	case paused > 0:
		return "paused"
	}
	return "running"
}

// ports collapses the IPv4 and IPv6 bindings of one port into one entry.
func ports(ps []compose.Publisher) string {
	seen := map[string]bool{}
	var out []string
	for _, p := range ps {
		s := fmt.Sprintf("%d/%s", p.TargetPort, p.Protocol)
		if p.PublishedPort > 0 {
			s = fmt.Sprintf("%d->%s", p.PublishedPort, s)
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return dash(strings.Join(out, ", "))
}

// host is the router Host() names, else the homepage.href host.
func host(s *facts.Service) string {
	if s == nil {
		return "-"
	}
	var hs []string
	if s.Traefik != nil {
		for _, r := range s.Traefik.Routers {
			for _, h := range r.Hosts {
				if !contains(hs, h) {
					hs = append(hs, h)
				}
			}
		}
	}
	if len(hs) == 0 && s.Tile != nil && s.Tile.Href != "" {
		if u, err := url.Parse(s.Tile.Href); err == nil && u.Hostname() != "" {
			hs = append(hs, u.Hostname())
		}
	}
	sort.Strings(hs)
	return dash(strings.Join(hs, ", "))
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
