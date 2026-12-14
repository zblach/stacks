package lint

// Parity with tests/lint.bats: the same fixtures, the same rule IDs, the same
// verdicts. Deliberate changes from bash are marked CHANGED.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/zblach/stacks/internal/config"
	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/workspace"
)

// fixtureRoot copies tests/fixtures/root and adds the .env files bats' setup writes.
func fixtureRoot(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "root")
	if out, err := exec.Command("cp", "-r", filepath.Join("..", "..", "tests", "fixtures", "root"), root).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	write(t, filepath.Join(root, "webapp", ".env"), "POSTGRES_USER=u\n")
	write(t, filepath.Join(root, "homepage", ".env"), "HOMEPAGE_HOST=h.example.com\n")
	return root
}

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

type result struct {
	t     *testing.T
	lines []string
}

// lint runs the pipeline. require nil: auth checks off, as bash without
// STACKS_AUTH_MIDDLEWARE. targets are stack or stack/service filters.
func lint(t *testing.T, root string, only []string, require []config.Requirement, targets ...string) result {
	t.Helper()
	w, err := workspace.Load(context.Background(), root, workspace.Options{Env: []string{"HOME=/home/test"}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Root: root}
	req := require
	if req == nil {
		req = []config.Requirement{}
	}
	cfg.Traefik.Require = &req
	cfg.Homepage.Config = filepath.Join(root, "homepage", "config")
	set, err := LoadSet(nil)
	if err != nil {
		t.Fatal(err)
	}
	f := facts.Derive(w)
	m := BuildModel(w, f, cfg, facts.LoadHomepageConfig(cfg.Homepage.Config))
	all := Run(set, m, Options{Only: only})
	for _, st := range w.Stacks {
		all = append(all, st.Diagnostics...)
	}
	Sort(all)
	var lines []string
	for _, x := range all {
		if !matchTarget(x, targets) {
			continue
		}
		lines = append(lines, x.String())
	}
	return result{t, lines}
}

func matchTarget(f Finding, targets []string) bool {
	if len(targets) == 0 {
		return true
	}
	for _, tg := range targets {
		stack, svc, hasSvc := strings.Cut(tg, "/")
		if f.Stack == stack && (!hasSvc || f.Service == svc) {
			return true
		}
	}
	return false
}

func (r result) find(level, loc, rule, content string) bool {
	re := regexp.MustCompile("^" + level + " " + regexp.QuoteMeta(loc) + "(:[0-9]+)? " + regexp.QuoteMeta(rule) + "( |$)")
	for _, l := range r.lines {
		if re.MatchString(l) && strings.Contains(l, content) {
			return true
		}
	}
	return false
}

func (r result) has(level, loc, rule, content string) {
	r.t.Helper()
	if !r.find(level, loc, rule, content) {
		r.t.Errorf("missing: %s %s %s %q\n%s", level, loc, rule, content, strings.Join(r.lines, "\n"))
	}
}

func (r result) hasnt(level, loc, rule string) {
	r.t.Helper()
	if r.find(level, loc, rule, "") {
		r.t.Errorf("unexpected: %s %s %s\n%s", level, loc, rule, strings.Join(r.lines, "\n"))
	}
}

func (r result) ids(ids ...string) {
	r.t.Helper()
	joined := strings.Join(r.lines, "\n")
	for _, id := range ids {
		if !strings.Contains(joined, " "+id+" ") {
			r.t.Errorf("missing finding: %s\n%s", id, joined)
		}
	}
}

func (r result) contains(s string) bool { return strings.Contains(strings.Join(r.lines, "\n"), s) }

const anyLevel = "[A-Z]+"

func TestParseErrorReported(t *testing.T) {
	r := lint(t, fixtureRoot(t), nil, nil, "invalid", "webapp")
	r.has("ERROR", "invalid", "yaml/parse", "")
}

func TestGoodStacksClean(t *testing.T) {
	r := lint(t, fixtureRoot(t), []string{"wud", "traefik", "homepage"}, nil, "webapp", "homepage")
	for _, l := range r.lines {
		if strings.HasPrefix(l, "ERROR") || strings.HasPrefix(l, "WARN") {
			t.Errorf("not clean: %s", l)
		}
	}
}

func TestWudRuleset(t *testing.T) {
	root := fixtureRoot(t)
	lint(t, root, []string{"wud"}, nil, "broken").ids("wud/watch", "wud/tag-latest", "wud/tag-include-missing",
		"wud/digest-missing", "wud/tag-include", "wud/tag-include-unanchored")
	r := lint(t, root, []string{"wud"}, nil, "broken/digested")
	r.has("INFO", "broken/digested", "wud/tag-include-missing", "")
	r.hasnt("WARN", "broken/digested", "wud/tag-include-missing")
	r = lint(t, root, []string{"wud"}, nil, "broken/routed", "broken/badregex")
	r.hasnt(anyLevel, "broken/routed", "wud/tag-include")
	r.has(anyLevel, "broken/badregex", "wud/tag-include", "")
}

func TestWudRulesetActivation(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "app", "compose.yaml"), "services:\n  app:\n    image: nginx:1.27.0\n")
	r := lint(t, root, nil, nil)
	if strings.Contains(strings.Join(r.lines, "\n"), "wud/") {
		t.Fatalf("WUD findings without WUD selection or labels:\n%s", strings.Join(r.lines, "\n"))
	}

	write(t, filepath.Join(root, "app", "compose.yaml"), "services:\n  app:\n    image: nginx:1.27.0\n    labels:\n      wud.watch: \"true\"\n")
	r = lint(t, root, nil, nil)
	r.has("WARN", "app/app", "wud/tag-include-missing", "")

	cfg := &config.Config{}
	cfg.Updates.Source = "wud"
	w, err := workspace.Load(context.Background(), root, workspace.Options{Env: []string{"HOME=/home/test"}})
	if err != nil {
		t.Fatal(err)
	}
	if !detectedIntegrations(w, facts.Derive(w), cfg, &facts.HomepageConfig{})["wud"] {
		t.Fatal("selected WUD source did not activate its ruleset")
	}
}

func TestDisabledIntegrationDoesNotInvalidateItsSettings(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "app", "compose.yaml"), `services:
  app:
    image: nginx:1.27.0
    labels:
      traefik.enable: "true"
    x-stacks:
      auth:
        exempt: native auth
`)
	w, err := workspace.Load(context.Background(), root, workspace.Options{Env: []string{"HOME=/home/test"}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	disabled := false
	cfg.Traefik.Enabled = &disabled
	res, err := Check(w, cfg, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range res.Findings {
		if strings.HasPrefix(f.Rule, "traefik/") || f.Rule == "x-stacks/unknown-key" {
			t.Errorf("disabled provider produced finding: %+v", f)
		}
	}
}

func TestTraefikRuleset(t *testing.T) {
	root := fixtureRoot(t)
	// CHANGED: traefik/published-port is replaced by ports/undeclared (any service).
	lint(t, root, nil, nil, "broken").ids("traefik/router-missing", "traefik/router-rule",
		"traefik/entrypoints", "traefik/service-port", "traefik/network-not-attached", "traefik/no-docker-network",
		"traefik/router-service-names", "traefik/exposed-unrouted", "ports/undeclared", "traefik/no-middleware",
		"traefik/auth-header-trust", "traefik/forwardauth-headers", "traefik/exempt-unbacked")
}

func TestIgnores(t *testing.T) {
	root := fixtureRoot(t)
	r := lint(t, root, nil, nil, "broken/ignored")
	// The fixture ignores traefik/published-port, which no longer exists: unknown now.
	r.has("WARN", "broken/ignored", "lint/ignore-unknown", "traefik/published-port")
	r.has("WARN", "broken/ignored", "lint/ignore-unknown", "nosuch/rule")
	r = lint(t, root, []string{"traefik"}, nil, "broken/routed")
	if r.contains("lint/ignored") {
		t.Error("lint/ignored without an ignore")
	}

	write(t, filepath.Join(root, "quiet", "compose.yaml"), `x-stacks:
  lint:
    ignore: ports/undeclared
services:
  a:
    image: nginx:1.27.0
    ports: ["8080:80"]
`)
	r = lint(t, root, nil, nil, "quiet")
	r.hasnt("ERROR", "quiet/a", "ports/undeclared")
	r.has("INFO", "quiet/a", "lint/ignored", "ports/undeclared")
}

func TestPortsDeclared(t *testing.T) {
	root := fixtureRoot(t)
	write(t, filepath.Join(root, "qbit", "compose.yaml"), `services:
  qbit:
    image: x:1.0.0
    ports: ["6881:6881/udp", "8080:8080"]
    x-stacks:
      ports:
        "6881": bittorrent peers
`)
	r := lint(t, root, nil, nil, "qbit")
	r.has("ERROR", "qbit/qbit", "ports/undeclared", "8080")
	if r.contains("6881 ") && r.find("ERROR", "qbit/qbit", "ports/undeclared", "6881") {
		t.Error("declared port flagged")
	}
}

func TestTraefikAuth(t *testing.T) {
	root := fixtureRoot(t)
	r := lint(t, root, []string{"traefik"}, nil, "broken/fwdignored")
	r.has("ERROR", "broken/fwdignored", "traefik/auth-header-trust", "") // cannot be ignored

	sso := []config.Requirement{{Name: "sso@docker"}}
	r = lint(t, root, []string{"traefik"}, sso, "broken/ungated", "broken/gated", "broken/exempt", "broken/fwdgated")
	r.has("ERROR", "broken/ungated", "traefik/auth-missing", "router ungated lacks sso@docker")
	r.hasnt("ERROR", "broken/gated", "traefik/auth-missing")
	r.hasnt("ERROR", "broken/exempt", "traefik/auth-missing")
	r.hasnt("ERROR", "broken/fwdgated", "traefik/auth-missing")
	r.hasnt("ERROR", "broken/fwdgated", "traefik/auth-header-trust")

	r = lint(t, root, []string{"traefik"}, nil, "broken/ungated")
	if r.contains("auth-missing") {
		t.Error("auth-missing with no requirement")
	}

	r = lint(t, root, []string{"traefik"}, sso, "broken/fwdproxy")
	r.has("ERROR", "broken/fwdproxy", "traefik/auth-header-trust", "reaches it without sso@docker")
	r.hasnt("ERROR", "broken/fwdproxy", "traefik/auth-missing")
	r = lint(t, root, []string{"traefik"}, nil, "broken/fwdproxy")
	r.has("ERROR", "broken/fwdproxy", "traefik/auth-header-trust", "without an auth middleware")

	r = lint(t, root, []string{"traefik"}, nil, "broken/fwdauth", "broken/fwdauthok")
	r.has("WARN", "broken/fwdauth", "traefik/forwardauth-headers", "sso sets no authResponseHeaders")
	r.hasnt("WARN", "broken/fwdauthok", "traefik/forwardauth-headers")

	r = lint(t, root, []string{"traefik"}, nil, "broken/exempt", "broken/exemptoidc", "broken/exemptnative")
	r.has("WARN", "broken/exempt", "traefik/exempt-unbacked", "")
	r.hasnt("WARN", "broken/exemptoidc", "traefik/exempt-unbacked")
	r.hasnt("WARN", "broken/exemptnative", "traefik/exempt-unbacked")
}

// New in 0.2: requirement by kind, satisfied through a chain.
func TestRequireKindThroughChain(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "auth", "compose.yaml"), `services:
  sso:
    image: x:1.0.0
    labels:
      - traefik.http.middlewares.sso.forwardauth.address=http://sso:3000/auth
      - traefik.http.middlewares.sso.forwardauth.authResponseHeaders=Remote-User
      - traefik.http.middlewares.secure.chain.middlewares=sso
`)
	write(t, filepath.Join(root, "app", "compose.yaml"), `services:
  viachain:
    image: x:1.0.0
    labels:
      - traefik.enable=true
      - traefik.http.routers.a.rule=Host(`+"`a.x`"+`)
      - traefik.http.routers.a.middlewares=secure@docker
  bare:
    image: x:1.0.0
    labels:
      - traefik.enable=true
      - traefik.http.routers.b.rule=Host(`+"`b.x`"+`)
  bypass:
    image: x:1.0.0
    x-stacks:
      routers:
        c-opds:
          auth: {native: OPDS basic auth}
    labels:
      - traefik.enable=true
      - traefik.http.routers.c.rule=Host(`+"`c.x`"+`)
      - traefik.http.routers.c.middlewares=sso
      - traefik.http.routers.c-opds.rule=Host(`+"`c.x`"+`) && PathPrefix(`+"`/opds`"+`)
`)
	kind := []config.Requirement{{Kind: "forwardAuth"}}
	r := lint(t, root, []string{"traefik"}, kind, "app")
	r.hasnt("ERROR", "app/viachain", "traefik/auth-missing")
	r.has("ERROR", "app/bare", "traefik/auth-missing", "router b lacks any forwardAuth middleware")
	r.hasnt("ERROR", "app/bypass", "traefik/auth-missing")

	// No forwardAuth anywhere: the requirement can't be met, auth checks are off.
	r = lint(t, root, []string{"traefik"}, []config.Requirement{{Kind: "basicAuth"}})
	r.has("INFO", "*", "lint/require-unmet", "basicAuth")
	if r.contains("auth-missing") {
		t.Error("auth-missing with an unmet requirement")
	}
}

func TestHomepageRuleset(t *testing.T) {
	root := fixtureRoot(t)
	lint(t, root, []string{"homepage"}, nil, "broken").ids("homepage/required", "homepage/server-missing",
		"homepage/no-container", "homepage/container", "homepage/server-unknown", "homepage/group-unknown",
		"homepage/href-host", "homepage/no-entry")
	r := lint(t, root, []string{"homepage"}, nil, "broken", "webapp", "homepage")
	r.has("WARN", "broken/smpublic", "homepage/sitemonitor-external", "probes the public host sp.example.com; use http://sp:8080")
	// CHANGED: hosts are compared and shown lowercased.
	r.has("WARN", "broken/smnoport", "homepage/sitemonitor-external", "use http://sn")
	r.hasnt(anyLevel, "broken/sminternal", "homepage/sitemonitor-external")
	r.hasnt(anyLevel, "broken/hrefmm", "homepage/sitemonitor-external")
	r.hasnt(anyLevel, "broken/smcanary", "homepage/sitemonitor-external")
	r.hasnt(anyLevel, "webapp/app", "homepage/sitemonitor-external")

	if err := os.RemoveAll(filepath.Join(root, "homepage", "config")); err != nil {
		t.Fatal(err)
	}
	r = lint(t, root, []string{"homepage"}, nil, "broken/routed")
	if !r.contains("homepage/config-unavailable") || r.contains("homepage/server-unknown") {
		t.Errorf("config-unavailable:\n%s", strings.Join(r.lines, "\n"))
	}
}

func TestSecurityRuleset(t *testing.T) {
	root := fixtureRoot(t)
	r := lint(t, root, []string{"security"}, nil, "insecure")
	r.ids("security/privileged", "security/host-namespace", "security/no-cap-drop", "security/no-new-privileges",
		"security/image-unpinned", "security/image-floating", "security/broad-mount", "security/env-unguarded",
		"security/secret-literal")
	r.has("WARN", "insecure/unguarded", "security/env-unguarded", "")
	r.has("WARN", "insecure/unguardedmap", "security/env-unguarded", "")
	r.hasnt(anyLevel, "insecure/hardened", "security/env-unguarded")
	// CHANGED: one finding per key, each at its own line.
	r.has("ERROR", "insecure/literals", "security/secret-literal", "DB_PASSWORD")
	r.has("ERROR", "insecure/literals", "security/secret-literal", "API_KEY")
	r.has("ERROR", "insecure/literalmap", "security/secret-literal", "ADMIN_TOKEN")
	r.has("WARN", "insecure/literals", "security/secret-literal", "SSH_PUBLIC_KEY")
	for _, bad := range []string{"for APP_SECRET", "ADMIN_PASSWORD_FILE", "NODE_ENV", "EMPTY_PASSWORD"} {
		if r.contains(bad) {
			t.Errorf("secret-literal flagged %s", bad)
		}
	}
	r = lint(t, root, []string{"security"}, nil, "webapp", "homepage")
	r.hasnt(anyLevel, "webapp/app", "security/no-cap-drop")
	r.has("WARN", "webapp/postgres", "security/no-cap-drop", "")
	if r.contains("security/env-unguarded") || r.contains("security/secret-literal") {
		t.Errorf("clean stacks flagged:\n%s", strings.Join(r.lines, "\n"))
	}
}

func TestSocketProxyRuleset(t *testing.T) {
	root := fixtureRoot(t)
	r := lint(t, root, []string{"socket-proxy"}, nil, "insecure")
	r.ids("socket-proxy/flags", "socket-proxy/network", "socket-proxy/direct")
	r.has("ERROR", "insecure/direct", "socket-proxy/direct", "")
	r.has("ERROR", "insecure/directlong", "socket-proxy/direct", "")
	r.hasnt(anyLevel, "insecure/hardened", "socket-proxy/direct")
	r.hasnt(anyLevel, "insecure/proxy", "socket-proxy/direct")
	r.has("ERROR", "insecure/proxy", "socket-proxy/flags", "enables POST,EXEC")
	r.has("ERROR", "insecure/proxymap", "socket-proxy/flags", "enables VOLUMES")
	r.hasnt(anyLevel, "insecure/hardened", "socket-proxy/flags")
	r.hasnt(anyLevel, "insecure/proxymap", "socket-proxy/network")
}

func TestOrderingBySeverity(t *testing.T) {
	r := lint(t, fixtureRoot(t), nil, nil, "broken")
	rank := map[string]int{"ERROR": 0, "WARN": 1, "INFO": 2}
	last := 0
	for _, l := range r.lines {
		lv := rank[strings.Fields(l)[0]]
		if lv < last {
			t.Fatalf("out of order at %q", l)
		}
		last = lv
	}
}

func TestSecretsNeverPrinted(t *testing.T) {
	r := lint(t, fixtureRoot(t), nil, nil)
	for _, s := range []string{"hunter2", "abc123"} {
		if r.contains(s) {
			t.Errorf("printed %s", s)
		}
	}
}

// NEW: x-stacks keys nothing owns are errors, and can't be ignored away.
func TestXStacksUnknownKey(t *testing.T) {
	root := fixtureRoot(t)
	write(t, filepath.Join(root, "typo", "compose.yaml"), `x-stacks:
  disabledd: true
  lint:
    ignore: [x-stacks/unknown-key]
services:
  app:
    image: x:1.0.0
    x-stacks:
      port: {"80": oops}
      ports: {"6881": peers}
      auth: {exempt: native app}
`)
	r := lint(t, root, nil, nil, "typo")
	r.has("ERROR", "typo", "x-stacks/unknown-key", "disabledd")
	r.has("WARN", "typo", "lint/ignore-unknown", "can't be ignored")
	r.has("ERROR", "typo/app", "x-stacks/unknown-key", "port (known:")
	if r.find("ERROR", "typo/app", "x-stacks/unknown-key", "key ports") || r.find("ERROR", "typo/app", "x-stacks/unknown-key", "key auth") {
		t.Errorf("owned key flagged\n%s", strings.Join(r.lines, "\n"))
	}
}

// New in 0.2.1: a stack that fails to load contributes no facts, so references
// into it would all look dangling. Those checks stand down and say why, once.
func TestUnloadedStackSilencesReferences(t *testing.T) {
	root := t.TempDir()
	app := `services:
  app:
    image: nginx:1.27.0
    labels:
      traefik.enable: "true"
      traefik.http.routers.app.rule: Host(` + "`app.example.com`" + `)
      traefik.http.routers.app.middlewares: sso@docker
`
	write(t, filepath.Join(root, "app", "compose.yaml"), app)
	write(t, filepath.Join(root, "auth", "compose.yaml"), "services:\n  sso:\n    image: x:1.0.0\n    environment:\n      A: 1\n      A: 2\n")

	r := lint(t, root, []string{"workspace", "traefik"}, nil)
	r.hasnt("ERROR", "app/app", "traefik/middleware-undefined")
	r.has("WARN", "*", "workspace/unloaded", "stack auth failed to load")

	// Control: auth loads but defines nothing, so the reference really dangles.
	write(t, filepath.Join(root, "auth", "compose.yaml"), "services:\n  sso:\n    image: x:1.0.0\n")
	r = lint(t, root, []string{"workspace", "traefik"}, nil)
	r.has("ERROR", "app/app", "traefik/middleware-undefined", "sso@docker")
	r.hasnt("WARN", "*", "workspace/unloaded")
}

// New in 0.2.1: extra routers may share a service; only a service with no
// same-named router is flagged.
func TestRouterServiceNamesAllowsExtraRouters(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "auth", "compose.yaml"), `services:
  app:
    image: nginx:1.27.0
    labels:
      traefik.enable: "true"
      traefik.http.routers.app.rule: Host(`+"`a.example.com`"+`)
      traefik.http.routers.app.service: app
      traefik.http.routers.app-root.rule: Host(`+"`a.example.com`"+`) && Path(`+"`/`"+`)
      traefik.http.routers.app-root.service: app
      traefik.http.services.app.loadbalancer.server.port: "80"
  odd:
    image: nginx:1.27.0
    labels:
      traefik.enable: "true"
      traefik.http.routers.front.rule: Host(`+"`o.example.com`"+`)
      traefik.http.routers.front.service: back
      traefik.http.services.back.loadbalancer.server.port: "80"
`)
	r := lint(t, root, []string{"traefik"}, nil)
	r.hasnt("WARN", "auth/app", "traefik/router-service-names")
	r.has("WARN", "auth/odd", "traefik/router-service-names", "service back has no router of the same name")
}
