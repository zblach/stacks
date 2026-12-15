package fixes

import (
	"strings"
	"testing"

	"cel.dev/cel-go/cel"
	"go.yaml.in/yaml/v3"
)

func env(t *testing.T) *cel.Env {
	e, err := cel.NewEnv(cel.Variable("service", cel.DynType), cel.Variable("vars", cel.MapType(cel.StringType, cel.StringType)))
	if err != nil {
		t.Fatal(err)
	}
	return e
}

var vars = map[string]any{
	"service": map[string]any{"name": "web", "stack": "app"},
	"vars":    map[string]string{"fqdn": "box.example.net"},
}

func TestTemplate(t *testing.T) {
	for src, want := range map[string]string{
		"plain":                           "plain",
		"{service.name}.{vars.fqdn}":      "web.box.example.net",
		"https://{service.stack + '-x'}/": "https://app-x/",
		"{{literal}} ${HOME} $$ {'a$b'}":  "{literal} ${HOME} $$ a$$b",
		"{ {'k': 'v'}['k'] }":             "v",
	} {
		tp, err := Parse(env(t), src, nil)
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		got, err := tp.Eval(vars, nil)
		if err != nil || got != want {
			t.Errorf("%s: got %q %v, want %q", src, got, err, want)
		}
	}
	for _, bad := range []string{"{nope}", "{service.name", "a}b"} {
		if _, err := Parse(env(t), bad, nil); err == nil {
			t.Errorf("%s: want error", bad)
		}
	}
}

func action(t *testing.T, src string) *Action {
	var a Action
	if err := yaml.Unmarshal([]byte(src), &a); err != nil {
		t.Fatal(err)
	}
	if err := a.Compile(env(t)); err != nil {
		t.Fatal(err)
	}
	return &a
}

const file = `services:
  web:
    image: x:1.0.0
    labels:
      traefik.http.routers.web-bwalrus.middlewares: tinyauth@docker, headers@docker
      traefik.http.routers.web-bwalrus.rule: Host(` + "`web.old.tld`" + `)
      traefik.http.services.web-bwalrus.loadbalancer.server.port: "80"
`

func TestRenameWithCaptures(t *testing.T) {
	a := action(t, `label.rename: {from: "traefik.http.routers.{r}-bwalrus.middlewares", to: "traefik.http.routers.{r}.middlewares"}`)
	out, notes, err := a.Apply([]byte(file), "web", vars)
	if err != nil || len(notes) != 1 || !strings.Contains(string(out), "traefik.http.routers.web.middlewares: tinyauth@docker, headers@docker\n") {
		t.Fatalf("%v %v\n%s", err, notes, out)
	}
	again, notes, _ := a.Apply(out, "web", vars)
	if string(again) != string(out) || len(notes) > 0 {
		t.Fatal("rename not idempotent")
	}
}

func TestMiddlewareRmAndGrammarGuard(t *testing.T) {
	a := action(t, `traefik.middleware.rm: {name: headers@docker}`)
	out, _, err := a.Apply([]byte(file), "web", vars)
	if err != nil || !strings.Contains(string(out), "middlewares: tinyauth@docker\n") {
		t.Fatalf("%v\n%s", err, out)
	}
	out, _, _ = action(t, `traefik.middleware.rm: {name: tinyauth@docker}`).Apply(out, "web", vars)
	if strings.Contains(string(out), "middlewares") {
		t.Fatalf("empty list left behind:\n%s", out)
	}
	var bad Action
	_ = yaml.Unmarshal([]byte("label.set: {key: traefik.http.routers.web.rule, value: x}"), &bad)
	if err := bad.Compile(env(t)); err == nil || !strings.Contains(err.Error(), "rule expression") {
		t.Fatalf("set on a rule: %v", err)
	}
	raw := action(t, "label.set: {key: traefik.http.routers.web.rule, value: 'Host(`{service.name}.{vars.fqdn}`)', raw: true}")
	out, _, err = raw.Apply([]byte(file), "web", vars)
	if err != nil || !strings.Contains(string(out), "traefik.http.routers.web.rule: Host(`web.box.example.net`)\n") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestSetDefaultAndInterpolationGuard(t *testing.T) {
	src := "services:\n  web:\n    image: x:1.0.0\n    labels:\n      a: ${A}\n      b: one\n"
	if out, _, _ := action(t, "label.set: {key: b, value: two, mode: default}").Apply([]byte(src), "web", vars); string(out) != src {
		t.Fatal("default mode overwrote")
	}
	if _, _, err := action(t, "label.set: {key: a, value: lit}").Apply([]byte(src), "web", vars); err == nil {
		t.Fatal("replaced a ${VAR} with a literal")
	}
}
