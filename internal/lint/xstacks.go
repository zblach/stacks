package lint

import (
	"sort"
	"strings"

	"github.com/zblach/stacks/internal/workspace"
)

// Core x-stacks keys, owned by stacks itself rather than a ruleset.
var (
	coreStackKeys   = map[string]bool{"disabled": true, "lint": true}
	coreServiceKeys = map[string]bool{"lint": true, "update": true}
)

// unknownKeys reports x-stacks keys nothing owns: not core, not declared by an
// active ruleset. A disabled ruleset's keys are unknown too, so a stale setting
// can't hide. ERROR, and not ignorable: a typo would otherwise switch a check off.
func unknownKeys(set *Set, m *Model, active func(ruleset string) bool) []Finding {
	owned := func(k string) (bool, string) {
		rs, ok := set.XStacks[k]
		if !ok {
			return false, ""
		}
		return active(rs), rs
	}
	var out []Finding
	check := func(st *workspace.Stack, svc string, raw map[string]any, core map[string]bool, base []string) {
		keys := make([]string, 0, len(raw))
		for k := range raw {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if core[k] {
				continue
			}
			ok, rs := owned(k)
			if ok {
				continue
			}
			msg := "unknown key " + k
			if rs != "" {
				msg += " (owned by ruleset " + rs + ", which is disabled)"
			} else if known := knownKeys(set, core, svc != ""); known != "" {
				msg += " (known: " + known + ")"
			}
			out = append(out, Finding{Level: workspace.Error, Rule: "x-stacks/unknown-key", Stack: st.Name, Service: svc,
				Pos: st.Source.KeyPos(append(base, k)...), Message: "x-stacks: " + msg})
		}
	}
	for _, sm := range m.Stacks {
		st := sm.Stack
		if st.Source == nil {
			continue
		}
		check(st, "", st.Settings.Raw, coreStackKeys, []string{"x-stacks"})
		for _, svc := range st.ServiceOrder {
			check(st, svc, st.ServiceSettings[svc].Raw, coreServiceKeys, []string{"services", svc, "x-stacks"})
		}
	}
	return out
}

func knownKeys(set *Set, core map[string]bool, service bool) string {
	var ks []string
	for k := range core {
		ks = append(ks, k)
	}
	if service { // ruleset-owned keys are all service-level
		for k := range set.XStacks {
			ks = append(ks, k)
		}
	}
	sort.Strings(ks)
	return strings.Join(ks, ", ")
}
