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
	"go.yaml.in/yaml/v3"
)

func newMigrateConfig(g *globals) *cobra.Command {
	var write bool
	cmd := &cobra.Command{
		Use:   "migrate-config",
		Short: "Turn 0.1's env vars and one-line files into config.yaml",
		Long: `migrate-config reads what stacks 0.1 used (STACKS_ROOT,
STACKS_WUD_URL or ~/.config/stacks/wud-url, STACKS_AUTH_MIDDLEWARE or
~/.config/stacks/auth-middleware, ~/.config/stacks/wud-auth) and prints the
equivalent config.yaml. --write saves it, unless a config.yaml already exists.
The WUD auth header stays in its own 0600 file; config.yaml only points at it.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir := config.Dir()
			line := func(env, file string) string {
				if v := os.Getenv(env); v != "" {
					return strings.TrimSpace(v)
				}
				b, err := os.ReadFile(filepath.Join(dir, file))
				if err != nil {
					return ""
				}
				first, _, _ := strings.Cut(string(b), "\n")
				return strings.TrimSpace(first)
			}
			out := map[string]any{}
			if v := os.Getenv("STACKS_ROOT"); v != "" {
				out["root"] = v
			}
			if mw := line("STACKS_AUTH_MIDDLEWARE", "auth-middleware"); mw != "" {
				out["traefik"] = map[string]any{"require": []map[string]string{{"name": mw}}}
			} else {
				out["traefik"] = map[string]any{"require": []any{}} // 0.1 checked nothing without one
			}
			if u := line("STACKS_WUD_URL", "wud-url"); u != "" {
				wud := map[string]any{"url": u}
				if _, err := os.Stat(filepath.Join(dir, "wud-auth")); err == nil {
					wud["auth_header_file"] = "~/.config/stacks/wud-auth"
				}
				out["updates"] = map[string]any{"source": "wud", "wud": wud}
			}
			var buf bytes.Buffer
			buf.WriteString("# stacks 0.2 config, from 0.1 settings by stacks migrate-config\n")
			enc := yaml.NewEncoder(&buf)
			enc.SetIndent(2)
			if err := enc.Encode(out); err != nil {
				return err
			}
			if !write {
				_, err := cmd.OutOrStdout().Write(buf.Bytes())
				return err
			}
			path := filepath.Join(dir, "config.yaml")
			if g.config != "" {
				path = g.config
			}
			if _, err := os.Stat(path); err == nil {
				return fmt.Errorf("%s exists; not overwriting (run without --write and merge by hand)", path)
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "wrote %s\n", path)
			return nil
		},
	}
	cmd.Flags().BoolVar(&write, "write", false, "save to config.yaml instead of printing")
	return cmd
}
