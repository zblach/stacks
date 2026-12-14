package fix

import (
	"strings"

	"go.yaml.in/yaml/v3"
)

func index(m *yaml.Node, key string) int {
	if m == nil || m.Kind != yaml.MappingNode {
		return -1
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i
		}
	}
	return -1
}

func get(m *yaml.Node, key string) (*yaml.Node, *yaml.Node) {
	if i := index(m, key); i >= 0 {
		return m.Content[i], m.Content[i+1]
	}
	return nil, nil
}

func set(m *yaml.Node, key string, v *yaml.Node) {
	if i := index(m, key); i >= 0 {
		m.Content[i+1] = v
		return
	}
	m.Content = append(m.Content, scalar(key), v)
}

// setFirst sets key as the map's first entry.
func setFirst(m *yaml.Node, key string, v *yaml.Node) {
	del(m, key)
	m.Content = append([]*yaml.Node{scalar(key), v}, m.Content...)
}

// setBefore inserts key just before another key, or at the start.
func setBefore(m *yaml.Node, key string, v *yaml.Node, before string) {
	if index(m, key) >= 0 {
		set(m, key, v)
		return
	}
	i := index(m, before)
	if i < 0 {
		i = 0
	}
	m.Content = append(m.Content[:i], append([]*yaml.Node{scalar(key), v}, m.Content[i:]...)...)
}

// setAfter inserts key just after another key (and after anything already
// inserted there), or at the end.
func setAfter(m *yaml.Node, key string, v *yaml.Node, after ...string) {
	if index(m, key) >= 0 {
		set(m, key, v)
		return
	}
	i := -1
	for _, a := range after {
		if j := index(m, a); j > i {
			i = j
		}
	}
	if i < 0 {
		m.Content = append(m.Content, scalar(key), v)
		return
	}
	i += 2
	m.Content = append(m.Content[:i], append([]*yaml.Node{scalar(key), v}, m.Content[i:]...)...)
}

func del(m *yaml.Node, key string) {
	if i := index(m, key); i >= 0 {
		m.Content = append(m.Content[:i], m.Content[i+2:]...)
	}
}

func keys(m *yaml.Node) []string {
	var out []string
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		out = append(out, m.Content[i].Value)
	}
	return out
}

func scalar(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s} }

func boolean(b bool) *yaml.Node {
	v := "false"
	if b {
		v = "true"
	}
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: v}
}

func flowList(items ...string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
	for _, s := range items {
		n.Content = append(n.Content, scalar(s))
	}
	return n
}

func hasScalar(n *yaml.Node, s string) bool {
	for _, c := range n.Content {
		if c.Value == s {
			return true
		}
	}
	return false
}

func hasScalarPrefix(n *yaml.Node, p string) bool {
	for _, c := range n.Content {
		if strings.HasPrefix(c.Value, p) {
			return true
		}
	}
	return false
}

// each visits environment entries, map or list form. For list entries the value
// node is a detached copy; changes are written back.
func each(env *yaml.Node, fn func(key string, val *yaml.Node)) {
	switch env.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(env.Content); i += 2 {
			fn(env.Content[i].Value, env.Content[i+1])
		}
	case yaml.SequenceNode:
		for _, e := range env.Content {
			k, v, ok := strings.Cut(e.Value, "=")
			if !ok {
				fn(k, nil)
				continue
			}
			val := scalar(v)
			fn(k, val)
			if val.Value != v {
				e.Value = k + "=" + val.Value
			}
		}
	}
}

// setEnv adds KEY=value to environment in whichever form it uses.
func setEnv(svc *yaml.Node, key, value string) {
	_, env := get(svc, "environment")
	switch {
	case env == nil:
		env = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		set(svc, "environment", env)
		set(env, key, scalar(value))
	case env.Kind == yaml.MappingNode:
		set(env, key, scalar(value))
	case env.Kind == yaml.SequenceNode:
		env.Content = append(env.Content, scalar(key+"="+value))
	}
}

// addNetwork attaches a service to a network. A service on no networks was on
// default, so it stays there too.
func addNetwork(svc *yaml.Node, net string) {
	_, nets := get(svc, "networks")
	switch {
	case nets == nil:
		set(svc, "networks", flowList("default", net))
	case nets.Kind == yaml.SequenceNode:
		if !hasScalar(nets, net) {
			nets.Content = append(nets.Content, scalar(net))
		}
	case nets.Kind == yaml.MappingNode:
		if index(nets, net) < 0 {
			set(nets, net, &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle})
		}
	}
}

func topNetwork(root *yaml.Node, key string, def *yaml.Node) {
	_, nets := get(root, "networks")
	if nets == nil || nets.Kind != yaml.MappingNode {
		nets = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		set(root, "networks", nets)
	}
	if index(nets, key) < 0 {
		set(nets, key, def)
	}
}

// normalizeLabels turns list-form labels into a map of strings.
func normalizeLabels(svc *yaml.Node) {
	_, l := get(svc, "labels")
	if l == nil || l.Kind != yaml.SequenceNode {
		return
	}
	m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for _, e := range l.Content {
		k, v, _ := strings.Cut(e.Value, "=")
		set(m, k, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v, LineComment: e.LineComment})
	}
	*l = *m
}

// blockStyle makes maps block style, so a sample written as {image: x} doesn't
// encode as one flow line once keys are added. Short lists stay as they are.
func blockStyle(n *yaml.Node) {
	if n.Kind == yaml.MappingNode {
		if n.Style == yaml.FlowStyle && len(n.Content) == 0 {
			return
		}
		n.Style = 0
	}
	for _, c := range n.Content {
		blockStyle(c)
	}
}

func clone(n *yaml.Node) *yaml.Node {
	if n == nil {
		return nil
	}
	c := *n
	c.Content = nil
	for _, x := range n.Content {
		c.Content = append(c.Content, clone(x))
	}
	return &c
}

func hasAliases(n *yaml.Node) bool {
	if n.Kind == yaml.AliasNode || n.Anchor != "" {
		return true
	}
	for _, c := range n.Content {
		if hasAliases(c) {
			return true
		}
	}
	return false
}

// explode copies n with every alias replaced by its target and <<: merges applied
// (explicit keys win over merged ones).
func explode(n *yaml.Node) *yaml.Node {
	switch n.Kind {
	case yaml.AliasNode:
		return explode(n.Alias)
	case yaml.MappingNode:
		out := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", HeadComment: n.HeadComment, LineComment: n.LineComment}
		var merges []*yaml.Node
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == "<<" {
				v := explode(n.Content[i+1])
				if v.Kind == yaml.SequenceNode {
					merges = append(merges, v.Content...)
				} else {
					merges = append(merges, v)
				}
				continue
			}
			k := clone(n.Content[i])
			k.Anchor = ""
			out.Content = append(out.Content, k, explode(n.Content[i+1]))
		}
		for _, m := range merges {
			for i := 0; i+1 < len(m.Content); i += 2 {
				if index(out, m.Content[i].Value) < 0 {
					out.Content = append(out.Content, clone(m.Content[i]), clone(m.Content[i+1]))
				}
			}
		}
		return out
	default:
		c := *n
		c.Anchor = ""
		c.Content = nil
		for _, x := range n.Content {
			c.Content = append(c.Content, explode(x))
		}
		return &c
	}
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}
