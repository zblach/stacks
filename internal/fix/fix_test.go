package fix_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zblach/stacks/internal/config"
	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/fix"
	"github.com/zblach/stacks/internal/fixstyle"
	"github.com/zblach/stacks/internal/updates"
	"github.com/zblach/stacks/internal/workspace"
	"go.yaml.in/yaml/v3"
)

// house is a workspace in Zak's style: one routed, WUD-watched app behind tinyauth,
// and a homepage stack with a socket proxy.
const house = `name: swingmx
services:
  swingmusic:
    container_name: swingmusic
    image: ghcr.io/swingmx/swingmusic:v3.0.0
    networks: [default, traefik_bwalrus]
    labels:
      traefik.docker.network: traefik_bwalrus
      traefik.enable: "true"
      traefik.http.routers.swingmx-bwalrus.entrypoints: web
      traefik.http.routers.swingmx-bwalrus.middlewares: tinyauth-bwalrus@docker
      traefik.http.routers.swingmx-bwalrus.rule: Host(` + "`swingmx.bwalrus.enyo.bysh.me`" + `)
      traefik.http.routers.swingmx-bwalrus.service: swingmx-bwalrus
      traefik.http.services.swingmx-bwalrus.loadbalancer.server.port: "1970"
      wud.tag.include: ^v3\.\d+\.\d+$$
      wud.watch: "true"
networks:
  traefik_bwalrus:
    external: true
`

const proxyStack = `services:
  socket-proxy:
    container_name: homepage-socket-proxy
    image: tecnativa/docker-socket-proxy:3.4
    restart: unless-stopped
    environment:
      CONTAINERS: '1'
      POST: '0'
    volumes:
      - ${HOME}/.docker/run/docker.sock:/var/run/docker.sock:ro
    networks: [socket]
    labels:
      wud.tag.include: ^\d+\.\d+(\.\d+)?$$
      wud.watch: "true"
      homepage.group: Infra
networks:
  socket:
    internal: true
`

func learn(t *testing.T) fix.Style {
	t.Helper()
	root := t.TempDir()
	for name, body := range map[string]string{"swingmx": house, "homepage": proxyStack} {
		os.MkdirAll(filepath.Join(root, name), 0o755)
		os.WriteFile(filepath.Join(root, name, "compose.yaml"), []byte(body), 0o644)
	}
	w, err := workspace.Load(context.Background(), root, workspace.Options{Env: []string{"HOME=/home/test"}})
	if err != nil {
		t.Fatal(err)
	}
	return fixstyle.Learn(w, facts.Derive(w), &config.Config{})
}

func TestLearn(t *testing.T) {
	st := learn(t)
	if st.Network != "traefik_bwalrus" || st.Entrypoint != "web" || st.Host != "{name}.bwalrus.enyo.bysh.me" ||
		st.RouterName != "{name}-bwalrus" || strings.Join(st.Middlewares, ",") != "tinyauth-bwalrus@docker" ||
		st.SocketProxy == nil {
		t.Errorf("%+v", st)
	}
}

// upstream is a typical README sample: version key, published HTTP port, a literal
// password, the docker socket, :latest on the db.
const upstream = `version: "3.8"
services:
  app:
    image: ghcr.io/acme/dash:2.4.1
    ports:
      - "8080:8080"
      - "51413:51413/udp"
    environment:
      - ADMIN_PASSWORD=hunter2
      - DB_HOST=db
      - OIDC_CLIENT_ID=
      - TZ=${TZ}
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - ./data:/data
  db:
    image: postgres:18
    environment:
      POSTGRES_PASSWORD: hunter2
`

func TestApply(t *testing.T) {
	st := learn(t)
	tracker := updates.WUD{PinMajor: true}
	r, err := fix.Apply([]byte(upstream), fix.Options{Stack: "dash", Style: st, Metadata: tracker, Env: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	out := string(r.Data)
	var doc map[string]any
	if err := yaml.Unmarshal(r.Data, &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "hunter2") {
		t.Errorf("a secret stayed in the file:\n%s", out)
	}
	if r.Env["ADMIN_PASSWORD"] != "hunter2" || r.Env["POSTGRES_PASSWORD"] != "hunter2" {
		t.Errorf("env %v", keysOf(r.Env))
	}
	for _, n := range r.Notes {
		if strings.Contains(n, "hunter2") {
			t.Errorf("a note printed a secret: %s", n)
		}
	}
	svcs := doc["services"].(map[string]any)
	app := svcs["app"].(map[string]any)
	l := app["labels"].(map[string]any)
	checks := map[string]bool{
		"version dropped":        doc["version"] == nil,
		"name":                   doc["name"] == "dash",
		"container_name":         app["container_name"] == "dash-app",
		"router rule":            l["traefik.http.routers.dash-app-bwalrus.rule"] == "Host(`dash-app.bwalrus.enyo.bysh.me`)",
		"middleware":             l["traefik.http.routers.dash-app-bwalrus.middlewares"] == "tinyauth-bwalrus@docker",
		"lb port":                l["traefik.http.services.dash-app-bwalrus.loadbalancer.server.port"] == "8080",
		"wud include pins major": l["wud.tag.include"] == `^2\.\d+\.\d+$$`,
		"udp port kept":          strings.Contains(out, "51413:51413/udp") && !strings.Contains(out, `"8080:8080"`),
		"proxy sidecar":          svcs["socket-proxy"] != nil,
		"proxy copied":           strings.Contains(out, "docker-socket-proxy:3.4") && strings.Contains(out, ".docker/run/docker.sock"),
		"proxy no homepage":      !strings.Contains(out, "homepage.group"),
		"sock unmounted":         !strings.Contains(out, "/var/run/docker.sock:/var/run/docker.sock\n"),
		"docker host":            strings.Contains(out, "DOCKER_HOST=tcp://socket-proxy:2375"),
		"guarded":                strings.Contains(out, "TZ=${TZ:?set TZ}"),
		"cap_drop":               app["cap_drop"] != nil,
		"db floating digest":     strings.Contains(out, "wud.watch.digest"),
		"networks":               strings.Contains(out, "traefik_bwalrus:\n    external: true") && strings.Contains(out, "socket:\n    internal: true"),
	}
	for name, ok := range checks {
		if !ok {
			t.Errorf("%s\n%s", name, out)
		}
	}
	joined := strings.Join(r.Notes, "\n")
	if !strings.Contains(joined, "speaks OIDC (OIDC_CLIENT_ID)") || !strings.Contains(joined, "x-stacks.ports") {
		t.Errorf("notes:\n%s", joined)
	}

	// A second pass changes nothing: the fixes are idempotent.
	again, err := fix.Apply(r.Data, fix.Options{Stack: "dash", Style: st, Metadata: tracker, Env: r.Env})
	if err != nil {
		t.Fatal(err)
	}
	if string(again.Data) != out || len(again.Env) != 0 {
		t.Errorf("not idempotent:\n%s\n---\n%s", out, again.Data)
	}
}

func TestEnvKeyCollision(t *testing.T) {
	r, err := fix.Apply([]byte("services:\n  a:\n    image: x:1.0.0\n    environment: {API_TOKEN: one}\n  b:\n    image: y:1.0.0\n    environment: {API_TOKEN: two}\n"),
		fix.Options{Stack: "s", Env: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	if r.Env["API_TOKEN"] != "one" || r.Env["B_API_TOKEN"] != "two" {
		t.Errorf("env %v", keysOf(r.Env))
	}
}

func TestKnobs(t *testing.T) {
	r, err := fix.Apply([]byte("services:\n  ld:\n    container_name: \"${LD_NAME:-linkding}\"\n    image: x/ld:1.0.0\n    volumes: [\"${LD_DIR:-./data}:/data\"]\n    environment: {A: \"${A:-1}\"}\n"),
		fix.Options{Stack: "ld", Env: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	out := string(r.Data)
	if !strings.Contains(out, "container_name: linkding") || !strings.Contains(out, "./data:/data") || !strings.Contains(out, "${A:-1}") {
		t.Errorf("%s", out)
	}
}

func TestTagFilter(t *testing.T) {
	for tag, want := range map[string]string{"v3.0.0": `^v3\.\d+\.\d+$$`, "1.27.0-alpine": `^1\.\d+\.\d+-alpine$$`} {
		if got := updates.TagFilter(tag, true); got != want {
			t.Errorf("%s: %s", tag, got)
		}
	}
	if got := updates.TagFilter("1.2.3", false); got != `^\d+\.\d+\.\d+$$` {
		t.Error(got)
	}
}

func keysOf(m map[string]string) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	return ks
}

// Options.Labels sets derived labels on services that are already routed, notes
// each change, and changes nothing the second time.
func TestApplyDerivedLabels(t *testing.T) {
	o := fix.Options{Stack: "swingmx", Labels: func(cur map[string]string) map[string]string {
		if cur["traefik.enable"] == "true" {
			return map[string]string{"dev.dozzle.url": "https://swingmx.bwalrus.enyo.bysh.me"}
		}
		return nil
	}}
	r, err := fix.Apply([]byte(house), o)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(r.Data), "dev.dozzle.url: https://swingmx.bwalrus.enyo.bysh.me") {
		t.Fatalf("label not set:\n%s", r.Data)
	}
	if !strings.Contains(strings.Join(r.Notes, "\n"), "dev.dozzle.url=") {
		t.Errorf("no note: %v", r.Notes)
	}
	again, err := fix.Apply(r.Data, o)
	if err != nil {
		t.Fatal(err)
	}
	if string(again.Data) != string(r.Data) {
		t.Errorf("second run changed the file")
	}
}

func TestNoInitOnS6Images(t *testing.T) {
	r, err := fix.Apply([]byte("services:\n  qb:\n    image: lscr.io/linuxserver/qbittorrent:5.3.1\n  web:\n    image: nginx:1.27.0\n"),
		fix.Options{Stack: "qb", Env: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	out := string(r.Data)
	qb, web, _ := strings.Cut(out, "  web:")
	if strings.Contains(qb, "init:") || !strings.Contains(web, "init: true") {
		t.Errorf("init belongs on nginx, not on the s6 image:\n%s", out)
	}
}
