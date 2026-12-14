// Package config reads ~/.config/stacks/config.yaml. Precedence: flag, then STACKS_*
// env, then the file, then the defaults here. Credentials never live in this file.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Requirement is one traefik.require entry: a middleware by name, or by kind.
type Requirement struct {
	Name string `yaml:"name,omitempty" json:"name,omitempty"`
	Kind string `yaml:"kind,omitempty" json:"kind,omitempty"`
}

func (r Requirement) String() string {
	if r.Name != "" {
		return r.Name
	}
	return "any " + r.Kind + " middleware"
}

// Config is the whole file.
type Config struct {
	Root    string `yaml:"root"`
	Compose struct {
		Command []string `yaml:"command"`
	} `yaml:"compose"`
	Traefik struct {
		// Enabled overrides automatic detection. Nil detects Traefik from stack labels
		// or explicit Traefik settings; false disables its lint rules.
		Enabled *bool `yaml:"enabled"`
		// Require: every public router satisfies each entry. Nil (unset) means the
		// default, [{kind: forwardAuth}]; an explicit empty list turns auth checks off.
		Require *[]Requirement `yaml:"require"`
	} `yaml:"traefik"`
	Homepage struct {
		// Config is Homepage's config directory, for server and group checks.
		Config string `yaml:"config"`
	} `yaml:"homepage"`
	Updates struct {
		Source string `yaml:"source"` // registry | wud
		WUD    struct {
			URL            string `yaml:"url"`
			AuthHeaderFile string `yaml:"auth_header_file"`
			PinMajor       *bool  `yaml:"pin_major"`
		} `yaml:"wud"`
	} `yaml:"updates"`
	// Style overrides what stacks learns from the existing stacks when it fixes a
	// new one up to house style. Empty fields are learned.
	Style struct {
		Network     string   `yaml:"network"`     // traefik network, e.g. traefik_bwalrus
		Entrypoint  string   `yaml:"entrypoint"`  // e.g. web
		Host        string   `yaml:"host"`        // router host, {name} is the stack: {name}.example.com
		RouterName  string   `yaml:"router_name"` // {name}-edge; default learned, else {name}
		Middlewares []string `yaml:"middlewares"` // on every new router
	} `yaml:"style"`
	Lint struct {
		RulesDirs []string          `yaml:"rules_dirs"`
		Disable   []string          `yaml:"disable"`
		Levels    map[string]string `yaml:"levels"`
	} `yaml:"lint"`

	// File is where this config came from; empty when none was found.
	File string `yaml:"-"`
}

// Dir is ~/.config/stacks, or $XDG_CONFIG_HOME/stacks.
func Dir() string {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "stacks")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "stacks")
}

// Requirements returns the effective traefik.require list.
func (c *Config) Requirements() []Requirement {
	if c.Traefik.Require == nil {
		return []Requirement{{Kind: "forwardAuth"}}
	}
	return *c.Traefik.Require
}

// Load reads file (empty: STACKS_CONFIG, else Dir()/config.yaml). A missing file is
// not an error: defaults apply.
func Load(file string) (*Config, error) {
	if file == "" {
		file = os.Getenv("STACKS_CONFIG")
	}
	if file == "" {
		file = filepath.Join(Dir(), "config.yaml")
	}
	c := &Config{}
	data, err := os.ReadFile(file)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := Validate(data); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		dec := yaml.NewDecoder(strings.NewReader(string(data)))
		dec.KnownFields(true) // a typo must not silently switch a setting off
		if err := dec.Decode(c); err != nil && err.Error() != "EOF" {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		c.File = file
	}
	c.applyEnv()
	c.applyDefaults()
	if c.Updates.Source != "registry" && c.Updates.Source != "wud" {
		return nil, fmt.Errorf("%s: updates.source: want registry or wud, got %q", file, c.Updates.Source)
	}
	for _, r := range c.Requirements() {
		if (r.Name == "") == (r.Kind == "") {
			return nil, fmt.Errorf("%s: traefik.require entries need exactly one of name or kind", file)
		}
	}
	return c, nil
}

func (c *Config) applyEnv() {
	if v := os.Getenv("STACKS_ROOT"); v != "" {
		c.Root = v
	}
	if v := os.Getenv("STACKS_COMPOSE"); v != "" {
		c.Compose.Command = strings.Fields(v)
	}
}

func (c *Config) applyDefaults() {
	home, _ := os.UserHomeDir()
	if c.Root == "" {
		c.Root = filepath.Join(home, "custom_apps")
	}
	c.Root = Expand(c.Root)
	if len(c.Compose.Command) == 0 {
		c.Compose.Command = []string{"docker", "compose"}
	}
	if c.Updates.Source == "" {
		c.Updates.Source = "registry"
	}
	if c.Homepage.Config == "" {
		c.Homepage.Config = filepath.Join(c.Root, "homepage", "config")
	}
	c.Homepage.Config = Expand(c.Homepage.Config)
	for i, d := range c.Lint.RulesDirs {
		c.Lint.RulesDirs[i] = Expand(d)
	}
	if c.Lint.RulesDirs == nil {
		if d := filepath.Join(Dir(), "rules"); exists(d) {
			c.Lint.RulesDirs = []string{d}
		}
	}
	c.Updates.WUD.AuthHeaderFile = Expand(c.Updates.WUD.AuthHeaderFile)
}

// Expand replaces a leading ~/ with the home directory.
func Expand(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[1:])
	}
	return p
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
