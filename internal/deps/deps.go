// Package deps is the stack dependency graph: which stacks need which, for the order
// apply brings them up in and for what disable must not pull out from under
// another stack. Edges are named, never ranked: each one points at a real stack,
// and an inferred one records the reference it came from. Most edges are inferred
// from references (a router using a middleware another stack defines, a container
// name, a URL host); x-stacks.depends_on adds edges or overrides inferred ones.
package deps

import (
	"sort"
	"strings"

	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/workspace"
)

// Edge is "From needs To".
type Edge struct {
	From, To  string
	Condition string // workspace.StackStarted or workspace.StackHealthy
	Required  bool
	Declared  bool          // from x-stacks.depends_on
	Pos       workspace.Pos // of the declaration
	Because   []string      // the references behind an inferred edge
}

// Graph is every edge between stacks in a workspace.
type Graph struct {
	Edges []Edge
	from  map[string][]int
	to    map[string][]int
}

// Problem is something wrong with a declaration: an unknown or self reference.
type Problem struct {
	Stack, To, Kind string // Kind: unknown | self
	Pos             workspace.Pos
}

// Build derives the graph. Declared edges replace inferred ones to the same stack.
func Build(w *workspace.Workspace, f *facts.Facts) (*Graph, []Problem) {
	stacks := map[string]bool{}
	for _, st := range w.Stacks {
		stacks[st.Name] = true
	}
	owner := owners(w, f)
	type key struct{ from, to string }
	edges := map[key]*Edge{}
	var order []key
	add := func(k key, e *Edge) {
		if _, ok := edges[k]; !ok {
			order = append(order, k)
		}
		edges[k] = e
	}
	for _, r := range facts.Edges(w, f) {
		from, _, _ := strings.Cut(r.From, "/")
		to := owner.of(r)
		if to == "" || to == from {
			continue
		}
		k := key{from, to}
		why := r.From + " " + r.Kind + " " + r.To
		if e, ok := edges[k]; ok {
			e.Because = append(e.Because, why)
			e.Required = e.Required || r.Exact
			continue
		}
		add(k, &Edge{From: from, To: to, Condition: workspace.StackHealthy, Required: r.Exact, Because: []string{why}})
	}
	var probs []Problem
	for _, st := range w.Stacks {
		names := make([]string, 0, len(st.Settings.DependsOn))
		for n := range st.Settings.DependsOn {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, to := range names {
			d := st.Settings.DependsOn[to]
			pos := workspace.Pos{}
			if st.Source != nil {
				pos = st.Source.KeyPos("x-stacks", "depends_on", to)
			}
			switch {
			case to == st.Name:
				probs = append(probs, Problem{st.Name, to, "self", pos})
				continue
			case !stacks[to]:
				probs = append(probs, Problem{st.Name, to, "unknown", pos})
				continue
			}
			k := key{st.Name, to}
			e := &Edge{From: st.Name, To: to, Condition: d.Condition, Required: d.Required, Declared: true, Pos: pos}
			if old, ok := edges[k]; ok {
				e.Because = old.Because
			}
			add(k, e)
		}
	}
	g := &Graph{from: map[string][]int{}, to: map[string][]int{}}
	sort.SliceStable(order, func(i, j int) bool {
		if order[i].from != order[j].from {
			return order[i].from < order[j].from
		}
		return order[i].to < order[j].to
	})
	for _, k := range order {
		g.Edges = append(g.Edges, *edges[k])
		i := len(g.Edges) - 1
		g.from[k.from] = append(g.from[k.from], i)
		g.to[k.to] = append(g.to[k.to], i)
	}
	return g, probs
}

// Needs lists the edges out of stack (what it depends on).
func (g *Graph) Needs(stack string) []Edge { return g.pick(g.from[stack]) }

// NeededBy lists the edges into stack (what depends on it).
func (g *Graph) NeededBy(stack string) []Edge { return g.pick(g.to[stack]) }

func (g *Graph) pick(is []int) []Edge {
	var out []Edge
	for _, i := range is {
		out = append(out, g.Edges[i])
	}
	return out
}

// Order sorts stacks so each comes after everything it needs (among the given
// stacks; edges to others are ignored), ties broken by name. A cycle returns the
// stacks on it, in order, and no order.
func (g *Graph) Order(stacks []string) ([]string, []string) {
	in := map[string]bool{}
	for _, s := range stacks {
		in[s] = true
	}
	const (
		unseen = iota
		active
		done
	)
	state := map[string]int{}
	var out, path []string
	var cycle []string
	var visit func(string) bool
	visit = func(s string) bool {
		switch state[s] {
		case done:
			return true
		case active:
			for i, p := range path {
				if p == s {
					cycle = append(append([]string{}, path[i:]...), s)
				}
			}
			return false
		}
		state[s] = active
		path = append(path, s)
		for _, e := range g.Needs(s) {
			if in[e.To] && !visit(e.To) {
				return false
			}
		}
		path = path[:len(path)-1]
		state[s] = done
		out = append(out, s)
		return true
	}
	sorted := append([]string{}, stacks...)
	sort.Strings(sorted)
	for _, s := range sorted {
		if !visit(s) {
			return nil, cycle
		}
	}
	return out, nil
}

// Cycle returns the stacks on one dependency cycle among stacks, or nil.
func (g *Graph) Cycle(stacks []string) []string {
	_, c := g.Order(stacks)
	return c
}

// Dependents is every stack that needs stack through required edges, transitively.
func (g *Graph) Dependents(stack string) []string {
	seen := map[string]bool{stack: true}
	queue := []string{stack}
	var out []string
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		for _, e := range g.NeededBy(s) {
			if e.Required && !seen[e.From] {
				seen[e.From] = true
				out = append(out, e.From)
				queue = append(queue, e.From)
			}
		}
	}
	sort.Strings(out)
	return out
}

// owners maps a reference to the stack that defines what it names.
type ownerIndex struct {
	middleware, network, container, service map[string]string
}

func owners(w *workspace.Workspace, f *facts.Facts) ownerIndex {
	o := ownerIndex{map[string]string{}, map[string]string{}, map[string]string{}, map[string]string{}}
	for ref, mw := range f.Middlewares {
		o.middleware[ref] = mw.Stack
	}
	ambiguous := map[string]bool{}
	set := func(m map[string]string, k, stack string) {
		if prev, ok := m[k]; ok && prev != stack {
			ambiguous[k] = true
		}
		m[k] = stack
	}
	for _, s := range f.Services {
		if s.ContainerName != "" {
			set(o.container, strings.ToLower(s.ContainerName), s.Stack)
		}
		set(o.service, strings.ToLower(s.Name), s.Stack)
	}
	for _, st := range w.Stacks {
		if st.Resolved == nil {
			continue
		}
		for _, n := range st.Resolved.Networks {
			if !bool(n.External) && n.Name != "" {
				set(o.network, n.Name, st.Name)
			}
		}
	}
	for k := range ambiguous { // a name two stacks claim points at neither
		delete(o.container, k)
		delete(o.service, k)
		delete(o.network, k)
	}
	return o
}

func (o ownerIndex) of(r facts.Edge) string {
	switch r.Kind {
	case "middleware":
		return o.middleware[r.To]
	case "network":
		return o.network[r.To]
	case "container", "url-host":
		if s := o.container[r.To]; s != "" {
			return s
		}
		if r.Kind == "url-host" {
			return o.service[r.To]
		}
	}
	return ""
}
