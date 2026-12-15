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

func TestApplyAndDownFollowDependencies(t *testing.T) {
	root := depRoot(t)
	cfg, log := fakeCompose(t, root, "")
	if r := stacks(t, cfg, "--yes", "apply", "all"); r.code != 0 {
		t.Fatalf("apply: %d %s", r.code, r.err)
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

func TestApplyRefusesFeaturesTheHostComposeLacks(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "clean", "compose.yaml"), strings.Replace(cleanStack, "    labels:\n",
		"    healthcheck:\n      test: [CMD, \"true\"]\n      start_interval: 2s\n    labels:\n", 1))
	cfg, log := fakeCompose(t, root, "")
	t.Setenv("FAKE_COMPOSE_VERSION", "2.18.1")
	r := stacks(t, cfg, "--yes", "apply", "clean")
	if r.code == 0 || strings.Contains(calls(t, log), "clean up") {
		t.Fatalf("up ran on a file the host compose refuses: %d\n%s", r.code, calls(t, log))
	}
	if !strings.Contains(r.err, "compose/host-unsupported healthcheck.start_interval needs compose 2.20.2") || !strings.Contains(r.err, "compose: ") {
		t.Fatalf("stderr:\n%s", r.err)
	}
	t.Setenv("FAKE_COMPOSE_VERSION", "5.8.1")
	if r := stacks(t, cfg, "--yes", "apply", "clean"); r.code != 0 {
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

func TestApplyTakesOverRenamedProject(t *testing.T) {
	root := t.TempDir()
	stack := "name: books\n" + strings.Replace(cleanStack, "    labels:\n", "    volumes: [data:/data]\n    labels:\n", 1) + "\nvolumes:\n  data:\n"
	writeFile(t, filepath.Join(root, "books", "compose.yaml"), stack)
	cfg, log := fakeCompose(t, root, "")
	fakeDocker(t,
		`{"Names":"clean","State":"running","Labels":"com.docker.compose.project=book_orbit,com.docker.compose.service=app"}`,
		`{"Name":"book_orbit_data","Labels":"com.docker.compose.project=book_orbit,com.docker.compose.volume=data"}`)
	// No terminal and no --yes: the plan names the takeover, nothing runs.
	r := stacks(t, cfg, "apply", "books")
	if r.code == 0 || strings.Contains(calls(t, log), "books up") || strings.Contains(calls(t, log), "down") {
		t.Fatalf("apply ran without a yes: %d\n%s", r.code, calls(t, log))
	}
	for _, want := range []string{"compose/project-renamed project is now books, but clean (project book_orbit, running)",
		"volume data would start empty as books_data; its data is in book_orbit_data", "first: down project book_orbit, volumes kept"} {
		if !strings.Contains(r.out+r.err, want) {
			t.Fatalf("want %q in\n%s%s", want, r.out, r.err)
		}
	}
	r = stacks(t, cfg, "--yes", "apply", "books")
	got, _ := os.ReadFile(filepath.Join(root, "books", "compose.yaml"))
	c := calls(t, log)
	if r.code != 0 || !strings.HasSuffix(string(got), "volumes:\n  data:\n    name: book_orbit_data\n") || strings.Contains(c, "-v") {
		t.Fatalf("takeover: %d %s\n%s\n%s", r.code, r.err, got, c)
	}
	if i, j := strings.Index(c, "-p book_orbit down"), strings.Index(c, "books up -d"); i < 0 || j < 0 || i > j {
		t.Fatalf("want the old project down before up:\n%s", c)
	}
}

func TestWudRetireMovesPolicy(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "app", "compose.yaml")
	writeFile(t, file, `services:
  web:
    container_name: web
    image: nginx:1.27.0
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    labels:
      wud.tag.exclude: rc
      wud.tag.include: ^1\.27\.\d+$$
      wud.watch: "true"
  db:
    container_name: db
    image: postgres:16.4
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    labels:
      wud.tag.include: ^\d+\.\d+$$
      wud.watch: "false"
  pg:
    container_name: pg
    image: postgres:pg18
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    labels:
      wud.watch: "true"
      wud.watch.digest: "true"
`)
	cfg, _ := fakeCompose(t, root, "")
	b, _ := os.ReadFile(cfg)
	writeFile(t, cfg, string(b)+"lint:\n  disable: [wud]\n")
	r := stacks(t, cfg, "--yes", "lint", "--fix", "--dirty", "app")
	got, _ := os.ReadFile(file)
	want := `services:
  web:
    container_name: web
    image: nginx:1.27.0
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    x-stacks:
      update:
        exclude: rc
        tag: ^1\.27\.\d+$$

  db:
    container_name: db
    image: postgres:16.4
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    x-stacks:
      update:
        skip: opted out of update checks (was wud.watch=false)

  pg:
    container_name: pg
    image: postgres:pg18
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    x-stacks:
      update:
        skip: floating tag, follows its digest (apply --pull) (was wud.watch.digest=true)
`
	if string(got) != want {
		t.Fatalf("%d %s%s\ngot:\n%s", r.code, r.out, r.err, got)
	}
	if r := stacks(t, cfg, "--yes", "lint", "--fix", "--dirty", "app"); !strings.Contains(r.out, "nothing to fix") {
		t.Fatalf("second pass:\n%s%s", r.out, r.err)
	}
}
