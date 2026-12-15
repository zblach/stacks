package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/monitor"
	"github.com/zblach/stacks/internal/ui"
	"github.com/zblach/stacks/internal/workspace"
)

func newMonitor(g *globals) *cobra.Command {
	var check, stdout, list bool
	var format string
	cmd := &cobra.Command{
		Use:   "monitor",
		Short: "Write the uptime monitor's endpoints (Gatus) from routers and services",
		Long: `monitor derives one endpoint per routed service, on its internal URL
(http://<container_name>:<loadbalancer port><path>), grouped by stack, and writes
them to one generated file beside the monitor's own config. Gatus merges every
YAML file in its config directory, so config.yaml keeps storage, ui and alerting.

The path is x-stacks.monitor.path, else the path of the service's HTTP healthcheck,
else /. x-stacks.monitor also takes name, group, port, url, interval, conditions,
tcp (container ports to probe by connect) and skip: <reason>. Disabled stacks get
no endpoints.

Where it writes: monitor.output in the config, else <GATUS_CONFIG_PATH dir>/
stacks.yaml through the Gatus service's bind mount. With Dozzle in the workspace,
each endpoint's alerts (monitor.alerts) carry a /show?name=<container> logs link,
and the file adds a Logs header button.

settle runs this after every edit; lint's monitor/stale catches the rest.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			w, err := g.load(cmd.Context())
			if err != nil {
				return err
			}
			p := monitor.Build(w, facts.Derive(w), g.cfg)
			if !p.Enabled {
				return errors.New("monitor is off: no Gatus service in the workspace and no monitor.writer in the config")
			}
			switch {
			case list:
				return listProbes(cmd, p)
			case stdout:
				data, err := p.Render()
				if err != nil {
					return err
				}
				_, err = cmd.OutOrStdout().Write(data)
				return err
			}
			for _, prob := range p.Problems {
				fmt.Fprintln(stderr(cmd), "monitor: "+prob)
			}
			if p.Output == "" {
				return exitError{1}
			}
			if check {
				why, err := p.Stale()
				if err != nil {
					return err
				}
				if why != "" {
					fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", g.rel(p.Output), why)
					return exitError{1}
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s: up to date (%d endpoints)\n", g.rel(p.Output), len(p.Probes))
				return nil
			}
			return g.writeMonitor(cmd, p, true)
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "write nothing; exit 1 if the file is missing or out of date")
	cmd.Flags().BoolVar(&stdout, "stdout", false, "print the generated file instead of writing it")
	cmd.Flags().BoolVar(&list, "list", false, "one row per endpoint")
	cmd.Flags().StringVar(&format, "format", "text", "with --list: text or json")
	return cmd
}

// writeMonitor regenerates the monitor file when it changed, showing the diff.
// Quiet when nothing changed and verbose is off (settle).
func (g *globals) writeMonitor(cmd *cobra.Command, p *monitor.Plan, verbose bool) error {
	if !p.Enabled || p.Output == "" {
		return nil
	}
	why, err := p.Stale()
	if err != nil {
		return err
	}
	if why == "" {
		if verbose {
			fmt.Fprintf(cmd.OutOrStdout(), "%s: up to date (%d endpoints)\n", g.rel(p.Output), len(p.Probes))
		}
		return nil
	}
	old, _ := os.ReadFile(p.Output)
	data, err := p.Render()
	if err != nil {
		return err
	}
	showDiff(cmd.OutOrStdout(), g.rel(p.Output), old, data)
	if _, err := p.Write(); err != nil {
		return err
	}
	fmt.Fprintf(stderr(cmd), "monitor: wrote %s (%d endpoints)\n", g.rel(p.Output), len(p.Probes))
	return nil
}

// settleMonitor reloads the workspace and regenerates the monitor file, for settle.
func (g *globals) settleMonitor(cmd *cobra.Command, w *workspace.Workspace) error {
	return g.writeMonitor(cmd, monitor.Build(w, facts.Derive(w), g.cfg), false)
}

func listProbes(cmd *cobra.Command, p *monitor.Plan) error {
	if f, _ := cmd.Flags().GetString("format"); f == "json" {
		if p.Probes == nil {
			p.Probes = []*monitor.Probe{}
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(p.Probes)
	}
	rows := [][]string{}
	for _, pr := range p.Probes {
		rows = append(rows, []string{pr.Group, pr.Name, pr.URL, pr.LogsURL})
	}
	ui.Table(cmd.OutOrStdout(), []string{"GROUP", "NAME", "URL", "LOGS"}, rows)
	return nil
}

// rel shows a path relative to the root when it's inside it.
func (g *globals) rel(p string) string {
	if r, err := filepath.Rel(g.cfg.Root, p); err == nil && !filepath.IsAbs(r) && r != "" && r[0] != '.' {
		return r
	}
	return p
}
