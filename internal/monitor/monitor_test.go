package monitor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zblach/stacks/internal/config"
	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/workspace"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

const gatusStack = `name: gatus
services:
  gatus:
    container_name: gatus
    image: ghcr.io/twin/gatus:v5.38.0
    environment:
      GATUS_CONFIG_PATH: /config
    volumes:
      - ./config:/config:ro
    networks: [edge]
networks:
  edge:
    external: true
    name: traefik_edge
`

const dozzleStack = `name: dozzle
services:
  dozzle:
    container_name: dozzle
    image: amir20/dozzle:v8.14.0
    networks: [traefik_edge]
    labels:
      traefik.enable: "true"
      traefik.http.routers.dozzle.rule: Host(` + "`logs.example.com`" + `)
      traefik.http.services.dozzle.loadbalancer.server.port: "8080"
networks:
  traefik_edge:
    external: true
`

const appStack = `name: app
services:
  web:
    container_name: app-web
    image: nginx:1.27.0
    networks: [traefik_edge]
    healthcheck:
      test: [CMD, wget, -qO-, "http://127.0.0.1:80/healthz"]
    labels:
      traefik.enable: "true"
      traefik.http.routers.app.rule: Host(` + "`app.example.com`" + `)
      traefik.http.routers.app.service: app
      traefik.http.services.app.loadbalancer.server.port: "80"
  py:
    container_name: app-py
    image: python:3.13
    networks: [traefik_edge]
    healthcheck:
      test: [CMD, python, -c, "import http.client as h; c = h.HTTPConnection('127.0.0.1', 1970); c.request('GET', '/ping')"]
    labels:
      traefik.enable: "true"
      traefik.http.routers.py.rule: Host(` + "`py.example.com`" + `)
      traefik.http.services.py.loadbalancer.server.port: "1970"
  db:
    image: postgres:17
    x-stacks:
      monitor: {skip: internal only}
  peer:
    container_name: app-peer
    image: busybox:1.37
    ports: ["6881:6881"]
    x-stacks:
      ports: {"6881": bittorrent peers}
  lonely:
    container_name: app-lonely
    image: nginx:1.27.0
    labels:
      traefik.enable: "true"
      traefik.http.routers.lonely.rule: Host(` + "`lonely.example.com`" + `)
networks:
  traefik_edge:
    external: true
`

func plan(t *testing.T, root string, cfg *config.Config) *Plan {
	t.Helper()
	w, err := workspace.Load(context.Background(), root, workspace.Options{Env: []string{"HOME=/home/test"}})
	if err != nil {
		t.Fatal(err)
	}
	if cfg == nil {
		cfg = &config.Config{}
	}
	cfg.Root = root
	return Build(w, facts.Derive(w), cfg)
}

func fixture(t *testing.T) string {
	root := t.TempDir()
	write(t, filepath.Join(root, "gatus", "compose.yaml"), gatusStack)
	write(t, filepath.Join(root, "dozzle", "compose.yaml"), dozzleStack)
	write(t, filepath.Join(root, "app", "compose.yaml"), appStack)
	return root
}

func TestBuildDerivesProbes(t *testing.T) {
	root := fixture(t)
	p := plan(t, root, nil)
	if !p.Enabled || p.Writer != "gatus" {
		t.Fatalf("enabled=%v writer=%q", p.Enabled, p.Writer)
	}
	if want := filepath.Join(root, "gatus", "config", "stacks.yaml"); p.Output != want {
		t.Fatalf("output %q, want %q", p.Output, want)
	}
	if p.LogsURL != "https://logs.example.com/show?name={container}" {
		t.Fatalf("logs url %q", p.LogsURL)
	}
	got := map[string]string{}
	for _, pr := range p.Probes {
		got[pr.Group+"/"+pr.Name] = pr.URL
	}
	want := map[string]string{
		"app/web (http)":       "http://app-web:80/healthz",      // healthcheck path, same port
		"app/py (http)":        "http://app-py:1970/ping",        // python http.client healthcheck
		"dozzle/dozzle (http)": "http://dozzle:8080/healthcheck", // known route; exec healthcheck has no path
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %q, want %q", k, got[k], v)
		}
	}
	if _, ok := got["app/db"]; ok {
		t.Error("skipped service probed")
	}
	if s := p.Services["app/lonely"]; s == nil || !strings.Contains(s.Uncovered, "loadbalancer") {
		t.Errorf("lonely: want uncovered (no port), got %+v", s)
	}
	if s := p.Services["app/peer"]; s == nil || !strings.Contains(s.Uncovered, "6881") {
		t.Errorf("peer: want uncovered (declared port), got %+v", s)
	}
	if s := p.Services["app/web"]; s.DozzleURL != "https://app.example.com" || !s.Reachable {
		t.Errorf("web: %+v", s)
	}
}

func TestStaleWriteAndRender(t *testing.T) {
	root := fixture(t)
	cfg := &config.Config{}
	cfg.Monitor.Alerts = []string{"ntfy"}
	p := plan(t, root, cfg)
	if why, _ := p.Stale(); why != "missing" {
		t.Fatalf("stale = %q, want missing", why)
	}
	if changed, err := p.Write(); err != nil || !changed {
		t.Fatalf("write: %v %v", changed, err)
	}
	if why, _ := p.Stale(); why != "" {
		t.Fatalf("stale after write = %q", why)
	}
	data, _ := os.ReadFile(p.Output)
	for _, s := range []string{
		"description: 'logs: https://logs.example.com/show?name=app-web'",
		"type: ntfy", "ignore-redirect: true", "link: https://logs.example.com/",
	} {
		if !strings.Contains(string(data), s) {
			t.Errorf("rendered file lacks %q:\n%s", s, data)
		}
	}
	write(t, p.Output, "endpoints: []\n")
	if why, _ := p.Stale(); why != "out of date" {
		t.Fatalf("stale = %q, want out of date", why)
	}
}

func TestOverridesAndTCP(t *testing.T) {
	root := fixture(t)
	write(t, filepath.Join(root, "app", "compose.yaml"), strings.Replace(appStack, `    x-stacks:
      ports: {"6881": bittorrent peers}`, `    x-stacks:
      ports: {"6881": bittorrent peers}
      monitor: {tcp: [6881], name: Peers, group: Torrents}`, 1))
	p := plan(t, root, nil)
	var found *Probe
	for _, pr := range p.Probes {
		if pr.Service == "peer" {
			found = pr
		}
	}
	if found == nil || found.URL != "tcp://app-peer:6881" || found.Name != "Peers (tcp/6881)" || found.Group != "Torrents" || found.Conditions[0] != "[CONNECTED] == true" {
		t.Fatalf("peer probe: %+v", found)
	}
}

func TestUnreachableAndConfigFile(t *testing.T) {
	root := fixture(t)
	write(t, filepath.Join(root, "gatus", "compose.yaml"), strings.Replace(
		strings.Replace(gatusStack, "GATUS_CONFIG_PATH: /config", "GATUS_CONFIG_PATH: /config/config.yaml", 1),
		"name: traefik_edge", "name: other", 1))
	p := plan(t, root, nil)
	if len(p.Problems) == 0 || !strings.Contains(p.Problems[0], "is the file") {
		t.Fatalf("problems: %v", p.Problems)
	}
	if p.Services["app/web"].Reachable {
		t.Error("web reachable across disjoint networks")
	}
}

func TestOffWithoutMonitor(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "app", "compose.yaml"), appStack)
	if p := plan(t, root, nil); p.Enabled {
		t.Fatal("enabled with no gatus and no writer")
	}
	cfg := &config.Config{}
	cfg.Monitor.Writer = "none"
	write(t, filepath.Join(root, "gatus", "compose.yaml"), gatusStack)
	if p := plan(t, root, cfg); p.Enabled {
		t.Fatal("writer none still enabled")
	}
}

func TestHealthcheckURL(t *testing.T) {
	for _, c := range []struct {
		test       []string
		port, path string
	}{
		{[]string{"CMD", "curl", "-fsS", "http://127.0.0.1:8080/"}, "8080", "/"},
		{[]string{"CMD", "wget", "-q", "http://localhost/api/health"}, "80", "/api/health"},
		{[]string{"CMD-SHELL", "wget -qO- http://127.0.0.1:3000/health || exit 1"}, "3000", "/health"},
		{[]string{"CMD", "/app/pocket-id", "healthcheck"}, "", ""},
		{[]string{"CMD-SHELL", "pg_isready"}, "", ""},
	} {
		port, path := healthcheckURL(c.test)
		if port != c.port || path != c.path {
			t.Errorf("%v: got %q %q, want %q %q", c.test, port, path, c.port, c.path)
		}
	}
}

func TestPublicHostOf(t *testing.T) {
	got := PublicHostOf(map[string]string{
		"traefik.http.routers.a.rule": "Host(`${HOST}`)",
		"traefik.http.routers.b.rule": "Host(`b.example.com`) && PathPrefix(`/x`)",
	})
	if got != "b.example.com" {
		t.Fatalf("got %q", got)
	}
}

func TestHTTPProbesNeedAConnection(t *testing.T) {
	if got := connected([]string{"[STATUS] < 400"}); len(got) != 2 || got[0] != "[CONNECTED] == true" {
		t.Errorf("default: %v", got)
	}
	if got := connected([]string{"[CONNECTED] == true", "[STATUS] == 200"}); len(got) != 2 {
		t.Errorf("already tested: %v", got)
	}
}

func TestDockerHealthThroughTheMonitorsProxy(t *testing.T) {
	root := fixture(t)
	write(t, filepath.Join(root, "gatus", "compose.yaml"), strings.Replace(gatusStack, "    networks: [edge]\n",
		"    networks: [edge, socket]\n  docker:\n    container_name: gatus-socket-proxy\n    image: tecnativa/docker-socket-proxy:3.4\n    networks: [socket]\n", 1)+
		"  socket:\n    internal: true\n")
	write(t, filepath.Join(root, "books", "compose.yaml"), "name: books\nservices:\n  postgres:\n    container_name: books-db\n    image: postgres:17\n    healthcheck:\n      test: [CMD, pg_isready]\n")
	p := plan(t, root, nil)
	if p.DockerURL != "http://gatus-socket-proxy:2375" {
		t.Fatalf("docker url %q", p.DockerURL)
	}
	var db, web, webDocker *Probe
	for _, pr := range p.Probes {
		switch pr.Container {
		case "books-db":
			db = pr
		case "app-web":
			if pr.Kind == "docker" {
				webDocker = pr
			} else {
				web = pr
			}
		}
	}
	if db == nil || db.Kind != "docker" || !strings.Contains(db.URL, "/containers/json?all=true&filters=") ||
		!strings.Contains(db.URL, "books-db") || db.Conditions[len(db.Conditions)-1] != "[BODY][0].Status == pat(*(healthy)*)" {
		t.Fatalf("db probe: %+v", db)
	}
	if web == nil || web.Kind != "http" {
		t.Fatalf("routed services keep their HTTP probe: %+v", web)
	}
	if webDocker == nil || !strings.Contains(webDocker.URL, "app-web") {
		t.Fatalf("routed services also get a docker probe: %+v", webDocker)
	}
	if ss := p.Services["books/postgres"]; !ss.Reachable || ss.Uncovered != "" {
		t.Fatalf("docker-probed service status: %+v", ss)
	}
}

func TestHealthPathsWant200(t *testing.T) {
	p := plan(t, fixture(t), nil)
	for _, pr := range p.Probes {
		want := "[STATUS] < 400"
		if strings.HasSuffix(pr.URL, "/healthz") || strings.HasSuffix(pr.URL, "/ping") || strings.HasSuffix(pr.URL, "/healthcheck") {
			want = "[STATUS] == 200"
		}
		if pr.Kind == "http" && pr.Conditions[len(pr.Conditions)-1] != want {
			t.Errorf("%s: %v, want %s", pr.URL, pr.Conditions, want)
		}
	}
}
