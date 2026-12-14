package facts

import (
	"reflect"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/zblach/stacks/internal/workspace"
)

func TestHostsOf(t *testing.T) {
	for rule, want := range map[string][]string{
		"Host(`a.example.com`)":                          {"a.example.com"},
		"Host(`A.example.com`, `b.example.com`)":         {"a.example.com", "b.example.com"},
		"Host(`a.x`) || host(`b.x`) && PathPrefix(`/p`)": {"a.x", "b.x"},
		"HostRegexp(`^.+\\.x$`)":                         nil,
		"PathPrefix(`/api`)":                             nil,
	} {
		if got := HostsOf(rule); !reflect.DeepEqual(got, want) {
			t.Errorf("HostsOf(%q) = %v, want %v", rule, got, want)
		}
	}
}

func TestParseRef(t *testing.T) {
	for in, want := range map[string]Ref{
		"sso":                   {"sso", "docker"},
		" sso@docker ":          {"sso", "docker"},
		"tinyauth-bwalrus@file": {"tinyauth-bwalrus", "file"},
	} {
		if got := ParseRef(in); got != want {
			t.Errorf("ParseRef(%q) = %v, want %v", in, got, want)
		}
	}
}

func stackWith(t *testing.T, yaml string) *workspace.Stack {
	t.Helper()
	src, err := workspace.ParseSource([]byte(yaml))
	if err != nil {
		t.Fatal(err)
	}
	return &workspace.Stack{Name: "s", Source: src}
}

func TestParseTraefik(t *testing.T) {
	st := stackWith(t, "services:\n  app:\n    labels: {}\n")
	tr := parseTraefik(st, "app", types.Labels{
		"traefik.enable":                                               "true",
		"traefik.docker.network":                                       "traefik_bwalrus",
		"traefik.http.routers.app-x.rule":                              "Host(`app.example.com`)",
		"traefik.http.routers.app-x.entrypoints":                       "web, websecure",
		"traefik.http.routers.app-x.middlewares":                       "secure, other@file",
		"traefik.http.routers.app-x.tls.certresolver":                  "le",
		"traefik.http.routers.app-x.priority":                          "10",
		"traefik.http.services.app-x.loadbalancer.server.port":         "3000",
		"traefik.http.middlewares.secure.chain.middlewares":            "sso, hdrs",
		"traefik.http.middlewares.sso.ForwardAuth.address":             "http://sso:3000/auth",
		"traefik.http.middlewares.sso.forwardauth.authResponseHeaders": "Remote-User, Remote-Email",
		"traefik.http.middlewares.hdrs.headers.stsSeconds":             "31536000",
		"TRAEFIK.HTTP.ROUTERS.app-x.SERVICE":                           "app-x",
	})
	if !tr.Enabled || tr.Network != "traefik_bwalrus" {
		t.Fatalf("enable/network: %+v", tr)
	}
	if len(tr.Routers) != 1 {
		t.Fatalf("routers: %+v", tr.Routers)
	}
	r := tr.Routers[0]
	want := &Router{
		Name: "app-x", Pos: r.Pos, Rule: "Host(`app.example.com`)", Hosts: []string{"app.example.com"},
		EntryPoints: []string{"web", "websecure"},
		Middlewares: []Ref{{"secure", "docker"}, {"other", "file"}},
		Service:     "app-x", Priority: 10, TLS: true,
	}
	if !reflect.DeepEqual(r, want) {
		t.Errorf("router:\n got %+v\nwant %+v", r, want)
	}
	kinds := map[string]string{}
	for _, m := range tr.Middlewares {
		kinds[m.Ref.Name] = m.Kind
	}
	if !reflect.DeepEqual(kinds, map[string]string{"secure": "chain", "sso": "forwardAuth", "hdrs": "headers"}) {
		t.Errorf("kinds: %v", kinds)
	}
	f := &Facts{Middlewares: map[string]*Middleware{}}
	for _, m := range tr.Middlewares {
		f.Middlewares[m.Ref.String()] = m
		if m.Kind == "forwardAuth" && !reflect.DeepEqual(m.ResponseHeaders, []string{"Remote-User", "Remote-Email"}) {
			t.Errorf("response headers: %v", m.ResponseHeaders)
		}
	}
	got := f.Expand(r.Middlewares)
	wantExp := []Ref{{"secure", "docker"}, {"sso", "docker"}, {"hdrs", "docker"}, {"other", "file"}}
	if !reflect.DeepEqual(got, wantExp) {
		t.Errorf("Expand = %v, want %v", got, wantExp)
	}
}

func TestServiceInferred(t *testing.T) {
	st := stackWith(t, "services:\n  app: {}\n")
	tr := parseTraefik(st, "app", types.Labels{
		"traefik.http.routers.r.rule":                         "Host(`r.x`)",
		"traefik.http.services.only.loadbalancer.server.port": "80",
	})
	if r := tr.Routers[0]; r.Service != "only" || !r.ServiceInferred {
		t.Errorf("inferred service: %+v", r)
	}
}

func TestExpandCycle(t *testing.T) {
	f := &Facts{Middlewares: map[string]*Middleware{
		"a@docker": {Ref: Ref{"a", "docker"}, Kind: "chain", Chain: []Ref{{"b", "docker"}}},
		"b@docker": {Ref: Ref{"b", "docker"}, Kind: "chain", Chain: []Ref{{"a", "docker"}}},
	}}
	if got := f.Expand([]Ref{{"a", "docker"}}); len(got) != 2 {
		t.Errorf("cycle: %v", got)
	}
}

func TestNoTraefikLabels(t *testing.T) {
	if tr := parseTraefik(stackWith(t, "services: {}\n"), "x", types.Labels{"wud.watch": "true"}); tr != nil {
		t.Errorf("want nil, got %+v", tr)
	}
}
