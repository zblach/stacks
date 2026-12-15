package lint

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zblach/stacks/internal/config"
	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/workspace"
)

func monitorLint(t *testing.T, root string) result {
	t.Helper()
	w, err := workspace.Load(context.Background(), root, workspace.Options{Env: []string{"HOME=/home/test"}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Root: root}
	none := []config.Requirement{}
	cfg.Traefik.Require = &none
	set, err := LoadSet(nil)
	if err != nil {
		t.Fatal(err)
	}
	all := Run(set, BuildModel(w, facts.Derive(w), cfg, &facts.HomepageConfig{}), Options{})
	for _, st := range w.Stacks {
		all = append(all, st.Diagnostics...)
	}
	Sort(all)
	var lines []string
	for _, x := range all {
		lines = append(lines, x.String())
	}
	return result{t, lines}
}

func TestMonitorRules(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "gatus", "compose.yaml"), `name: gatus
services:
  gatus:
    container_name: gatus
    image: ghcr.io/twin/gatus:v5.38.0
    environment: {GATUS_CONFIG_PATH: /config}
    volumes: ["./config:/config:ro"]
    networks: [edge]
    x-stacks:
      monitor: {healthcheck: scratch image, no shell}
networks:
  edge: {external: true, name: traefik_edge}
`)
	write(t, filepath.Join(root, "logs", "compose.yaml"), `name: logs
services:
  dozzle:
    container_name: dozzle
    image: amir20/dozzle:v8.14.0
    healthcheck: {test: [CMD, /dozzle, healthcheck]}
    networks: [traefik_edge]
    labels:
      dev.dozzle.url: https://logs.example.com
      traefik.enable: "true"
      traefik.http.routers.logs.rule: Host(`+"`logs.example.com`"+`)
      traefik.http.services.logs.loadbalancer.server.port: "8080"
networks:
  traefik_edge: {external: true}
`)
	write(t, filepath.Join(root, "app", "compose.yaml"), `name: app
services:
  web:
    container_name: web
    image: nginx:1.27.0
    labels:
      traefik.enable: "true"
      traefik.http.routers.web.rule: Host(`+"`web.example.com`"+`)
      traefik.http.services.web.loadbalancer.server.port: "80"
    x-stacks:
      monitor: {pth: /typo}
`)
	r := monitorLint(t, root)
	r.has("ERROR", "*", "monitor/stale", "missing")
	r.has("ERROR", "app/web", "monitor/unreachable", "traefik_edge")
	r.has("WARN", "app/web", "monitor/healthcheck-missing", "no healthcheck")
	r.has("WARN", "app/web", "dozzle/url", "want https://web.example.com")
	r.has("ERROR", "app/web", "x-stacks/type", "monitor.pth")
	r.hasnt("WARN", "gatus/gatus", "monitor/healthcheck-missing")
	r.hasnt("WARN", "logs/dozzle", "dozzle/url")
	r.hasnt("ERROR", "logs/dozzle", "monitor/unreachable")
}
