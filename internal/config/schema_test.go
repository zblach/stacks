package config

import (
	"strings"
	"testing"
)

func TestConfigSchemaAndAgentPrompt(t *testing.T) {
	good := []byte(`
root: ~/stacks
traefik:
  enabled: true
  require:
    - kind: forwardAuth
updates:
  source: wud
lint:
  disable: [homepage]
`)
	if err := Validate(good); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	for _, bad := range [][]byte{
		[]byte("updates:\n  source: wudd\n"),
		[]byte("traefik:\n  enabled: sometimes\n"),
		[]byte("lint:\n  typo: true\n"),
	} {
		if err := Validate(bad); err == nil {
			t.Errorf("invalid config accepted: %s", bad)
		}
	}
	prompt, err := AgentPrompt([]string{"security", "traefik", "wud"}, map[string]string{"traefik": "traefik", "wud": "wud"})
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"Integration choices:", "updates.source", "Traefik", "Schema:", "$schema", "additionalProperties"} {
		if !strings.Contains(prompt, expected) {
			t.Errorf("prompt does not contain %q", expected)
		}
	}
}
