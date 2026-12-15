package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zblach/stacks/internal/ui"
	"github.com/zblach/stacks/internal/workspace"
	"github.com/zblach/stacks/internal/yamledit"
)

// A stack's compose project name comes from its top-level name: or its directory.
// Change it (fmt and settle --fix pin name: to the stack) and the containers that
// are running belong to the old project: up then dies on "container name already
// in use", and named volumes come back empty under the new prefix. Preflight
// catches that before compose does; adopt moves the stack over.

type dockerContainer struct {
	Names  string `json:"Names"`
	State  string `json:"State"`
	Labels string `json:"Labels"`
}

type dockerVolume struct {
	Name   string `json:"Name"`
	Labels string `json:"Labels"`
}

func label(labels, key string) string {
	for _, kv := range strings.Split(labels, ",") {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			return v
		}
	}
	return ""
}

// dockerBin is the docker CLI: the compose command's own when it is docker.
func (g *globals) dockerBin() string {
	if c := g.cfg.Compose.Command; len(c) > 0 && filepath.Base(c[0]) == "docker" {
		return c[0]
	}
	return "docker"
}

func dockerJSON[T any](ctx context.Context, bin string, args ...string) ([]T, error) {
	out, err := exec.CommandContext(ctx, bin, args...).Output()
	if err != nil {
		return nil, err
	}
	var items []T
	for _, line := range bytes.Split(bytes.TrimSpace(out), []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var x T
		if err := json.Unmarshal(line, &x); err != nil {
			return nil, err
		}
		items = append(items, x)
	}
	return items, nil
}

// takeover is what a stack's up would collide with.
type takeover struct {
	project    string   // the compose project the stack wants
	old        []string // other projects holding container names it defines
	containers []string // "name (project, state)"
	volumes    []takeoverVolume
}

type takeoverVolume struct {
	key, old, new string // compose key, the old project's volume, the name up would use
}

func (t *takeover) empty() bool { return t == nil || len(t.old) == 0 }

// preflight looks for containers named in st that another compose project owns,
// and named volumes that would start empty because their data sits under that
// project's prefix. A docker that can't be asked returns nil: compose will say.
func (g *globals) preflight(ctx context.Context, st *workspace.Stack) *takeover {
	if st.Resolved == nil {
		return nil
	}
	bin := g.dockerBin()
	cs, err := dockerJSON[dockerContainer](ctx, bin, "ps", "-a", "--format", "{{json .}}")
	if err != nil {
		return nil
	}
	t := &takeover{project: st.Resolved.Name}
	byName := map[string]dockerContainer{}
	for _, c := range cs {
		for _, n := range strings.Split(c.Names, ",") {
			byName[strings.TrimPrefix(strings.TrimSpace(n), "/")] = c
		}
	}
	olds := map[string]bool{}
	for _, name := range st.ServiceOrder {
		svc, ok := st.Resolved.Services[name]
		if !ok || svc.ContainerName == "" {
			continue
		}
		c, ok := byName[svc.ContainerName]
		if !ok {
			continue
		}
		p := label(c.Labels, "com.docker.compose.project")
		if p == t.project {
			continue
		}
		if p == "" {
			p = "(not compose)"
		}
		olds[p] = true
		t.containers = append(t.containers, fmt.Sprintf("%s (project %s, %s)", svc.ContainerName, p, c.State))
	}
	for p := range olds {
		t.old = append(t.old, p)
	}
	sort.Strings(t.old)
	if len(t.old) == 0 {
		return t
	}
	vs, err := dockerJSON[dockerVolume](ctx, bin, "volume", "ls", "--format", "{{json .}}")
	if err != nil {
		return t
	}
	have := map[string]bool{}
	for _, v := range vs {
		have[v.Name] = true
	}
	keys := make([]string, 0, len(st.Resolved.Volumes))
	for k := range st.Resolved.Volumes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		vol := st.Resolved.Volumes[k]
		if bool(vol.External) || vol.Name != t.project+"_"+k || have[vol.Name] {
			continue // pinned, external, or already there under the new name
		}
		for _, v := range vs {
			if label(v.Labels, "com.docker.compose.volume") == k && olds[label(v.Labels, "com.docker.compose.project")] {
				t.volumes = append(t.volumes, takeoverVolume{key: k, old: v.Name, new: vol.Name})
			}
		}
	}
	return t
}

func (t *takeover) report(w interface{ Write([]byte) (int, error) }, stack string) {
	ui.PrintLevel(w, ui.LevelError, fmt.Sprintf("ERROR %s compose/project-renamed project is now %s, but %s still runs as project %s:",
		stack, t.project, strings.Join(t.containers, ", "), strings.Join(t.old, ", ")))
	for _, v := range t.volumes {
		ui.PrintLevel(w, ui.LevelError, fmt.Sprintf("  volume %s would start empty as %s; its data is in %s", v.key, v.new, v.old))
	}
	fmt.Fprintf(w, "%s: run 'stacks adopt %s' to take down the old project (volumes kept) and pin the volume names\n", stack, stack)
}

func newAdopt(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "adopt <stack>...",
		Short: "Move a stack whose compose project name changed off its old project",
		Long: `When a stack's project name changes (a name: added or edited, a directory renamed),
its running containers still belong to the old project, and up fails on container
names already in use. adopt takes the old project down (never with -v: volumes
are kept), and pins each named volume whose data is under the old project's
prefix with a name: in the compose file, so the stack keeps its data. Then run
stacks up. It shows the file diff and asks before doing anything.`,
		Args:              cobra.MinimumNArgs(1),
		ValidArgsFunction: g.completeStacks(nil, false, false),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			w, err := g.load(ctx)
			if err != nil {
				return err
			}
			out, errw := cmd.OutOrStdout(), stderr(cmd)
			var rs results
			for _, name := range args {
				st := w.Get(name)
				if st == nil || st.File == "" {
					fmt.Fprintf(errw, "no stack named %s\n", name)
					rs.add(name, "failed")
					continue
				}
				t := g.preflight(ctx, st)
				if t.empty() {
					fmt.Fprintf(out, "%s: nothing to adopt (no container it names belongs to another project)\n", name)
					rs.add(name, "unchanged")
					continue
				}
				data, err := os.ReadFile(st.File)
				if err != nil {
					return err
				}
				pinned := data
				for _, v := range t.volumes {
					if pinned, err = yamledit.SetVolumeName(pinned, v.key, v.old); err != nil {
						fmt.Fprintf(errw, "%s: %v\n", name, err)
						rs.add(name, "failed")
						break
					}
				}
				if err != nil {
					continue
				}
				fmt.Fprintf(out, "%s: take down project %s (volumes kept)\n", name, strings.Join(t.old, ", "))
				if string(pinned) != string(data) {
					showDiff(out, st.File, data, pinned)
				}
				if !g.yes {
					ok, err := ui.Confirm("Adopt " + name + "?")
					if errors.Is(err, ui.ErrNoTTY) {
						return fmt.Errorf("no terminal to ask; pass --yes")
					}
					if err != nil || !ok {
						rs.add(name, "skipped")
						continue
					}
				}
				if string(pinned) != string(data) {
					if err := writeKeepMode(st.File, pinned); err != nil {
						return err
					}
				}
				failed := false
				for _, p := range t.old {
					if p == "(not compose)" {
						fmt.Fprintf(errw, "%s: a container it names isn't from compose; remove it by hand (docker rm)\n", name)
						failed = true
						continue
					}
					if err := g.compose(cmd).Run(ctx, "", "-p", p, "down"); err != nil {
						failed = true
					}
				}
				if failed {
					rs.add(name, "failed")
					continue
				}
				fmt.Fprintf(out, "%s: adopted; run stacks up %s\n", name, name)
				rs.add(name, "ok")
			}
			rs.print(errw)
			return rs.err()
		},
	}
}
