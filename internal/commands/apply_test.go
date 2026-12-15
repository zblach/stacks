package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const authStackFile = `services:
  tinyauth:
    container_name: tinyauth
    image: nginx:1.27.0
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    labels:
      traefik.http.middlewares.tinyauth.forwardauth.address: http://tinyauth:3000/
      wud.tag.include: ^\d+\.\d+\.\d+$$
      wud.watch: "true"
`

const routedStack = `services:
  web:
    container_name: web
    image: nginx:1.27.0
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    labels:
      traefik.enable: "true"
      traefik.http.routers.web.entrypoints: web
      traefik.http.routers.web.middlewares: tinyauth@docker
      traefik.http.routers.web.rule: Host(` + "`a.x`" + `)
      traefik.http.services.web.loadbalancer.server.port: "80"
      wud.tag.include: ^\d+\.\d+\.\d+$$
      wud.watch: "true"
`

func depRoot(t *testing.T) string {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "zauth", "compose.yaml"), authStackFile) // sorts after app: order must come from the edge
	writeFile(t, filepath.Join(root, "app", "compose.yaml"), routedStack)
	return root
}

func TestApplyOrdersByDependency(t *testing.T) {
	root := depRoot(t)
	cfg, log := fakeCompose(t, root, "")
	gone := filepath.Join(root, "old", "compose.yaml")
	t.Setenv("FAKE_COMPOSE_LS", `[{"Name":"old","Status":"running(1)","ConfigFiles":"`+gone+`"},{"Name":"elsewhere","Status":"running(1)","ConfigFiles":"/srv/x/compose.yaml"}]`)

	r := stacks(t, cfg, "apply", "--dry-run")
	if r.code != 0 || !strings.Contains(r.out, "down  old (no compose file") || strings.Contains(r.out, "elsewhere") {
		t.Fatalf("plan: %d\n%s%s", r.code, r.out, r.err)
	}
	if strings.Index(r.out, "up    zauth --wait") > strings.Index(r.out, "up    app  (after zauth)") {
		t.Fatalf("order:\n%s", r.out)
	}
	if calls(t, log) != "" && strings.Contains(calls(t, log), " up") {
		t.Fatal("dry run ran up")
	}

	r = stacks(t, cfg, "--yes", "apply")
	c := calls(t, log)
	i, j := strings.Index(c, "zauth up -d --wait"), strings.Index(c, "app up -d")
	if r.code != 0 || i < 0 || j < 0 || i > j || !strings.Contains(c, "-p old down") {
		t.Fatalf("calls:\n%s\n%s", c, r.err)
	}
}

func TestDisableCascade(t *testing.T) {
	root := depRoot(t)
	cfg, _ := fakeCompose(t, root, "")
	r := stacks(t, cfg, "disable", "--no-down", "zauth")
	if r.code == 0 || !strings.Contains(r.err, "app needs zauth") {
		t.Fatalf("disable should refuse: %d %s", r.code, r.err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "zauth", "compose.yaml")); strings.Contains(string(b), "disabled") {
		t.Fatal("refused, but wrote anyway")
	}
	r = stacks(t, cfg, "--yes", "disable", "--no-down", "--cascade", "zauth")
	for _, s := range []string{"zauth", "app"} {
		b, _ := os.ReadFile(filepath.Join(root, s, "compose.yaml"))
		if !strings.Contains(string(b), "disabled: true") {
			t.Errorf("%s not disabled: %d %s", s, r.code, r.err)
		}
	}
}

func TestLintFix(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "app", "compose.yaml"), strings.Replace(cleanStack, "    labels:\n", "    labels:\n      homepage.group: Apps\n", 1))
	cfg, _ := fakeCompose(t, root, "")
	b, _ := os.ReadFile(cfg)
	writeFile(t, cfg, string(b)+"lint:\n  disable: [homepage]\n")
	r := stacks(t, cfg, "--yes", "lint", "--fix", "app")
	got, _ := os.ReadFile(filepath.Join(root, "app", "compose.yaml"))
	if r.code != 0 || string(got) != cleanStack {
		t.Fatalf("%d %s%s\n%s", r.code, r.out, r.err, got)
	}
	if r := stacks(t, cfg, "--yes", "lint", "--fix", "app"); !strings.Contains(r.out, "nothing to fix") {
		t.Fatalf("second pass:\n%s", r.out)
	}
}
