package commands

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/config"
	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/fix"
	"github.com/zblach/stacks/internal/ui"
	"go.yaml.in/yaml/v3"
)

func newStyle(g *globals) *cobra.Command {
	var write bool
	cmd := &cobra.Command{
		Use:   "style",
		Short: "Show the house style new and settle --fix apply, and where each part comes from",
		Long: `style prints the conventions 'stacks new' and 'settle --fix' apply: each value
either pinned in the config's style section, or inferred from your stacks by
majority (the most common traefik network, entrypoint, host domain, router-name
suffix and middleware list across your routers).

--write pins the inferred values into the config, so they stop depending on what
your stacks happen to look like; fields already set are left alone. Comments in
the config are kept.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			w, err := g.load(cmd.Context())
			if err != nil {
				return err
			}
			bare := *g.cfg
			bare.Style = config.Config{}.Style
			learned := fix.Learn(w, facts.Derive(w), &bare)
			eff := fix.Learn(w, facts.Derive(w), g.cfg)
			pinned := g.cfg.Style
			src := func(set bool, val string) string {
				switch {
				case set:
					return "config"
				case val == "" || val == "{name}":
					return "-"
				}
				return "inferred"
			}
			mws := strings.Join(eff.Middlewares, ",")
			rows := [][]string{
				{"network", dash(eff.Network), src(pinned.Network != "", eff.Network)},
				{"entrypoint", dash(eff.Entrypoint), src(pinned.Entrypoint != "", eff.Entrypoint)},
				{"host", dash(eff.Host), src(pinned.Host != "", eff.Host)},
				{"router_name", dash(eff.RouterName), src(pinned.RouterName != "", eff.RouterName)},
				{"middlewares", dash(mws), src(pinned.Middlewares != nil, mws)},
			}
			ui.Table(cmd.OutOrStdout(), []string{"STYLE", "VALUE", "FROM"}, rows)
			fmt.Fprintf(cmd.OutOrStdout(), "wud labels: %v (pin major: %v); socket proxy to copy: %v\n",
				eff.WUD, eff.PinMajor, eff.SocketProxy != nil)
			if eff.Host == "" {
				fmt.Fprintln(stderr(cmd), "no host pattern: new services won't get a usable router until style.host is set")
			}
			if !write {
				return nil
			}
			path := g.cfg.File
			if path == "" {
				path = g.config
			}
			if path == "" {
				path = filepath.Join(config.Dir(), "config.yaml")
			}
			add := map[string]any{}
			if pinned.Network == "" && learned.Network != "" {
				add["network"] = learned.Network
			}
			if pinned.Entrypoint == "" && learned.Entrypoint != "" {
				add["entrypoint"] = learned.Entrypoint
			}
			if pinned.Host == "" && learned.Host != "" {
				add["host"] = learned.Host
			}
			if pinned.RouterName == "" && learned.RouterName != "" {
				add["router_name"] = learned.RouterName
			}
			if pinned.Middlewares == nil && learned.Middlewares != nil {
				add["middlewares"] = learned.Middlewares
			}
			if len(add) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "nothing to pin")
				return nil
			}
			if err := pinStyle(path, add); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "pinned %d value(s) in %s\n", len(add), path)
			return nil
		},
	}
	cmd.Flags().BoolVar(&write, "write", false, "pin the inferred values into the config file")
	return cmd
}

// pinStyle sets style.<key> for each entry, editing the YAML tree so the rest of
// the file (and its comments) stays as it was.
func pinStyle(path string, add map[string]any) error {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var doc yaml.Node
	if len(bytes.TrimSpace(data)) > 0 {
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	if len(doc.Content) == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return fmt.Errorf("%s: not a YAML map", path)
	}
	var style *yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "style" {
			style = root.Content[i+1]
		}
	}
	if style == nil || style.Kind != yaml.MappingNode {
		style = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "style", HeadComment: "house style for new and settle --fix (pinned by stacks style --write)"},
			style)
	}
	for _, k := range []string{"network", "entrypoint", "host", "router_name", "middlewares"} {
		v, ok := add[k]
		if !ok {
			continue
		}
		var n yaml.Node
		if err := n.Encode(v); err != nil {
			return err
		}
		if n.Kind == yaml.SequenceNode {
			n.Style = yaml.FlowStyle
		}
		style.Content = append(style.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k}, &n)
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return os.WriteFile(path, buf.Bytes(), 0o644)
	}
	return writeKeepMode(path, buf.Bytes())
}
