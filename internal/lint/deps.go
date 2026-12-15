package lint

import (
	"strconv"
	"strings"

	"github.com/zblach/stacks/internal/deps"
	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/workspace"
)

// depFindings checks the stack dependency graph: declarations that name no stack
// or the stack itself, cycles, and enabled stacks that need a disabled one.
func depFindings(w *workspace.Workspace, f *facts.Facts) []Finding {
	g, probs := deps.Build(w, f)
	var out []Finding
	for _, p := range probs {
		msg := "x-stacks.depends_on names " + p.To + ", which is no stack in " + w.Root
		rule := "x-stacks/depends-unknown"
		if p.Kind == "self" {
			rule, msg = "x-stacks/depends-self", "x-stacks.depends_on names this stack; order services inside it with Compose's own depends_on"
		}
		out = append(out, Finding{Level: workspace.Error, Rule: rule, Stack: p.Stack, Pos: p.Pos, Message: msg})
	}
	var all []string
	byName := map[string]*workspace.Stack{}
	for _, st := range w.Stacks {
		all = append(all, st.Name)
		byName[st.Name] = st
	}
	if c := g.Cycle(all); c != nil {
		out = append(out, Finding{Level: workspace.Error, Rule: "x-stacks/depends-cycle", Stack: "*",
			Message: "stacks depend on each other in a loop: " + strings.Join(c, " -> ") + "; set required: false on one edge in x-stacks.depends_on"})
	}
	for _, e := range g.Edges {
		from, to := byName[e.From], byName[e.To]
		if from == nil || to == nil || !from.Enabled() || to.Enabled() {
			continue
		}
		f := Finding{Level: workspace.Error, Rule: "x-stacks/depends-disabled", Stack: e.From, Pos: e.Pos,
			Message: "needs " + e.To + ", which is disabled" + because(e) + "; enable it, disable this stack too, or mark the edge required: false"}
		if !e.Required {
			f.Level = workspace.Warn
			f.Message = "uses " + e.To + ", which is disabled" + because(e) + " (not required; it runs without it)"
		}
		out = append(out, f)
	}
	return out
}

func because(e deps.Edge) string {
	if len(e.Because) == 0 {
		return ""
	}
	b := e.Because[0]
	if n := len(e.Because) - 1; n > 0 {
		b += " and " + plural(n, "more")
	}
	return " (" + b + ")"
}

func plural(n int, s string) string { return strconv.Itoa(n) + " " + s }
