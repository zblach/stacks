package deps

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/workspace"
)

func write(t *testing.T, root, stack, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, stack), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, stack, "compose.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func build(t *testing.T, root string) (*workspace.Workspace, *Graph, []Problem) {
	t.Helper()
	w, err := workspace.Load(context.Background(), root, workspace.Options{Env: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	g, probs := Build(w, facts.Derive(w))
	return w, g, probs
}

const auth = `services:
  tinyauth:
    image: x:1.0.0
    container_name: tinyauth
    labels:
      traefik.http.middlewares.tinyauth.forwardauth.address: http://tinyauth:3000/
`

func TestInferredAndDeclared(t *testing.T) {
	root := t.TempDir()
	write(t, root, "auth", auth)
	write(t, root, "app", "services:\n  web:\n    image: x:1.0.0\n    labels:\n      traefik.http.routers.web.rule: Host(`a.x`)\n      traefik.http.routers.web.middlewares: tinyauth@docker\n")
	write(t, root, "gatus", "x-stacks:\n  depends_on:\n    app: {condition: stack_started, required: false}\nservices:\n  gatus:\n    image: x:1.0.0\n    environment:\n      PROBE: http://tinyauth:3000/health\n")
	_, g, probs := build(t, root)
	if len(probs) > 0 {
		t.Fatalf("problems %v", probs)
	}
	got := map[string]Edge{}
	for _, e := range g.Edges {
		got[e.From+">"+e.To] = e
	}
	if e := got["app>auth"]; !e.Required || e.Declared || e.Condition != workspace.StackHealthy || len(e.Because) != 1 {
		t.Errorf("app>auth: %+v", e)
	}
	if e := got["gatus>auth"]; e.Required || e.Declared { // URL host: a guess, order only
		t.Errorf("gatus>auth: %+v", e)
	}
	if e := got["gatus>app"]; !e.Declared || e.Required || e.Condition != workspace.StackStarted {
		t.Errorf("gatus>app: %+v", e)
	}
	order, cycle := g.Order([]string{"gatus", "app", "auth"})
	if cycle != nil || !reflect.DeepEqual(order, []string{"auth", "app", "gatus"}) {
		t.Errorf("order %v cycle %v", order, cycle)
	}
	if d := g.Dependents("auth"); !reflect.DeepEqual(d, []string{"app"}) { // gatus's edges aren't required
		t.Errorf("dependents %v", d)
	}
}

func TestCycleAndProblems(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a", "x-stacks:\n  depends_on: [b, a, nope]\nservices:\n  s:\n    image: x:1.0.0\n")
	write(t, root, "b", "x-stacks:\n  depends_on: [a]\nservices:\n  s:\n    image: x:1.0.0\n")
	_, g, probs := build(t, root)
	if len(probs) != 2 {
		t.Fatalf("problems %v", probs)
	}
	if _, c := g.Order([]string{"a", "b"}); !reflect.DeepEqual(c, []string{"a", "b", "a"}) {
		t.Errorf("cycle %v", c)
	}
}
