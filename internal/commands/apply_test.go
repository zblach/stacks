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

func TestUpAndDownFollowDependencies(t *testing.T) {
	root := depRoot(t)
	cfg, log := fakeCompose(t, root, "")
	if r := stacks(t, cfg, "up", "all"); r.code != 0 {
		t.Fatalf("up: %d %s", r.code, r.err)
	}
	c := calls(t, log)
	i, j := strings.Index(c, "zauth up -d --wait"), strings.Index(c, "app up -d")
	if i < 0 || j < 0 || i > j {
		t.Fatalf("up order:\n%s", c)
	}
	stacks(t, cfg, "--yes", "down", "all")
	c = calls(t, log)
	i, j = strings.Index(c, "zauth down"), strings.Index(c, "app down")
	if i < 0 || j < 0 || j > i {
		t.Fatalf("down order (dependents first):\n%s", c)
	}
}

func TestUpRefusesFeaturesTheHostComposeLacks(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "clean", "compose.yaml"), strings.Replace(cleanStack, "    labels:\n",
		"    healthcheck:\n      test: [CMD, \"true\"]\n      start_interval: 2s\n    labels:\n", 1))
	cfg, log := fakeCompose(t, root, "")
	t.Setenv("FAKE_COMPOSE_VERSION", "2.18.1")
	r := stacks(t, cfg, "up", "clean")
	if r.code == 0 || strings.Contains(calls(t, log), "clean up") {
		t.Fatalf("up ran on a file the host compose refuses: %d\n%s", r.code, calls(t, log))
	}
	if !strings.Contains(r.err, "compose/host-unsupported healthcheck.start_interval needs compose 2.20.2") || !strings.Contains(r.err, "compose: ") {
		t.Fatalf("stderr:\n%s", r.err)
	}
	t.Setenv("FAKE_COMPOSE_VERSION", "5.8.1")
	if r := stacks(t, cfg, "up", "clean"); r.code != 0 {
		t.Fatalf("new compose: %d %s", r.code, r.err)
	}
}

// fakeDocker puts a docker stand-in on PATH that answers ps and volume ls.
func fakeDocker(t *testing.T, ps, volumes string) {
	t.Helper()
	dir := t.TempDir()
	body := "#!/bin/sh\ncase \"$1\" in\n  ps) cat <<'EOF'\n" + ps + "\nEOF\n  ;;\n  volume) cat <<'EOF'\n" + volumes + "\nEOF\n  ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

func TestUpCatchesRenamedProject(t *testing.T) {
	root := t.TempDir()
	stack := "name: books\n" + strings.Replace(cleanStack, "    labels:\n", "    volumes: [data:/data]\n    labels:\n", 1) + "\nvolumes:\n  data:\n"
	writeFile(t, filepath.Join(root, "books", "compose.yaml"), stack)
	cfg, log := fakeCompose(t, root, "")
	fakeDocker(t,
		`{"Names":"clean","State":"running","Labels":"com.docker.compose.project=book_orbit,com.docker.compose.service=app"}`,
		`{"Name":"book_orbit_data","Labels":"com.docker.compose.project=book_orbit,com.docker.compose.volume=data"}`)
	r := stacks(t, cfg, "up", "books")
	if r.code == 0 || strings.Contains(calls(t, log), "books up") {
		t.Fatalf("up ran into the old project: %d\n%s", r.code, calls(t, log))
	}
	for _, want := range []string{"compose/project-renamed project is now books, but clean (project book_orbit, running)", "volume data would start empty as books_data; its data is in book_orbit_data", "stacks adopt books"} {
		if !strings.Contains(r.err, want) {
			t.Fatalf("want %q in\n%s", want, r.err)
		}
	}
	r = stacks(t, cfg, "--yes", "adopt", "books")
	got, _ := os.ReadFile(filepath.Join(root, "books", "compose.yaml"))
	if r.code != 0 || !strings.HasSuffix(string(got), "volumes:\n  data:\n    name: book_orbit_data\n") || !strings.Contains(calls(t, log), "-p book_orbit down") || strings.Contains(calls(t, log), "-v") {
		t.Fatalf("adopt: %d %s\n%s\n%s", r.code, r.err, got, calls(t, log))
	}
}
