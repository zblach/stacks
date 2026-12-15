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
// Change it (apply --fix pins name: to the stack) and the containers that
// are running belong to the old project: up then dies on "container name already
// in use", and named volumes come back empty under the new prefix. Preflight
// catches that before compose does; apply offers to take the stack over.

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
	data       []byte // the compose file, and as a takeover would write it
	pinned     []byte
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
}

// planTakeover shows how apply would move a stack whose compose project name
// changed (a name: added or edited, a directory renamed) off its old project:
// the old project down (never with -v: volumes are kept), and each named volume
// whose data sits under the old project's prefix pinned with a name:, so the
// stack keeps its data. It fills t.pinned with the file as it would be written.
func (g *globals) planTakeover(cmd *cobra.Command, st *workspace.Stack, t *takeover) error {
	t.report(stderr(cmd), st.Name)
	data, err := os.ReadFile(st.File)
	if err != nil {
		return err
	}
	t.data, t.pinned = data, data
	for _, v := range t.volumes {
		if t.pinned, err = yamledit.SetVolumeName(t.pinned, v.key, v.old); err != nil {
			return err
		}
	}
	if string(t.pinned) != string(data) {
		showDiff(cmd.OutOrStdout(), st.File, data, t.pinned)
	}
	return nil
}

// takeOver carries out a planned takeover, once apply's plan was agreed to.
func (g *globals) takeOver(cmd *cobra.Command, st *workspace.Stack, t *takeover) error {
	if string(t.pinned) != string(t.data) {
		if err := writeKeepMode(st.File, t.pinned); err != nil {
			return err
		}
	}
	for _, p := range t.old {
		if p == "(not compose)" {
			return errors.New("a container it names isn't from compose; remove it by hand (docker rm)")
		}
		if err := g.compose(cmd).Run(cmd.Context(), "", "-p", p, "down"); err != nil {
			return err
		}
	}
	return nil
}
