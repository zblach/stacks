// Package fix brings a compose file up to house style: the conventions the other
// stacks in the workspace already follow (learned from them, overridable in the
// config's style section), applied per provider only where the provider applies.
// It's what `stacks new` runs on a pasted upstream sample, and `settle --fix` on an
// existing stack. Every change is reported as a note; secrets move to .env and are
// never printed.
package fix

import (
	"sort"
	"strings"

	"github.com/zblach/stacks/internal/config"
	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/workspace"
	"go.yaml.in/yaml/v3"
)

// Style is the house style a fix applies.
type Style struct {
	Network     string   // traefik network name; "" means no traefik fixes
	NetworkKey  string   // its key under top-level networks (usually the same)
	Entrypoint  string   // router entrypoint
	Host        string   // router host pattern; {name} is the stack
	RouterName  string   // router (and load-balancer service) name pattern; {name} is the stack
	Middlewares []string // on every new router
	WUD         bool     // add wud labels
	PinMajor    bool     // wud.tag.include pins the major version (^v3\.\d+\.\d+$)
	// SocketProxy is an existing proxy service to copy (image, env, mounts, labels,
	// hardening); nil means the built-in default.
	SocketProxy *yaml.Node
	Learned     []string // what came from the workspace, for the user
}

// Learn derives the style from the workspace, then applies the config's overrides.
func Learn(w *workspace.Workspace, f *facts.Facts, cfg *config.Config) Style {
	var st Style
	nets, eps, suffixes, domains, mws := counter{}, counter{}, counter{}, counter{}, counter{}
	routers := 0
	wudOn, wudAll, pinned := 0, 0, 0
	for _, s := range f.Services {
		if s.Watch != nil {
			wudAll++
			if s.Watch.Watch {
				wudOn++
			}
			if strings.HasPrefix(s.Watch.TagInclude, `^v`) && len(s.Watch.TagInclude) > 2 && isDigit(s.Watch.TagInclude[2]) ||
				strings.HasPrefix(s.Watch.TagInclude, `^`) && len(s.Watch.TagInclude) > 1 && isDigit(s.Watch.TagInclude[1]) {
				pinned++
			}
		}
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
			// Router name = prefix + suffix, where the prefix starts its host:
			// swingmx-bwalrus routes swingmx.bwalrus.enyo.bysh.me.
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
					_, name := get(nn.Content[i+1], "name")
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
	if sfx := suffixes.top(); sfx != "" && suffixes[sfx]*2 >= routers {
		st.RouterName = "{name}" + sfx
		st.Learned = append(st.Learned, "router names {name}"+sfx)
	}
	if m := mws.top(); m != "" {
		st.Middlewares = strings.Split(m, ",")
		st.Learned = append(st.Learned, "middlewares "+m)
	}
	if wudOn > 0 {
		st.WUD = true
		st.PinMajor = pinned*2 >= wudAll
		st.Learned = append(st.Learned, "wud labels")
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
	if cfg.Updates.Source == "wud" {
		st.WUD = true
	}
	return st
}

// findProxy returns the first docker-socket-proxy service in the workspace.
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
			if _, img := get(svcs.Content[i], "image"); img != nil && strings.Contains(img.Value, "docker-socket-proxy") {
				return svcs.Content[i]
			}
		}
	}
	return nil
}

type counter map[string]int

func (c counter) add(s string) {
	if s != "" {
		c[s]++
	}
}

// top is the most common value; ties go to the alphabetically first.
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

func isDigit(b byte) bool { return b >= '0' && b <= '9' }
