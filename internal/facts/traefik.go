package facts

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/zblach/stacks/internal/workspace"
)

// DockerProvider is the provider name Traefik gives middlewares defined in labels.
const DockerProvider = "docker"

// Ref names a middleware as name@provider.
type Ref struct {
	Name     string `json:"name"`
	Provider string `json:"provider"`
}

func (r Ref) String() string { return r.Name + "@" + r.Provider }

// ParseRef reads "name" or "name@provider". A bare name in a label belongs to the
// docker provider, as Traefik resolves it.
func ParseRef(s string) Ref {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, "@"); i >= 0 {
		return Ref{Name: s[:i], Provider: s[i+1:]}
	}
	return Ref{Name: s, Provider: DockerProvider}
}

// Traefik is what a service's traefik.* labels say.
type Traefik struct {
	Enabled     bool           `json:"enabled"`
	Network     string         `json:"network,omitempty"`
	Routers     []*Router      `json:"routers,omitempty"`
	Middlewares []*Middleware  `json:"middlewares,omitempty"` // defined here
	Services    []*LoadBalance `json:"services,omitempty"`
}

// Router is an HTTP router.
type Router struct {
	Name        string        `json:"name"`
	Pos         workspace.Pos `json:"pos"`
	Rule        string        `json:"rule,omitempty"`
	Hosts       []string      `json:"hosts,omitempty"`
	EntryPoints []string      `json:"entrypoints,omitempty"`
	Middlewares []Ref         `json:"middlewares,omitempty"`
	Service     string        `json:"service,omitempty"`
	// ServiceInferred: no .service label, and the container defines exactly one
	// load-balancer service, which Traefik links implicitly.
	ServiceInferred bool `json:"service_inferred,omitempty"`
	Priority        int  `json:"priority,omitempty"`
	TLS             bool `json:"tls,omitempty"`
}

// Middleware is a middleware defined in labels.
type Middleware struct {
	Ref     Ref               `json:"ref"`
	Kind    string            `json:"kind"`
	Stack   string            `json:"stack"`
	Service string            `json:"service"`
	Pos     workspace.Pos     `json:"pos"`
	Options map[string]string `json:"options,omitempty"` // lowercased option path -> value
	// forwardAuth only.
	Address         string   `json:"address,omitempty"`
	ResponseHeaders []string `json:"response_headers,omitempty"`
	// chain only.
	Chain []Ref `json:"chain,omitempty"`
}

// LoadBalance is an HTTP service's load balancer.
type LoadBalance struct {
	Name string `json:"name"`
	Port string `json:"port,omitempty"`
}

// middlewareKinds maps lowercased kinds to Traefik's spelling, so rules compare one form.
var middlewareKinds = map[string]string{}

func init() {
	for _, k := range []string{
		"addPrefix", "basicAuth", "buffering", "chain", "circuitBreaker", "compress",
		"contentType", "digestAuth", "errors", "forwardAuth", "grpcWeb", "headers",
		"ipAllowList", "ipWhiteList", "inFlightReq", "passTLSClientCert", "plugin",
		"rateLimit", "redirectRegex", "redirectScheme", "replacePath", "replacePathRegex",
		"retry", "stripPrefix", "stripPrefixRegex",
	} {
		middlewareKinds[strings.ToLower(k)] = k
	}
}

var hostCall = regexp.MustCompile("(?i)\\bHost\\(([^)]*)\\)")
var quoted = regexp.MustCompile("[`\"']([^`\"']+)[`\"']")

// HostsOf extracts the names in every Host(...) matcher of a rule.
func HostsOf(rule string) []string {
	var hosts []string
	for _, m := range hostCall.FindAllStringSubmatch(rule, -1) {
		for _, q := range quoted.FindAllStringSubmatch(m[1], -1) {
			hosts = append(hosts, strings.ToLower(q[1]))
		}
	}
	return hosts
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// parseTraefik reads traefik.* labels. Option names are case-insensitive, as in
// Traefik; router, middleware and service names keep their case. Nil when the
// service has no traefik labels.
func parseTraefik(st *workspace.Stack, service string, labels types.Labels) *Traefik {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		if len(k) > 8 && strings.EqualFold(k[:8], "traefik.") {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	sort.Strings(keys)
	t := &Traefik{}
	routers := map[string]*Router{}
	mws := map[string]*Middleware{}
	lbs := map[string]*LoadBalance{}
	router := func(name, key string) *Router {
		r := routers[name]
		if r == nil {
			r = &Router{Name: name, Pos: st.Source.LabelPos(service, key)}
			routers[name] = r
		}
		return r
	}

	for _, key := range keys {
		val := strings.TrimSpace(labels[key])
		parts := strings.Split(key[8:], ".")
		lower := make([]string, len(parts))
		for i, p := range parts {
			lower[i] = strings.ToLower(p)
		}
		switch {
		case len(parts) == 1 && lower[0] == "enable":
			t.Enabled, _ = strconv.ParseBool(val)
		case len(parts) == 2 && lower[0] == "docker" && lower[1] == "network":
			t.Network = val
		case len(parts) >= 4 && lower[0] == "http" && lower[1] == "routers":
			r := router(parts[2], key)
			switch opt := strings.Join(lower[3:], "."); {
			case opt == "rule":
				r.Rule, r.Hosts = val, HostsOf(val)
			case opt == "entrypoints":
				r.EntryPoints = splitList(val)
			case opt == "middlewares":
				for _, m := range splitList(val) {
					r.Middlewares = append(r.Middlewares, ParseRef(m))
				}
			case opt == "service":
				r.Service = val
			case opt == "priority":
				r.Priority, _ = strconv.Atoi(val)
			case opt == "tls" || strings.HasPrefix(opt, "tls."):
				if opt != "tls" || val != "false" {
					r.TLS = true
				}
			}
		case len(parts) >= 4 && lower[0] == "http" && lower[1] == "middlewares":
			name := parts[2]
			m := mws[name]
			if m == nil {
				kind := middlewareKinds[lower[3]]
				if kind == "" {
					kind = parts[3]
				}
				m = &Middleware{
					Ref: Ref{Name: name, Provider: DockerProvider}, Kind: kind,
					Stack: st.Name, Service: service, Pos: st.Source.LabelPos(service, key),
					Options: map[string]string{},
				}
				mws[name] = m
			}
			opt := strings.Join(lower[4:], ".")
			if opt != "" {
				m.Options[opt] = val
			}
			switch {
			case m.Kind == "forwardAuth" && opt == "address":
				m.Address = val
			case m.Kind == "forwardAuth" && opt == "authresponseheaders":
				m.ResponseHeaders = splitList(val)
			case m.Kind == "chain" && opt == "middlewares":
				for _, c := range splitList(val) {
					m.Chain = append(m.Chain, ParseRef(c))
				}
			}
		case len(parts) >= 3 && lower[0] == "http" && lower[1] == "services":
			lb := lbs[parts[2]]
			if lb == nil {
				lb = &LoadBalance{Name: parts[2]}
				lbs[parts[2]] = lb
			}
			if strings.Join(lower[3:], ".") == "loadbalancer.server.port" {
				lb.Port = val
			}
		}
	}

	for _, name := range sortedKeys(lbs) {
		t.Services = append(t.Services, lbs[name])
	}
	for _, name := range sortedKeys(routers) {
		r := routers[name]
		if r.Service == "" && len(t.Services) == 1 {
			r.Service, r.ServiceInferred = t.Services[0].Name, true
		}
		t.Routers = append(t.Routers, r)
	}
	for _, name := range sortedKeys(mws) {
		m := mws[name]
		if len(m.Options) == 0 {
			m.Options = nil
		}
		t.Middlewares = append(t.Middlewares, m)
	}
	return t
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Expand flattens a router's middlewares through chain middlewares defined in the
// workspace, depth first, in order. A ref that isn't defined here (another provider,
// or a typo) is kept as is; cycles stop at the repeat.
func (f *Facts) Expand(refs []Ref) []Ref {
	var out []Ref
	seen := map[string]bool{}
	var walk func([]Ref)
	walk = func(rs []Ref) {
		for _, r := range rs {
			key := r.String()
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, r)
			if m := f.Middlewares[key]; m != nil && m.Kind == "chain" {
				walk(m.Chain)
			}
		}
	}
	walk(refs)
	return out
}
