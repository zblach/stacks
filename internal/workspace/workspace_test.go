package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeStack(t *testing.T, root, name, compose string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o644); err != nil {
		t.Fatal(err)
	}
}

func load(t *testing.T, root string, env ...string) *Workspace {
	t.Helper()
	if env == nil {
		env = []string{}
	}
	w, err := Load(context.Background(), root, Options{Env: env})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func rules(s *Stack) []string {
	var out []string
	for _, d := range s.Diagnostics {
		out = append(out, d.Rule)
	}
	return out
}

func TestDiscovery(t *testing.T) {
	root := t.TempDir()
	writeStack(t, root, "b", "services:\n  x:\n    image: x:1\n")
	writeStack(t, root, "a", "services:\n  x:\n    image: x:1\n")
	if err := os.MkdirAll(filepath.Join(root, "notastack"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeStack(t, root, ".hidden", "services:\n  x:\n    image: x:1\n")
	w := load(t, root)
	var names []string
	for _, s := range w.Stacks {
		names = append(names, s.Name)
	}
	if !reflect.DeepEqual(names, []string{"a", "b"}) {
		t.Errorf("stacks = %v", names)
	}
}

// A disabled stack reads as disabled even when compose can't load it.
func TestDisabledSurvivesLoadFailure(t *testing.T) {
	root := t.TempDir()
	writeStack(t, root, "off", "x-stacks:\n  disabled: true\n\nservices:\n  x:\n    image: x:1\n    environment:\n      K: ${MISSING:?set MISSING}\n")
	s := load(t, root).Get("off")
	if s.Enabled() {
		t.Error("want disabled")
	}
	if !s.Partial || s.Resolved == nil {
		t.Errorf("want a partial resolved view, partial=%v", s.Partial)
	}
	if got := rules(s); !reflect.DeepEqual(got, []string{"compose/resolve"}) {
		t.Fatalf("diagnostics = %v", got)
	}
	if d := s.Diagnostics[0]; d.Service != "x" || d.Pos.Line != 8 {
		t.Errorf("resolve error not located: %+v", d)
	}
}

func TestXStacksDecode(t *testing.T) {
	root := t.TempDir()
	writeStack(t, root, "s", `x-stacks:
  lint:
    ignore: "a/b, c/d"
services:
  qbit:
    image: x:1
    ports: ["6881:6881/udp", "8080:8080"]
    x-stacks:
      lint:
        ignore: [traefik/published-port]
      ports:
        "6881": bittorrent peers
      routers:
        books-opds:
          auth: {native: OPDS basic auth}
      auth:
        exempt: native OIDC
      update:
        tag: ^5\.\d+$$
        exclude: rc$
        skip: pinned by hand
`)
	s := load(t, root).Get("s")
	if len(s.Diagnostics) != 0 {
		t.Fatalf("diagnostics: %v", s.Diagnostics)
	}
	if !reflect.DeepEqual(s.Settings.LintIgnore, []string{"a/b", "c/d"}) {
		t.Errorf("stack ignore = %v", s.Settings.LintIgnore)
	}
	got := s.ServiceSettings["qbit"]
	want := ServiceSettings{
		LintIgnore: []string{"traefik/published-port"},
		Ports:      map[string]string{"6881": "bittorrent peers"},
		Auth:       AuthSettings{Exempt: "native OIDC"},
		Routers:    map[string]AuthSettings{"books-opds": {Native: "OPDS basic auth"}},
		UpdateTag:  `^5\.\d+$`,
		UpdateExcl: `rc$`,
		UpdateSkip: "pinned by hand",
	}
	got.Raw = nil
	if !reflect.DeepEqual(got, want) {
		t.Errorf("service settings:\n got %+v\nwant %+v", got, want)
	}
}

func TestXStacksTypeErrors(t *testing.T) {
	root := t.TempDir()
	writeStack(t, root, "s", `x-stacks:
  disabled: "yes"
services:
  a:
    image: x:1
    x-stacks:
      ports:
        http: web
        "9000": ""
      lint:
        ignore: 7
`)
	s := load(t, root).Get("s")
	var msgs []string
	for _, d := range s.Diagnostics {
		if d.Rule != "x-stacks/type" {
			t.Errorf("unexpected %v", d)
		}
		if d.Pos.Line == 0 {
			t.Errorf("no position: %v", d)
		}
		msgs = append(msgs, d.Message)
	}
	joined := strings.Join(msgs, "\n")
	for _, want := range []string{
		"x-stacks.disabled: want true or false",
		`x-stacks.ports.http: "http" is not a port number`,
		"x-stacks.ports.9000: needs a reason",
		"x-stacks.lint.ignore: want a list or comma string",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in:\n%s", want, joined)
		}
	}
	if s.Settings.Disabled {
		t.Error(`"yes" must not disable`)
	}
}

func TestSourcePositions(t *testing.T) {
	src, err := ParseSource([]byte(`services:
  a:
    environment:
      - FOO=1
      - BAR
    labels:
      traefik.enable: "true"
  b:
    labels:
      - wud.watch=true
`))
	if err != nil {
		t.Fatal(err)
	}
	for i, tc := range []struct {
		got  Pos
		line int
	}{
		{src.ServicePos("b"), 8},
		{src.EnvPos("a", "FOO"), 4},
		{src.EnvPos("a", "BAR"), 5},
		{src.LabelPos("a", "traefik.enable"), 7},
		{src.LabelPos("b", "wud.watch"), 10},
		{src.LabelPos("b", "missing"), 9}, // falls back to labels:
		{src.LabelPos("nope", "x"), 1},    // nearest ancestor: services:
	} {
		if tc.got.Line != tc.line {
			t.Errorf("case %d: got line %d, want %d", i, tc.got.Line, tc.line)
		}
	}
}

func TestComposeOverrideIsEffectiveSource(t *testing.T) {
	root := t.TempDir()
	writeStack(t, root, "s", "services:\n  app:\n    image: example/app:1\n    labels:\n      example.base: yes\n")
	override := filepath.Join(root, "s", "compose.override.yaml")
	if err := os.WriteFile(override, []byte("services:\n  app:\n    image: example/app:2\n    labels:\n      example.override: yes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := load(t, root).Get("s")
	if got := s.ServiceOrder; !reflect.DeepEqual(got, []string{"app"}) {
		t.Fatalf("service order = %v", got)
	}
	if got := s.Resolved.Services["app"].Image; got != "example/app:2" {
		t.Fatalf("resolved image = %q", got)
	}
	if got := s.Source.Node("services", "app", "image").Value; got != "example/app:2" {
		t.Fatalf("effective source image = %q", got)
	}
	if got := s.Source.LabelPos("app", "example.override").Line; got != 5 {
		t.Fatalf("override label position line = %d, want 5", got)
	}
}

func TestUnsetVariableWarning(t *testing.T) {
	root := t.TempDir()
	writeStack(t, root, "s", "services:\n  a:\n    image: x:1\n    environment:\n      X: $${TOKEN}\n      TOK: ${TOKEN}\n")
	s := load(t, root).Get("s")
	if got := rules(s); !reflect.DeepEqual(got, []string{"compose/unset-variable"}) {
		t.Fatalf("diagnostics = %v", got)
	}
	if s.Diagnostics[0].Pos.Line != 6 {
		t.Errorf("pos = %+v", s.Diagnostics[0].Pos)
	}
}

func TestParseErrorAndNoServices(t *testing.T) {
	root := t.TempDir()
	writeStack(t, root, "bad", "services:\n  a: [\n")
	writeStack(t, root, "empty", "name: x\n")
	w := load(t, root)
	if got := rules(w.Get("bad")); !reflect.DeepEqual(got, []string{"yaml/parse"}) {
		t.Errorf("bad: %v", got)
	}
	if got := rules(w.Get("empty")); !reflect.DeepEqual(got, []string{"compose/services"}) {
		t.Errorf("empty: %v", got)
	}
}

// Compose rejects non-string keys anywhere, x- blocks included, so a port must be
// quoted in x-stacks.ports. The failure surfaces as compose/resolve.
func TestUnquotedPortKey(t *testing.T) {
	root := t.TempDir()
	writeStack(t, root, "s", "services:\n  a:\n    image: x:1\n    x-stacks:\n      ports:\n        6881: peers\n")
	s := load(t, root).Get("s")
	if got := rules(s); !reflect.DeepEqual(got, []string{"compose/resolve"}) {
		t.Fatalf("diagnostics = %v", got)
	}
	if !strings.Contains(s.Diagnostics[0].Message, "non-string key") {
		t.Errorf("message = %q", s.Diagnostics[0].Message)
	}
}

// Lint shows every problem, not compose-go's first.
func TestAllInterpolationErrors(t *testing.T) {
	root := t.TempDir()
	writeStack(t, root, "s", "services:\n  a:\n    image: x:1\n    environment:\n      A: ${A:?}\n      B: ${B:?}\n  b:\n    image: x:1\n    environment:\n      C: ${C:?}\n")
	s := load(t, root).Get("s")
	var got []string
	for _, d := range s.Diagnostics {
		got = append(got, fmt.Sprintf("%s:%d", d.Service, d.Pos.Line))
	}
	if !reflect.DeepEqual(got, []string{"a:5", "a:6", "b:10"}) {
		t.Errorf("got %v\n%v", got, s.Diagnostics)
	}
}

func TestAllSchemaErrors(t *testing.T) {
	root := t.TempDir()
	writeStack(t, root, "s", "services:\n  a:\n    image: x:1\n    restart: 7\n    bogus: true\n  b:\n    image: x:1\n    ports: {nope: 1}\n")
	s := load(t, root).Get("s")
	var got []string
	for _, d := range s.Diagnostics {
		got = append(got, fmt.Sprintf("%s:%d %s", d.Service, d.Pos.Line, d.Message))
	}
	if len(got) != 3 {
		t.Fatalf("want 3 schema errors, got:\n%s", strings.Join(got, "\n"))
	}
	for i, prefix := range []string{"a:5 ", "a:4 ", "b:8 "} {
		if !strings.HasPrefix(got[i], prefix) {
			t.Errorf("got[%d] = %q, want prefix %q", i, got[i], prefix)
		}
	}
}
