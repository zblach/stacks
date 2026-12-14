package lint

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/zblach/stacks/internal/workspace"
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
