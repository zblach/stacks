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

// newDebugMonitor prints what the generated monitor file would hold. apply and
// lint --fix write it; lint's monitor/stale catches drift.
func newDebugMonitor(g *globals) *cobra.Command {
	var stdout bool
	var format string
	cmd := &cobra.Command{
		Use:   "monitor",
		Short: "Print the uptime monitor's endpoints (Gatus) derived from routers and services",
		Long: `One endpoint per routed service, on its internal URL
(http://<container_name>:<loadbalancer port><path>), grouped by stack. apply and
lint --fix write them to one generated file beside the monitor's own config
(monitor.output, else <GATUS_CONFIG_PATH dir>/stacks.yaml).

The path is x-stacks.monitor.path, else the path of the service's HTTP healthcheck,
else /. x-stacks.monitor also takes name, group, port, url, interval, conditions,
tcp and skip: <reason>. A service with no HTTP or TCP probe is watched through
a Docker socket proxy in the monitor's own stack, when there is one: running, and
healthy when it declares a healthcheck. --stdout prints the generated file itself.`,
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
			for _, prob := range p.Problems {
				fmt.Fprintln(stderr(cmd), "monitor: "+prob)
			}
			if stdout {
				data, err := p.Render()
				if err != nil {
					return err
				}
				_, err = cmd.OutOrStdout().Write(data)
				return err
			}
			return listProbes(cmd, p)
		},
	}
	cmd.Flags().BoolVar(&stdout, "stdout", false, "print the generated file instead of the table")
	cmd.Flags().StringVar(&format, "format", "text", "text or json")
	return cmd
}

// writeMonitor regenerates the monitor file when it changed, showing the diff.
// Quiet when nothing changed and verbose is off.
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

// regenMonitor regenerates the monitor file from w, for apply and lint --fix.
func (g *globals) regenMonitor(cmd *cobra.Command, w *workspace.Workspace) error {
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
