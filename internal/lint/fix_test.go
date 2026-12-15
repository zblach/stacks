package lint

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

// fixPass lints root with cfg and applies every fix, returning the changed files.
func fixPass(t *testing.T, root string, cfg *config.Config, opt Options) (map[string][]byte, map[string][]string) {
	t.Helper()
	w, err := workspace.Load(context.Background(), root, workspace.Options{Env: []string{"HOME=/home/test"}})
	if err != nil {
		t.Fatal(err)
	}
	set, err := LoadSet(nil)
	if err != nil {
		t.Fatal(err)
	}
	m := BuildModel(w, facts.Derive(w), cfg, facts.LoadHomepageConfig(cfg.Homepage.Config))
	files := map[string][]byte{}
	for _, st := range w.Stacks {
		b, err := os.ReadFile(st.File)
		if err != nil {
			t.Fatal(err)
		}
		files[st.Name] = b
	}
	changed, notes, errs := ApplyFixes(files, Fixables(Run(set, m, opt), nil))
	for _, e := range errs {
		t.Error(e)
	}
	for n, b := range changed {
		write(t, filepath.Join(root, n, "compose.yaml"), string(b))
	}
	return changed, notes
}

const authStack = `services:
  tinyauth:
    image: x:1.0.0
    labels:
      traefik.http.middlewares.tinyauth.forwardauth.address: http://tinyauth:3000/api/auth/traefik
      traefik.http.middlewares.tinyauth.forwardauth.authResponseHeaders: Remote-User
`

func TestAuthMissingFix(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "auth", "compose.yaml"), authStack)
	write(t, filepath.Join(root, "app", "compose.yaml"), `services:
  web:
    image: x:1.0.0
    labels:
      traefik.enable: "true"
      # the public one
      traefik.http.routers.web.rule: Host(`+"`a.x`"+`)
      traefik.http.routers.web.middlewares: headers@docker
  bare:
    image: x:1.0.0
    labels:
      - traefik.enable=true
      - traefik.http.routers.b.rule=Host(`+"`b.x`"+`)
`)
	cfg := &config.Config{Root: root}
	req := []config.Requirement{{Kind: "forwardAuth"}}
	cfg.Traefik.Require = &req
	cfg.Homepage.Config = filepath.Join(root, "nope")
	changed, notes := fixPass(t, root, cfg, Options{Only: []string{"traefik"}})
	got := string(changed["app"])
	for _, want := range []string{
		"      # the public one\n      traefik.http.routers.web.rule: Host(`a.x`)\n      traefik.http.routers.web.middlewares: tinyauth@docker,headers@docker\n",
		"      - traefik.http.routers.b.middlewares=tinyauth@docker\n      - traefik.http.routers.b.rule=Host(`b.x`)\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("want %q in\n%s", want, got)
		}
	}
	if len(notes["app"]) != 2 {
		t.Errorf("notes %v", notes)
	}
	// Second pass: fixed, so nothing fires and nothing changes.
	if again, _ := fixPass(t, root, cfg, Options{Only: []string{"traefik"}}); len(again) > 0 {
		t.Fatalf("second pass changed %v", again)
	}
	r := lint(t, root, []string{"traefik"}, req, "app")
	r.hasnt("ERROR", "app/web", "traefik/auth-missing")
	r.hasnt("ERROR", "app/bare", "traefik/auth-missing")
}

func TestAuthMissingFixSkipsAmbiguousKind(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "auth", "compose.yaml"), authStack+`      traefik.http.middlewares.other.forwardauth.address: http://o:1/
`)
	write(t, filepath.Join(root, "app", "compose.yaml"), "services:\n  bare:\n    image: x:1.0.0\n    labels:\n      traefik.enable: \"true\"\n      traefik.http.routers.b.rule: Host(`b.x`)\n")
	cfg := &config.Config{Root: root}
	req := []config.Requirement{{Kind: "forwardAuth"}}
	cfg.Traefik.Require = &req
	cfg.Homepage.Config = filepath.Join(root, "nope")
	if changed, _ := fixPass(t, root, cfg, Options{Only: []string{"traefik"}}); len(changed) > 0 {
		t.Fatalf("guessed between two forwardAuth middlewares:\n%s", changed["app"])
	}
}

func TestHomepageOrphanFix(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "app", "compose.yaml"), `services:
  web:
    image: x:1.0.0
    labels:
      # tile
      homepage.group: Apps
      homepage.name: Web
      wud.watch: "true" # keep
`)
	cfg := &config.Config{Root: root}
	cfg.Homepage.Config = filepath.Join(root, "nope")
	// Ruleset on: the leftovers are its labels, not orphans.
	if changed, _ := fixPass(t, root, cfg, Options{}); len(changed) > 0 {
		t.Fatalf("fixed with homepage enabled:\n%s", changed["app"])
	}
	changed, _ := fixPass(t, root, cfg, Options{Disable: []string{"homepage"}})
	want := "services:\n  web:\n    image: x:1.0.0\n    labels:\n      wud.watch: \"true\" # keep\n"
	if string(changed["app"]) != want {
		t.Fatalf("got\n%s", changed["app"])
	}
}

func TestDependsDisabled(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "auth", "compose.yaml"), "x-stacks:\n  disabled: true\n\n"+authStack)
	write(t, filepath.Join(root, "app", "compose.yaml"), "services:\n  web:\n    image: x:1.0.0\n    labels:\n      traefik.enable: \"true\"\n      traefik.http.routers.web.rule: Host(`a.x`)\n      traefik.http.routers.web.middlewares: tinyauth@docker\n")
	write(t, filepath.Join(root, "loop", "compose.yaml"), "x-stacks:\n  depends_on: [loop2]\nservices:\n  s:\n    image: x:1.0.0\n")
	write(t, filepath.Join(root, "loop2", "compose.yaml"), "x-stacks:\n  depends_on: [loop]\nservices:\n  s:\n    image: x:1.0.0\n")
	w, err := workspace.Load(context.Background(), root, workspace.Options{Env: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Root: root}
	cfg.Homepage.Config = filepath.Join(root, "nope")
	res, err := Check(w, cfg, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range res.Findings {
		if strings.HasPrefix(f.Rule, "x-stacks/depends") {
			got = append(got, f.String())
		}
	}
	joined := strings.Join(got, "\n")
	for _, want := range []string{
		"ERROR app x-stacks/depends-disabled needs auth, which is disabled (app/web middleware tinyauth@docker)",
		"ERROR * x-stacks/depends-cycle stacks depend on each other in a loop: loop -> loop2 -> loop",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("want %q in\n%s", want, joined)
		}
	}
}
