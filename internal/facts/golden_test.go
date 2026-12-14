package facts_test

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/workspace"
)

var update = flag.Bool("update", false, "rewrite golden files")

// fixtureEnv lets the fixtures' required variables resolve, so most stacks load in
// full and the golden file shows resolved facts, not the partial fallback.
var fixtureEnv = []string{
	"HOME=/home/test", "HOMEPAGE_HOST=home.example.com",
	"APP_SECRET=s", "OK=1", "GOOD=1", "POSTGRES_USER=app",
}

func dump(t *testing.T, root string, env []string) []byte {
	t.Helper()
	w, err := workspace.Load(context.Background(), root, workspace.Options{Env: env})
	if err != nil {
		t.Fatal(err)
	}
	out, err := json.MarshalIndent(struct {
		Stacks []*workspace.Stack `json:"stacks"`
		Facts  *facts.Facts       `json:"facts"`
	}{w.Stacks, facts.Derive(w)}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	// Machine-independent paths.
	return bytes.ReplaceAll(out, []byte(w.Root), []byte("$ROOT"))
}

func TestGoldenFixtures(t *testing.T) {
	got := dump(t, filepath.Join("..", "..", "tests", "fixtures", "root"), fixtureEnv)
	golden := filepath.Join("testdata", "fixtures.golden.json")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, append(got, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (run go test ./internal/facts -update)", err)
	}
	if !bytes.Equal(bytes.TrimSpace(want), bytes.TrimSpace(got)) {
		t.Errorf("facts differ from %s; run go test ./internal/facts -update and review the diff", golden)
	}
}

// TestRealStacks loads a real stacks root, such as a checkout of your apps repo:
//
//	STACKS_REAL_ROOT=~/custom_apps go test ./internal/facts -run RealStacks -v
//
// Real stacks hold hostnames and settings that don't belong in a public repo, so
// nothing is written; it fails on any loader ERROR other than compose/resolve
// (missing .env values are expected in a copy) and logs a summary.
func TestRealStacks(t *testing.T) {
	root := os.Getenv("STACKS_REAL_ROOT")
	if root == "" {
		t.Skip("STACKS_REAL_ROOT not set")
	}
	w, err := workspace.Load(context.Background(), root, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	f := facts.Derive(w)
	for _, s := range w.Stacks {
		for _, d := range s.Diagnostics {
			if d.Level == workspace.Error && d.Rule != "compose/resolve" {
				t.Errorf("%s", d)
			} else {
				t.Logf("%s", d)
			}
		}
	}
	var routers, mws int
	for _, s := range f.Services {
		if s.Traefik != nil {
			routers += len(s.Traefik.Routers)
		}
	}
	mws = len(f.Middlewares)
	t.Logf("%d stacks, %d services, %d routers, %d middlewares defined", len(w.Stacks), len(f.Services), routers, mws)
	for _, s := range f.Services {
		if s.Traefik == nil {
			continue
		}
		for _, r := range s.Traefik.Routers {
			var chain []string
			for _, ref := range f.Expand(r.Middlewares) {
				chain = append(chain, ref.String())
			}
			t.Logf("  %s/%s router %s hosts=%v middlewares=[%s]", s.Stack, s.Name, r.Name, r.Hosts, strings.Join(chain, " "))
		}
	}
}
