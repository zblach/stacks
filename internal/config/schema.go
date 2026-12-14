package config

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"
)

//go:embed config.schema.json
var schemaFiles embed.FS

var (
	schemaOnce sync.Once
	schemaText string
	schemaC    *jsonschema.Schema
	schemaErr  error
)

// Schema returns the machine-readable config schema used by validation and the
// agent prompt.
func Schema() (string, error) {
	loadSchema()
	return schemaText, schemaErr
}

func loadSchema() {
	schemaOnce.Do(func() {
		data, err := schemaFiles.ReadFile("config.schema.json")
		if err != nil {
			schemaErr = err
			return
		}
		schemaText = string(data)
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			schemaErr = err
			return
		}
		compiler := jsonschema.NewCompiler()
		if err := compiler.AddResource("config.schema.json", doc); err != nil {
			schemaErr = err
			return
		}
		schemaC, schemaErr = compiler.Compile("config.schema.json")
	})
}

// Validate checks YAML config against the embedded schema.
func Validate(data []byte) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil // an empty config is equivalent to all defaults
	}
	loadSchema()
	if schemaErr != nil {
		return fmt.Errorf("load config schema: %w", schemaErr)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return err
	}
	var value map[string]any
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("config must be a YAML mapping")
	}
	if err := doc.Content[0].Decode(&value); err != nil {
		return err
	}
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	var raw any
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	if err := schemaC.Validate(raw); err != nil {
		return fmt.Errorf("config schema: %w", err)
	}
	return nil
}

// AgentPrompt returns a copyable prompt containing this schema and the supported
// integration choices.
func AgentPrompt(rulesets []string, integrations map[string]string) (string, error) {
	schema, err := Schema()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(`You are helping configure the stacks command line tool for the Compose workspace available in this repository.

Inspect Compose files read-only. Identify the stack root from the directory layout; ask if it is ambiguous. Ask the user which integrations they use when the files alone do not establish the answer. Only pin style values the user requests or the existing stacks clearly establish. Do not edit Compose files or create the config file. Return one proposed config.yaml in a fenced yaml block, followed by a short list of choices and assumptions.

Use only fields allowed by the schema below. Never invent ruleset names or settings. Do not include credentials or secret values. For WUD authentication, only set auth_header_file when the user gives a path to an existing secret file.
Do not add lint.disable entries unless the user asks to turn off checks; optional integration rulesets already remain dormant until selected or detected.

Integration choices:
- Traefik: set traefik.enabled: true when selected; false explicitly disables Traefik lint rules; omit it for label-based detection. The default auth requirement is forwardAuth. Use traefik.require: [] only when the user explicitly wants no required auth middleware.
- Updates: updates.source is registry (default) or wud. Selecting wud enables WUD validation and WUD metadata during fix-up. Existing wud.* labels also activate WUD validation.
- Homepage: set homepage.config to the user's Homepage config directory when known. Homepage checks also activate from homepage.* labels or discovered config files.
- Core Compose, security, socket-access, and published-port rules remain active regardless of these selections.

Built-in rulesets available in lint.disable:
`)
	for _, ruleset := range rulesets {
		if integration := integrations[ruleset]; integration != "" {
			fmt.Fprintf(&b, "- %s (integration: %s)\n", ruleset, integration)
		} else {
			fmt.Fprintf(&b, "- %s\n", ruleset)
		}
	}
	b.WriteString(`

Schema:
`)
	b.WriteString("```json\n")
	b.WriteString(schema)
	b.WriteString("\n```\n")
	return b.String(), nil
}
