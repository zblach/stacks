package lint

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/zblach/stacks/internal/workspace"
	"go.yaml.in/yaml/v3"
)

// Compose release whose loader (compose-go v2.17.0) stacks validates with. Bump
// both together: go.mod's compose-go and this floor.
const (
	ComposeFloor = "5.8.0"
	loaderNote   = "compose-go v2.17.0"
)

// hostVersion warns when the configured compose is older than the loader stacks
// lints with: a file can lint clean and still be refused (or read differently) on
// the host. An empty version (compose not found, or not asked) reports nothing.
func hostVersion(v string) []Finding {
	if v == "" {
		return nil
	}
	if versionLess(v, ComposeFloor) {
		return []Finding{{Level: workspace.Warn, Rule: "compose/host-version", Stack: "*",
			Message: fmt.Sprintf("compose %s is older than %s (the loader stacks validates with, %s); a file that lints clean can still fail on this host. Set compose.command to a newer one", v, ComposeFloor, loaderNote)}}
	}
	return nil
}

// versionLess compares dotted versions numerically, ignoring a leading v and any
// -suffix.
func versionLess(a, b string) bool {
	pa, pb := vparts(a), vparts(b)
	for i := 0; i < len(pa) || i < len(pb); i++ {
		x, y := 0, 0
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			return x < y
		}
	}
	return false
}

func vparts(v string) []int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	v, _, _ = strings.Cut(v, "-")
	v, _, _ = strings.Cut(v, "+")
	var out []int
	for _, p := range strings.Split(v, ".") {
		n, _ := strconv.Atoi(p)
		out = append(out, n)
	}
	return out
}

// hostFeatures are Compose file features newer than some Compose releases. A file
// that uses one is refused by an older compose ("Additional property ... is not
// allowed"), so on such a host it's an ERROR and up stops before compose does.
var hostFeatures = []struct {
	path []string // under a service; "" first element: top level
	tag  string   // a YAML tag instead of a key
	min  string
	what string
}{
	{path: []string{"healthcheck", "start_interval"}, min: "2.20.2", what: "healthcheck.start_interval"},
	{path: []string{"", "include"}, min: "2.20.0", what: "top-level include"},
	{path: []string{"env_file", "*", "required"}, min: "2.24.0", what: "env_file required"},
	{tag: "!reset", min: "2.24.0", what: "the !reset tag"},
	{tag: "!override", min: "2.24.4", what: "the !override tag"},
}

// hostUnsupported reports each use of a feature the configured compose (version v)
// is too old for. Unknown version: nothing.
func hostUnsupported(m *Model, v string) []Finding {
	if v == "" {
		return nil
	}
	var out []Finding
	for _, sm := range m.Stacks {
		st := sm.Stack
		if st.Source == nil {
			continue
		}
		for _, feat := range hostFeatures {
			if !versionLess(v, feat.min) {
				continue
			}
			msg := func() string {
				return fmt.Sprintf("%s needs compose %s or newer; this host's compose is %s, so it refuses the file. Drop it, or set compose.command to a newer compose", feat.what, feat.min, v)
			}
			switch {
			case feat.tag != "":
				if line := tagLine(st.Source.Node(), feat.tag); line > 0 {
					out = append(out, Finding{Level: workspace.Error, Rule: "compose/host-unsupported", Stack: st.Name, Pos: workspace.Pos{Line: line}, Message: msg()})
				}
			case feat.path[0] == "":
				if st.Source.Node(feat.path[1:]...) != nil {
					out = append(out, Finding{Level: workspace.Error, Rule: "compose/host-unsupported", Stack: st.Name, Pos: st.Source.KeyPos(feat.path[1:]...), Message: msg()})
				}
			default:
				for _, svc := range st.ServiceOrder {
					base := append([]string{"services", svc}, feat.path...)
					if pos, ok := findPath(st.Source, base); ok {
						out = append(out, Finding{Level: workspace.Error, Rule: "compose/host-unsupported", Stack: st.Name, Service: svc, Pos: pos, Message: msg()})
					}
				}
			}
		}
	}
	return out
}

// findPath looks up a key path where "*" matches any list item.
func findPath(src *workspace.Source, path []string) (workspace.Pos, bool) {
	for i, p := range path {
		if p != "*" {
			continue
		}
		n := src.Node(path[:i]...)
		if n == nil {
			return workspace.Pos{}, false
		}
		for _, item := range n.Content {
			if item.Kind != yaml.MappingNode {
				continue
			}
			for j := 0; j+1 < len(item.Content); j += 2 {
				if item.Content[j].Value == path[i+1] {
					return workspace.Pos{Line: item.Content[j].Line, Col: item.Content[j].Column}, true
				}
			}
		}
		return workspace.Pos{}, false
	}
	if src.Node(path...) == nil {
		return workspace.Pos{}, false
	}
	return src.KeyPos(path...), true
}

func tagLine(n *yaml.Node, tag string) int {
	if n == nil {
		return 0
	}
	if n.Tag == tag {
		return n.Line
	}
	for _, c := range n.Content {
		if l := tagLine(c, tag); l > 0 {
			return l
		}
	}
	return 0
}
