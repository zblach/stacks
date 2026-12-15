package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zblach/stacks/internal/ui"
)

func TestMain(m *testing.M) {
	ui.Interactive = func() bool { return false }
	// No real config, editor or compose leaks into a test.
	os.Setenv("STACKS_CONFIG", filepath.Join(os.TempDir(), "stacks-test-no-config.yaml"))
	os.Unsetenv("STACKS_ROOT")
	os.Unsetenv("STACKS_COMPOSE")
	os.Exit(m.Run())
}

func TestConfigPromptDoesNotNeedAnExistingConfig(t *testing.T) {
	root := NewRoot("test")
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"--config", filepath.Join(t.TempDir(), "missing.yaml"), "config", "prompt"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Integration choices:", "wud", "traefik", "security", "updates.source", "additionalProperties"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("prompt missing %q", want)
		}
	}
}

// fakeCompose writes a compose stand-in that logs each call (dir and args) to log
// and answers ps with psJSON. It returns the config file that points at it.
func fakeCompose(t *testing.T, root, psJSON string) (cfgFile, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "calls.log")
	script := filepath.Join(dir, "compose")
	body := `#!/bin/sh
echo "$(basename "$PWD") $*" >> ` + log + `
case "$1" in
  ps) cat <<'EOF'
` + psJSON + `
EOF
  ;;
  config) echo "app deadbeef" ;;
  ls) [ -n "$FAKE_COMPOSE_LS" ] && echo "$FAKE_COMPOSE_LS" ;;
  version) [ -n "$FAKE_COMPOSE_VERSION" ] && echo "$FAKE_COMPOSE_VERSION" ;;
esac
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	cfgFile = filepath.Join(dir, "config.yaml")
	cfg := "root: " + root + "\ncompose:\n  command: [" + script + "]\ntraefik:\n  require: []\n"
	if err := os.WriteFile(cfgFile, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	return cfgFile, log
}

func calls(t *testing.T, log string) string {
	b, _ := os.ReadFile(log)
	return string(b)
}

type run struct {
	out, err string
	code     int
}

func stacks(t *testing.T, cfg string, args ...string) run {
	t.Helper()
	root := NewRoot("test")
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(append([]string{"--config", cfg}, args...))
	err := root.ExecuteContext(context.Background())
	if err != nil && !Quiet(err) {
		errb.WriteString("stacks: " + err.Error() + "\n")
	}
	return run{out.String(), errb.String(), ExitCode(err)}
}

func writeFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

const cleanStack = `services:
  app:
    container_name: clean
    image: nginx:1.27.0
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    labels:
      wud.tag.include: ^\d+\.\d+\.\d+$$
      wud.watch: "true"
`

const badStack = `services:
  app:
    container_name: bad
    image: nginx:latest
`

func workspaceRoot(t *testing.T) string {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "clean", "compose.yaml"), cleanStack)
	writeFile(t, filepath.Join(root, "bad", "compose.yaml"), badStack)
	return root
}

func TestLintExitAndJSON(t *testing.T) {
	root := workspaceRoot(t)
	cfg, _ := fakeCompose(t, root, "")
	r := stacks(t, cfg, "lint", "clean")
	if r.code != 0 || !strings.Contains(r.out, "clean: 0 error(s)") {
		t.Errorf("clean: code %d\n%s%s", r.code, r.out, r.err)
	}
	r = stacks(t, cfg, "lint")
	if r.code != 1 || !strings.Contains(r.out, "ERROR bad/app") || !strings.Contains(r.out, "bad: ") {
		t.Errorf("all: code %d\n%s%s", r.code, r.out, r.err)
	}
	r = stacks(t, cfg, "lint", "--format", "json", "bad")
	var fs []map[string]any
	if err := json.Unmarshal([]byte(r.out), &fs); err != nil || len(fs) == 0 || r.code != 1 {
		t.Errorf("json: %v code %d\n%s", err, r.code, r.out)
	}
	r = stacks(t, cfg, "lint", "--only", "nope")
	if r.code == 0 || !strings.Contains(r.err, "unknown ruleset nope") {
		t.Errorf("--only nope: %d %s", r.code, r.err)
	}
	r = stacks(t, cfg, "lint", "clean/nope")
	if r.code == 0 || !strings.Contains(r.err, "has no service nope") {
		t.Errorf("bad service: %d %s", r.code, r.err)
	}
}

func TestUpGatesOnLint(t *testing.T) {
	root := workspaceRoot(t)
	cfg, log := fakeCompose(t, root, "")
	r := stacks(t, cfg, "up", "bad", "clean")
	if r.code != 1 {
		t.Errorf("code %d", r.code)
	}
	c := calls(t, log)
	if strings.Contains(c, "bad up") || !strings.Contains(c, "clean up -d") {
		t.Errorf("calls:\n%s\nstderr:\n%s", c, r.err)
	}
	if !strings.Contains(r.err, "summary:") || !strings.Contains(r.err, "bad: failed") {
		t.Errorf("no summary:\n%s", r.err)
	}
	stacks(t, cfg, "up", "--no-lint", "bad")
	if !strings.Contains(calls(t, log), "bad up -d") {
		t.Error("--no-lint didn't run up")
	}
}

func TestDownNeedsYesWithoutTTY(t *testing.T) {
	root := workspaceRoot(t)
	cfg, log := fakeCompose(t, root, "")
	if r := stacks(t, cfg, "down", "clean"); r.code == 0 || !strings.Contains(r.err, "--yes") {
		t.Errorf("down without tty: %d %s", r.code, r.err)
	}
	if strings.Contains(calls(t, log), "down") {
		t.Error("down ran without a yes")
	}
	stacks(t, cfg, "--yes", "down", "clean")
	if !strings.Contains(calls(t, log), "clean down") {
		t.Error("down --yes didn't run")
	}
}

func TestPickerNeedsTargetsWithoutTTY(t *testing.T) {
	root := workspaceRoot(t)
	cfg, _ := fakeCompose(t, root, "")
	if r := stacks(t, cfg, "pull"); r.code == 0 || !strings.Contains(r.err, "name the stacks, or 'all'") {
		t.Errorf("%d %s", r.code, r.err)
	}
}

func TestDisableEnableRoundTrip(t *testing.T) {
	root := workspaceRoot(t)
	running := `{"Service":"app","Name":"clean","State":"running","Status":"Up 2 hours","Labels":"com.docker.compose.config-hash=deadbeef"}`
	cfg, log := fakeCompose(t, root, running)
	file := filepath.Join(root, "clean", "compose.yaml")

	r := stacks(t, cfg, "disable", "clean")
	got, _ := os.ReadFile(file)
	if r.code != 0 || !strings.HasPrefix(string(got), "x-stacks:\n  disabled: true\n\n") {
		t.Fatalf("disable: %d %s\n%s", r.code, r.err, got)
	}
	// Running but disabled: no terminal, so it says what to run and runs nothing.
	if !strings.Contains(r.err, "stacks down clean") || strings.Contains(calls(t, log), "clean down") {
		t.Errorf("transition:\n%s\n%s", r.err, calls(t, log))
	}
	if r := stacks(t, cfg, "lint"); strings.Contains(r.out, "clean:") || !strings.Contains(r.err, "skipping disabled: clean") {
		t.Errorf("lint all should skip disabled:\n%s%s", r.out, r.err)
	}
	if r := stacks(t, cfg, "status", "clean"); !strings.Contains(r.out, "disabled") {
		t.Errorf("status should flag disabled-but-running:\n%s", r.out)
	}

	r = stacks(t, cfg, "enable", "--no-up", "clean")
	got, _ = os.ReadFile(file)
	if r.code != 0 || string(got) != cleanStack {
		t.Errorf("enable didn't restore the file byte for byte: %d %s\n%q", r.code, r.err, got)
	}

	stacks(t, cfg, "disable", "--down", "clean")
	if !strings.Contains(calls(t, log), "clean down") {
		t.Error("disable --down didn't take it down")
	}
}

func TestStatusDrift(t *testing.T) {
	root := workspaceRoot(t)
	ps := `{"Service":"app","Name":"clean","Image":"nginx:1.27.0","State":"running","Status":"Up 1 hour","Labels":"com.docker.compose.config-hash=stale","Publishers":[{"URL":"0.0.0.0","TargetPort":80,"PublishedPort":8080,"Protocol":"tcp"},{"URL":"::","TargetPort":80,"PublishedPort":8080,"Protocol":"tcp"}]}
{"Service":"gone","Name":"old","Image":"x","State":"exited","Status":"Exited (0)","Labels":""}`
	cfg, _ := fakeCompose(t, root, ps)
	r := stacks(t, cfg, "status", "clean", "bad")
	for _, want := range []string{"changed", "orphan", "8080->80/tcp", "partial (1/2 up)"} {
		if !strings.Contains(r.out+r.err, want) {
			t.Errorf("missing %q:\n%s%s", want, r.out, r.err)
		}
	}
	if strings.Count(r.out, "8080->80/tcp") != 2 { // once per stack: the fake answers ps the same everywhere
		t.Errorf("IPv4 and IPv6 bindings not collapsed:\n%s", r.out)
	}
}

func TestFmtCheck(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "lst", "compose.yaml"), "services:\n  app:\n    image: x:1.0.0\n    labels:\n      - b=2\n      - a=1\n")
	cfg, _ := fakeCompose(t, root, "")
	r := stacks(t, cfg, "fmt", "--check")
	if r.code != 1 || !strings.Contains(r.out, "+      a: \"1\"") {
		t.Errorf("fmt --check: %d\n%s%s", r.code, r.out, r.err)
	}
	stacks(t, cfg, "--yes", "fmt", "lst")
	if r := stacks(t, cfg, "fmt", "--check"); r.code != 0 || !strings.Contains(r.out, "already canonical") {
		t.Errorf("after fmt: %d\n%s%s", r.code, r.out, r.err)
	}
}

func TestNew(t *testing.T) {
	root := workspaceRoot(t)
	writeFile(t, filepath.Join(root, "routed", "compose.yaml"), `services:
  web:
    container_name: routed
    image: nginx:1.27.0
    networks: [default, proxy_net]
    labels:
      traefik.enable: "true"
      traefik.docker.network: proxy_net
      traefik.http.routers.routed-edge.rule: Host(`+"`routed.example.org`"+`)
      traefik.http.routers.routed-edge.entrypoints: websecure
      traefik.http.routers.routed-edge.service: routed-edge
      traefik.http.services.routed-edge.loadbalancer.server.port: "80"
      wud.watch: "true"
      wud.tag.include: ^1\.\d+\.\d+$$
networks:
  proxy_net: {external: true}
`)
	cfg, _ := fakeCompose(t, root, "")
	configData, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, append(configData, []byte("\nupdates:\n  source: wud\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := stacks(t, cfg, "new", "demo"); r.code == 0 || !strings.Contains(r.err, "--no-edit") {
		t.Errorf("no terminal for the editor should say so: %d %s", r.code, r.err)
	}
	src := filepath.Join(t.TempDir(), "upstream.yaml")
	writeFile(t, src, "```yaml\nversion: '3'\nservices:\n  app:\n    image: ghcr.io/me/app:2.1.0\n    ports: [\"8080:8080\"]\n    environment:\n      ADMIN_TOKEN: hunter2\n```\n")
	r := stacks(t, cfg, "new", "--no-edit", "--from", src, "app")
	if r.code != 0 {
		t.Fatalf("%d %s%s", r.code, r.out, r.err)
	}
	got, _ := os.ReadFile(filepath.Join(root, "app", "compose.yaml"))
	for _, want := range []string{"name: app", "container_name: app", "routers.app-edge.rule: Host(`app.example.org`)",
		"entrypoints: websecure", "traefik.docker.network: proxy_net", "wud.watch", "${ADMIN_TOKEN:?"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(string(got)+r.out+r.err, "hunter2") {
		t.Errorf("secret printed or left in the file:\n%s%s%s", got, r.out, r.err)
	}
	env, _ := os.ReadFile(filepath.Join(root, "app", ".env"))
	fi, _ := os.Stat(filepath.Join(root, "app", ".env"))
	if string(env) != "ADMIN_TOKEN='hunter2'\n" || fi.Mode().Perm() != 0o600 {
		t.Errorf(".env %q %v", env, fi.Mode())
	}
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".new-") {
			t.Errorf("scratch dir left behind: %s", e.Name())
		}
	}
	if r := stacks(t, cfg, "new", "--no-edit", "--from", src, "app"); r.code == 0 || !strings.Contains(r.err, "already exists") {
		t.Errorf("new over an existing stack: %d %s", r.code, r.err)
	}
}

func TestSettleFix(t *testing.T) {
	root := workspaceRoot(t)
	cfg, _ := fakeCompose(t, root, "")
	writeFile(t, filepath.Join(root, "raw", "compose.yaml"), "services:\n  app:\n    image: x:1.0.0\n    environment:\n      DB_PASSWORD: s3cret\n")
	writeFile(t, filepath.Join(root, "raw", ".env"), "OTHER=1\n")
	r := stacks(t, cfg, "--yes", "settle", "--fix", "raw")
	got, _ := os.ReadFile(filepath.Join(root, "raw", "compose.yaml"))
	env, _ := os.ReadFile(filepath.Join(root, "raw", ".env"))
	if !strings.Contains(string(got), "cap_drop") || string(env) != "OTHER=1\nDB_PASSWORD='s3cret'\n" || strings.Contains(r.out+r.err, "s3cret") {
		t.Errorf("%d\n%s\n%q\n%s%s", r.code, got, env, r.out, r.err)
	}
	if r := stacks(t, cfg, "--yes", "settle", "--fix", "raw"); !strings.Contains(r.out, "already in house style") {
		t.Errorf("second --fix should be a no-op:\n%s%s", r.out, r.err)
	}
}

func TestSettleOutsideGit(t *testing.T) {
	root := workspaceRoot(t)
	cfg, _ := fakeCompose(t, root, "")
	if r := stacks(t, cfg, "settle"); r.code == 0 || !strings.Contains(r.err, "name the stacks to settle") {
		t.Errorf("%d %s", r.code, r.err)
	}
	r := stacks(t, cfg, "settle", "clean")
	// Enabled but no containers: no terminal, so it says what to run.
	if r.code != 0 || !strings.Contains(r.err, "stacks up clean") {
		t.Errorf("%d\n%s%s", r.code, r.out, r.err)
	}
}

func TestRefs(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "auth", "compose.yaml"), `services:
  tinyauth:
    container_name: tinyauth
    image: x:1.0.0
    labels:
      traefik.enable: "true"
      traefik.http.middlewares.sso.forwardauth.address: http://tinyauth:3000/api/auth/traefik
`)
	writeFile(t, filepath.Join(root, "app", "compose.yaml"), `services:
  web:
    image: x:1.0.0
    environment:
      DB_URL: http://postgres:5432/db
    labels:
      traefik.enable: "true"
      traefik.http.routers.web.rule: Host(`+"`a.example.com`"+`)
      traefik.http.routers.web.middlewares: sso@docker
`)
	cfg, _ := fakeCompose(t, root, "")
	r := stacks(t, cfg, "refs", "sso")
	if !strings.Contains(r.out, "app/web") || !strings.Contains(r.out, "sso@docker") {
		t.Errorf("refs sso:\n%s%s", r.out, r.err)
	}
	r = stacks(t, cfg, "refs", "--dangling")
	if r.code != 1 || !strings.Contains(r.out, "postgres") || strings.Contains(r.out, "sso@docker") {
		t.Errorf("dangling:\n%s%s", r.out, r.err)
	}
	if strings.Contains(r.out, "5432/db") {
		t.Error("refs printed an env value")
	}
}

func TestMigrateConfig(t *testing.T) {
	root := workspaceRoot(t)
	cfg, _ := fakeCompose(t, root, "")
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	writeFile(t, filepath.Join(xdg, "stacks", "auth-middleware"), "tinyauth-bwalrus@docker\n")
	t.Setenv("STACKS_WUD_URL", "https://wud.example.com")
	r := stacks(t, cfg, "migrate-config")
	for _, want := range []string{"name: tinyauth-bwalrus@docker", "source: wud", "url: https://wud.example.com"} {
		if !strings.Contains(r.out, want) {
			t.Errorf("missing %q:\n%s%s", want, r.out, r.err)
		}
	}
}

func TestRulesTest(t *testing.T) {
	root := workspaceRoot(t)
	cfg, _ := fakeCompose(t, root, "")
	if r := stacks(t, cfg, "rules", "test"); r.code != 0 {
		t.Errorf("%s%s", r.out, r.err)
	}
	if r := stacks(t, cfg, "rules", "show", "ports/undeclared"); !strings.Contains(r.out, "x-stacks.ports") {
		t.Errorf("%s%s", r.out, r.err)
	}
}

func TestHostVersionFloor(t *testing.T) {
	root := workspaceRoot(t)
	cfg, _ := fakeCompose(t, root, "")
	t.Setenv("FAKE_COMPOSE_VERSION", "2.18.1")
	if r := stacks(t, cfg, "lint", "clean"); !strings.Contains(r.out, "WARN * compose/host-version compose 2.18.1 is older") {
		t.Errorf("old compose not flagged:\n%s", r.out)
	}
	t.Setenv("FAKE_COMPOSE_VERSION", "v5.8.1")
	if r := stacks(t, cfg, "lint", "clean"); strings.Contains(r.out, "host-version") {
		t.Errorf("current compose flagged:\n%s", r.out)
	}
}

func TestStyleWrite(t *testing.T) {
	root := workspaceRoot(t)
	writeFile(t, filepath.Join(root, "routed", "compose.yaml"), "services:\n  web:\n    image: nginx:1.27.0\n    labels:\n      traefik.enable: \"true\"\n      traefik.docker.network: edge\n      traefik.http.routers.routed-x.rule: Host(`routed.example.org`)\n      traefik.http.routers.routed-x.entrypoints: websecure\n")
	cfg, _ := fakeCompose(t, root, "")
	r := stacks(t, cfg, "style")
	if !strings.Contains(r.out, "{name}.example.org\tinferred") || !strings.Contains(r.out, "{name}-x\tinferred") {
		t.Errorf("%s%s", r.out, r.err)
	}
	if r := stacks(t, cfg, "style", "--write"); r.code != 0 {
		t.Fatalf("%s", r.err)
	}
	got, _ := os.ReadFile(cfg)
	if !strings.Contains(string(got), "compose:") || !strings.Contains(string(got), `host: '{name}.example.org'`) {
		t.Errorf("config:\n%s", got)
	}
	if r := stacks(t, cfg, "style"); !strings.Contains(r.out, "{name}.example.org\tconfig") {
		t.Errorf("after --write:\n%s", r.out)
	}
	if r := stacks(t, cfg, "style", "--write"); !strings.Contains(r.out, "nothing to pin") {
		t.Errorf("second --write: %s", r.out)
	}
}
