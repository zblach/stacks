// Package facts turns the labels of a loaded workspace into typed facts, so rules
// query routers, middlewares, watches and tiles instead of string-matching labels.
// Each provider (traefik, wud, homepage) owns its label grammar and its tests.
package facts

import (
	"sort"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/zblach/stacks/internal/workspace"
)

// Facts is everything the providers derived from a workspace.
type Facts struct {
	Services []*Service `json:"services"`
	// Middlewares defined anywhere in the workspace, keyed by Ref.String().
	Middlewares map[string]*Middleware `json:"middlewares,omitempty"`
}

// Service is one compose service and the facts about it.
type Service struct {
	Stack         string          `json:"stack"`
	Name          string          `json:"name"`
	Pos           workspace.Pos   `json:"pos"`
	ContainerName string          `json:"container_name,omitempty"`
	Image         string          `json:"image,omitempty"`
	Ports         []PublishedPort `json:"ports,omitempty"`
	Traefik       *Traefik        `json:"traefik,omitempty"`
	Watch         *Watch          `json:"watch,omitempty"`
	Tile          *Tile           `json:"tile,omitempty"`
}

// PublishedPort is a port published on the host. Reason is its x-stacks.ports
// declaration; empty means undeclared.
type PublishedPort struct {
	Published string `json:"published"`
	Target    uint32 `json:"target"`
	Protocol  string `json:"protocol,omitempty"`
	HostIP    string `json:"host_ip,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// Derive runs every provider over every loaded stack. Stacks that failed to load
// contribute nothing; their diagnostics already say why.
func Derive(w *workspace.Workspace) *Facts {
	f := &Facts{Middlewares: map[string]*Middleware{}}
	for _, st := range w.Stacks {
		if st.Resolved == nil {
			continue
		}
		for _, name := range orderedServices(st) {
			sc, ok := st.Resolved.Services[name]
			if !ok {
				continue
			}
			svc := &Service{
				Stack: st.Name, Name: name, Pos: st.Source.ServicePos(name),
				ContainerName: sc.ContainerName, Image: sc.Image,
			}
			svc.Ports = publishedPorts(sc, st.ServiceSettings[name])
			svc.Traefik = parseTraefik(st, name, sc.Labels)
			svc.Watch = parseWatch(sc.Labels)
			svc.Tile = parseTile(sc.Labels)
			if svc.Traefik != nil {
				for _, m := range svc.Traefik.Middlewares {
					f.Middlewares[m.Ref.String()] = m
				}
			}
			f.Services = append(f.Services, svc)
		}
	}
	return f
}

// orderedServices is file order, then any resolved services the source view missed
// (for example from extends), sorted.
func orderedServices(st *workspace.Stack) []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range st.ServiceOrder {
		seen[n] = true
		out = append(out, n)
	}
	var extra []string
	for n := range st.Resolved.Services {
		if !seen[n] {
			extra = append(extra, n)
		}
	}
	sort.Strings(extra)
	return append(out, extra...)
}

func publishedPorts(sc types.ServiceConfig, set workspace.ServiceSettings) []PublishedPort {
	var out []PublishedPort
	for _, p := range sc.Ports {
		if p.Published == "" {
			continue
		}
		pp := PublishedPort{Published: p.Published, Target: p.Target, Protocol: p.Protocol, HostIP: p.HostIP}
		// A range ("8000-8010") is declared by its first port.
		first, _, _ := strings.Cut(p.Published, "-")
		pp.Reason = set.Ports[first]
		out = append(out, pp)
	}
	return out
}

// Service returns the named service's facts, or nil.
func (f *Facts) Service(stack, name string) *Service {
	for _, s := range f.Services {
		if s.Stack == stack && s.Name == name {
			return s
		}
	}
	return nil
}
