package facts

import (
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/zblach/stacks/internal/workspace"
)

// Edge is one cross-stack reference. Exact edges come from labels whose grammar says
// "this names that"; heuristic ones from strings that look like references (a URL
// whose host is a bare container name).
type Edge struct {
	From  string `json:"from"` // stack/service
	Kind  string `json:"kind"` // middleware, network, container, url-host
	To    string `json:"to"`   // middleware ref, network name, container or service name
	Via   string `json:"via"`  // the label or env key that holds it
	Exact bool   `json:"exact"`
}

var urlInText = regexp.MustCompile(`[a-z][a-z0-9+.-]*://[^\s"',]+`)

// Edges lists every reference the workspace makes, sorted. Env values are scanned for
// URL hosts only; values themselves are never kept.
func Edges(w *workspace.Workspace, f *Facts) []Edge {
	var out []Edge
	for _, st := range w.Stacks {
		if st.Resolved == nil {
			continue
		}
		for _, name := range orderedServices(st) {
			sc, ok := st.Resolved.Services[name]
			if !ok {
				continue
			}
			from := st.Name + "/" + name
			if s := f.Service(st.Name, name); s != nil && s.Traefik != nil {
				for _, r := range s.Traefik.Routers {
					for _, m := range r.Middlewares {
						out = append(out, Edge{from, "middleware", m.String(), "traefik.http.routers." + r.Name + ".middlewares", true})
					}
				}
				if s.Traefik.Network != "" {
					out = append(out, Edge{from, "network", s.Traefik.Network, "traefik.docker.network", true})
				}
			}
			for net := range sc.Networks {
				if n, ok := st.Resolved.Networks[net]; ok && bool(n.External) {
					out = append(out, Edge{from, "network", n.Name, "networks", true})
				}
			}
			if c := sc.Labels["homepage.container"]; c != "" {
				out = append(out, Edge{from, "container", c, "homepage.container", true})
			}
			scan := func(via, text string) {
				for _, u := range urlInText.FindAllString(text, -1) {
					p, err := url.Parse(u)
					if err != nil || p.Hostname() == "" || strings.Contains(p.Hostname(), ".") || p.Hostname() == "localhost" {
						continue
					}
					out = append(out, Edge{from, "url-host", strings.ToLower(p.Hostname()), via, false})
				}
			}
			for k, v := range sc.Labels {
				scan(k, v)
			}
			for k, v := range sc.Environment {
				if v != nil {
					scan(k, *v)
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.To != b.To {
			return a.To < b.To
		}
		if a.From != b.From {
			return a.From < b.From
		}
		return a.Via < b.Via
	})
	return dedupe(out)
}

func dedupe(es []Edge) []Edge {
	var out []Edge
	for i, e := range es {
		if i > 0 && e == es[i-1] {
			continue
		}
		out = append(out, e)
	}
	return out
}

// Names is every name a reference could point at: container names, service names
// and stack/service, for url-host and container edges.
func Names(w *workspace.Workspace, f *Facts) map[string]bool {
	names := map[string]bool{}
	for _, s := range f.Services {
		names[s.Name] = true
		names[s.Stack+"/"+s.Name] = true
		if s.ContainerName != "" {
			names[strings.ToLower(s.ContainerName)] = true
		}
	}
	return names
}
