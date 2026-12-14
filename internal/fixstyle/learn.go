// Package fixstyle learns house conventions from the loaded workspace. It is
// separate from the YAML transformer so edit mechanics don't depend on the
// workspace, facts providers, or application config.
package fixstyle

import (
	"sort"
	"strings"

	"github.com/zblach/stacks/internal/config"
	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/fix"
	"github.com/zblach/stacks/internal/workspace"
	"go.yaml.in/yaml/v3"
)

// Learn derives house style from the workspace, then applies config overrides.
func Learn(w *workspace.Workspace, f *facts.Facts, cfg *config.Config) fix.Style {
	var st fix.Style
	nets, eps, suffixes, domains, mws := counter{}, counter{}, counter{}, counter{}, counter{}
	routers := 0
	for _, s := range f.Services {
		if s.Traefik == nil || !s.Traefik.Enabled {
			continue
		}
		nets.add(s.Traefik.Network)
		for _, r := range s.Traefik.Routers {
			routers++
			for _, e := range r.EntryPoints {
				eps.add(e)
			}
			var names []string
			for _, m := range r.Middlewares {
				names = append(names, m.String())
			}
			mws.add(strings.Join(names, ","))
			for _, h := range r.Hosts {
				first, domain, ok := strings.Cut(h, ".")
				if !ok || strings.Contains(first, "$") {
					continue
				}
				domains.add(domain)
				if strings.HasPrefix(r.Name, first) {
					suffixes.add(r.Name[len(first):])
				}
			}
		}
	}
	if n := nets.top(); n != "" {
		st.Network, st.NetworkKey = n, n
		st.Learned = append(st.Learned, "traefik network "+n)
		for _, s := range w.Stacks {
			if s.Source == nil {
				continue
			}
			if nn := s.Source.Node("networks"); nn != nil && nn.Kind == yaml.MappingNode {
				for i := 0; i+1 < len(nn.Content); i += 2 {
					_, name := nodeGet(nn.Content[i+1], "name")
					if nn.Content[i].Value == n || name != nil && name.Value == n {
						st.NetworkKey = nn.Content[i].Value
					}
				}
			}
		}
	}
	if e := eps.top(); e != "" {
		st.Entrypoint = e
		st.Learned = append(st.Learned, "entrypoint "+e)
	}
	if d := domains.top(); d != "" {
		st.Host = "{name}." + d
		st.Learned = append(st.Learned, "hosts {name}."+d)
	}
	st.RouterName = "{name}"
	if suffix := suffixes.top(); suffix != "" && suffixes[suffix]*2 >= routers {
		st.RouterName = "{name}" + suffix
		st.Learned = append(st.Learned, "router names {name}"+suffix)
	}
	if middleware := mws.top(); middleware != "" {
		st.Middlewares = strings.Split(middleware, ",")
		st.Learned = append(st.Learned, "middlewares "+middleware)
	}
	st.SocketProxy = findProxy(w)

	o := cfg.Style
	if o.Network != "" {
		st.Network, st.NetworkKey = o.Network, o.Network
	}
	if o.Entrypoint != "" {
		st.Entrypoint = o.Entrypoint
	}
	if o.Host != "" {
		st.Host = o.Host
	}
	if o.RouterName != "" {
		st.RouterName = o.RouterName
	}
	if o.Middlewares != nil {
		st.Middlewares = o.Middlewares
	}
	return st
}

func findProxy(w *workspace.Workspace) *yaml.Node {
	for _, s := range w.Stacks {
		if s.Source == nil {
			continue
		}
		svcs := s.Source.Node("services")
		if svcs == nil || svcs.Kind != yaml.MappingNode {
			continue
		}
		for i := 1; i < len(svcs.Content); i += 2 {
			if _, img := nodeGet(svcs.Content[i], "image"); img != nil && strings.Contains(img.Value, "docker-socket-proxy") {
				return svcs.Content[i]
			}
		}
	}
	return nil
}

func nodeGet(m *yaml.Node, key string) (k, v *yaml.Node) {
	for i := 0; m != nil && m.Kind == yaml.MappingNode && i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i], m.Content[i+1]
		}
	}
	return nil, nil
}

type counter map[string]int

func (c counter) add(s string) {
	if s != "" {
		c[s]++
	}
}

func (c counter) top() string {
	keys := make([]string, 0, len(c))
	for k := range c {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	best := ""
	for _, k := range keys {
		if best == "" || c[k] > c[best] {
			best = k
		}
	}
	return best
}
