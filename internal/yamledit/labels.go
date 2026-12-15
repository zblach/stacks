package yamledit

import (
	"fmt"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Label edits are line edits placed by the YAML tree, like SetImage: the rest of the
// file keeps its exact bytes, comments included. Both label styles are handled
// (a map of key: value, or a list of key=value), and an edit keeps the style it
// finds. A new label goes where fmt would sort it, so a following fmt is a no-op.

// Label is one entry of a service's labels block.
type Label struct {
	Key, Value string
	first      int  // 0-based first line, head comment included
	last       int  // 0-based last line
	keyLine    int  // 0-based line of the key (or list item)
	col        int  // 0-based column of the key (map) or item scalar (list)
	list       bool // list style: "- key=value"
	multi      bool // value spans lines: not edited in place
}

type labelsBlock struct {
	svcKey, svc *yaml.Node
	key, node   *yaml.Node // the "labels:" key and its value; nil when absent
	entries     []Label
	list        bool
}

func labelsOf(data []byte, service string) (*labelsBlock, error) {
	root, err := parse(data)
	if err != nil {
		return nil, err
	}
	_, svcs := get(root, "services")
	sk, sv := get(svcs, service)
	if sv == nil || sv.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("no service %s", service)
	}
	b := &labelsBlock{svcKey: sk, svc: sv}
	b.key, b.node = get(sv, "labels")
	if b.node == nil {
		return b, nil
	}
	ls := lines(data)
	switch b.node.Kind {
	case yaml.MappingNode:
		if b.node.Style&yaml.FlowStyle != 0 {
			return nil, fmt.Errorf("%s: labels is a flow map; edit it by hand", service)
		}
		for i := 0; i+1 < len(b.node.Content); i += 2 {
			k, v := b.node.Content[i], b.node.Content[i+1]
			b.entries = append(b.entries, Label{Key: k.Value, Value: v.Value, keyLine: k.Line - 1, col: k.Column - 1,
				multi: v.Line != k.Line || v.Kind != yaml.ScalarNode || v.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0})
		}
	case yaml.SequenceNode:
		if b.node.Style&yaml.FlowStyle != 0 {
			return nil, fmt.Errorf("%s: labels is a flow list; edit it by hand", service)
		}
		b.list = true
		for _, e := range b.node.Content {
			k, v, _ := strings.Cut(e.Value, "=")
			b.entries = append(b.entries, Label{Key: strings.TrimSpace(k), Value: v, keyLine: e.Line - 1, col: e.Column - 1, list: true,
				multi: e.Kind != yaml.ScalarNode || e.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0})
		}
	default:
		return nil, fmt.Errorf("%s: labels is neither a map nor a list", service)
	}
	// Spans: an entry runs from its head comment to the line before the next one's.
	for i := range b.entries {
		e := &b.entries[i]
		e.first = e.keyLine
		for e.first > 0 && isComment(ls[e.first-1]) && indentOf(ls[e.first-1]) >= indentOf(ls[e.keyLine]) {
			e.first--
		}
		if !e.multi {
			e.last = e.keyLine
		}
	}
	for i := range b.entries {
		e := &b.entries[i]
		if !e.multi {
			continue
		}
		end := len(ls) - 1
		if i+1 < len(b.entries) {
			end = b.entries[i+1].first - 1
		} else {
			end = blockEnd(ls, e.keyLine, indentOf(ls[e.keyLine]))
		}
		e.last = end
	}
	return b, nil
}

// blockEnd is the last line of the block starting at line start: following lines
// indented deeper than indent, trailing blanks and comments excluded.
func blockEnd(ls []string, start, indent int) int {
	end := start
	for i := start + 1; i < len(ls); i++ {
		t := strings.TrimSpace(ls[i])
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if indentOf(ls[i]) <= indent {
			break
		}
		end = i
	}
	return end
}

func isComment(l string) bool { return strings.HasPrefix(strings.TrimSpace(l), "#") }

func indentOf(l string) int { return len(l) - len(strings.TrimLeft(l, " ")) }

// Labels returns a service's labels in file order.
func Labels(data []byte, service string) ([]Label, error) {
	b, err := labelsOf(data, service)
	if err != nil {
		return nil, err
	}
	return b.entries, nil
}

// Scalar renders s the way fmt's encoder would, so edits and fmt agree.
func Scalar(s string) string {
	out, err := yaml.Marshal(&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s})
	if err != nil || strings.Count(strings.TrimRight(string(out), "\n"), "\n") > 0 {
		return jsonQuote(s)
	}
	return strings.TrimRight(string(out), "\n")
}

func jsonQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// scalarEnd is the byte offset just past the scalar starting at col in line:
// the closing quote, or the end of a plain scalar (before " #" or the newline).
func scalarEnd(line string, col int) int {
	body := strings.TrimRight(line, "\r\n")
	if col >= len(body) {
		return len(body)
	}
	switch body[col] {
	case '"':
		for i := col + 1; i < len(body); i++ {
			if body[i] == '\\' {
				i++
				continue
			}
			if body[i] == '"' {
				return i + 1
			}
		}
	case '\'':
		for i := col + 1; i < len(body); i++ {
			if body[i] == '\'' {
				if i+1 < len(body) && body[i+1] == '\'' {
					i++
					continue
				}
				return i + 1
			}
		}
	default:
		if i := strings.Index(body[col:], " #"); i >= 0 {
			return col + len(strings.TrimRight(body[col:col+i], " "))
		}
		return col + len(strings.TrimRight(body[col:], " "))
	}
	return len(body)
}

func (e Label) render(key, value string, indent int) string {
	pad := strings.Repeat(" ", indent)
	if e.list {
		return pad + "- " + Scalar(key+"="+value) + "\n"
	}
	return pad + Scalar(key) + ": " + Scalar(value) + "\n"
}

// SetLabel sets a label, keeping a present key in place (and its comments) and
// adding a missing one where fmt would sort it. A service with no labels gets a
// map-style block at its end.
func SetLabel(data []byte, service, key, value string) ([]byte, error) {
	b, err := labelsOf(data, service)
	if err != nil {
		return nil, err
	}
	ls := lines(data)
	for _, e := range b.entries {
		if e.Key != key {
			continue
		}
		if e.Value == value {
			return data, nil
		}
		if e.multi {
			return nil, fmt.Errorf("%s: label %s spans lines; set it by hand", service, key)
		}
		l := ls[e.keyLine]
		if e.list {
			end := scalarEnd(l, e.col)
			ls[e.keyLine] = l[:e.col] + Scalar(key+"="+value) + l[end:]
		} else {
			root, _ := parse(data)
			_, svcs := get(root, "services")
			_, sv := get(svcs, service)
			_, lv := get(sv, "labels")
			_, v := get(lv, key)
			c := v.Column - 1
			ls[e.keyLine] = l[:c] + Scalar(value) + l[scalarEnd(l, c):]
		}
		return []byte(strings.Join(ls, "")), nil
	}
	if b.node == nil {
		indent := b.svc.Content[0].Column - 1
		at := lastLine(b.svc) + 1
		block := []string{strings.Repeat(" ", indent) + "labels:\n", Label{}.render(key, value, indent+2)}
		ls = insertLines(ls, at, block...)
		return []byte(strings.Join(ls, "")), nil
	}
	if len(b.entries) == 0 {
		return nil, fmt.Errorf("%s: labels is empty; add the first one by hand", service)
	}
	indent := b.entries[0].col
	if b.list {
		indent = indentOf(ls[b.entries[0].keyLine])
	}
	proto := Label{list: b.list}
	at := b.entries[len(b.entries)-1].last + 1
	for _, e := range b.entries {
		if e.Key > key {
			at = e.first
			break
		}
	}
	ls = insertLines(ls, at, proto.render(key, value, indent))
	return []byte(strings.Join(ls, "")), nil
}

// RemoveLabels deletes every label for which match is true, with its head comment.
// When none are left, the labels key goes too. It returns the keys removed.
func RemoveLabels(data []byte, service string, match func(key string) bool) ([]byte, []string, error) {
	b, err := labelsOf(data, service)
	if err != nil {
		return nil, nil, err
	}
	var removed []string
	drop := map[int]bool{}
	for _, e := range b.entries {
		if !match(e.Key) {
			continue
		}
		removed = append(removed, e.Key)
		for i := e.first; i <= e.last; i++ {
			drop[i] = true
		}
	}
	if len(removed) == 0 {
		return data, nil, nil
	}
	ls := lines(data)
	if len(removed) == len(b.entries) {
		drop[b.key.Line-1] = true // "labels:" with nothing left under it
	}
	var out []string
	for i, l := range ls {
		if !drop[i] {
			out = append(out, l)
		}
	}
	return []byte(strings.Join(out, "")), removed, nil
}

// RenameLabel moves a label to a new key, keeping its value, comments and place.
// When the new key already exists with the same value the old one is dropped; with a
// different value it's a conflict and nothing changes.
func RenameLabel(data []byte, service, from, to string) ([]byte, error) {
	b, err := labelsOf(data, service)
	if err != nil {
		return nil, err
	}
	var src *Label
	var dst *Label
	for i := range b.entries {
		switch b.entries[i].Key {
		case from:
			src = &b.entries[i]
		case to:
			dst = &b.entries[i]
		}
	}
	if src == nil || from == to {
		return data, nil
	}
	if dst != nil {
		if dst.Value != src.Value {
			return nil, fmt.Errorf("%s: can't rename %s to %s: %s already set to a different value", service, from, to, to)
		}
		out, _, err := RemoveLabels(data, service, func(k string) bool { return k == from })
		return out, err
	}
	if src.multi {
		return nil, fmt.Errorf("%s: label %s spans lines; rename it by hand", service, from)
	}
	ls := lines(data)
	l := ls[src.keyLine]
	if src.list {
		ls[src.keyLine] = l[:src.col] + Scalar(to+"="+src.Value) + l[scalarEnd(l, src.col):]
	} else {
		end := strings.Index(l[src.col:], ":")
		if q := l[src.col]; q == '"' || q == '\'' {
			end = scalarEnd(l, src.col) - src.col
		}
		ls[src.keyLine] = l[:src.col] + Scalar(to) + l[src.col+end:]
	}
	return []byte(strings.Join(ls, "")), nil
}

func insertLines(ls []string, at int, add ...string) []string {
	if at > 0 && at <= len(ls) && !strings.HasSuffix(ls[at-1], "\n") {
		ls[at-1] += "\n"
	}
	out := append([]string{}, ls[:at]...)
	out = append(out, add...)
	return append(out, ls[at:]...)
}

// lastLine is the 0-based last line holding content of n.
func lastLine(n *yaml.Node) int {
	max := n.Line - 1
	var walk func(*yaml.Node)
	walk = func(n *yaml.Node) {
		l := n.Line - 1
		if n.Kind == yaml.ScalarNode && n.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
			l += strings.Count(strings.TrimRight(n.Value, "\n"), "\n") + 1
		}
		if l > max {
			max = l
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(n)
	return max
}

// LabelKeys returns sorted label keys, for callers that only need names.
func LabelKeys(data []byte, service string) []string {
	ls, err := Labels(data, service)
	if err != nil {
		return nil
	}
	var out []string
	for _, l := range ls {
		out = append(out, l.Key)
	}
	sort.Strings(out)
	return out
}

// SetVolumeName pins a top-level named volume's name: (so a renamed project keeps
// using the volume its data is in). A volume written as "key:" or "key: {}" gets a
// block with the name; a block mapping gets the key added or changed in place.
func SetVolumeName(data []byte, key, name string) ([]byte, error) {
	root, err := parse(data)
	if err != nil {
		return nil, err
	}
	_, vols := get(root, "volumes")
	k, v := get(vols, key)
	if k == nil {
		return nil, fmt.Errorf("no top-level volume %s", key)
	}
	ls := lines(data)
	indent := k.Column - 1 + 2
	if v != nil && v.Kind == yaml.MappingNode && len(v.Content) > 0 && v.Style&yaml.FlowStyle == 0 {
		if nk, nv := get(v, "name"); nk != nil {
			if nv.Value == name {
				return data, nil
			}
			l := ls[nv.Line-1]
			c := nv.Column - 1
			ls[nv.Line-1] = l[:c] + Scalar(name) + l[scalarEnd(l, c):]
			return []byte(strings.Join(ls, "")), nil
		}
		ls = insertLines(ls, k.Line, strings.Repeat(" ", v.Content[0].Column-1)+"name: "+Scalar(name)+"\n")
		return []byte(strings.Join(ls, "")), nil
	}
	if v != nil && !(v.Kind == yaml.ScalarNode && (v.Tag == "!!null" || v.Value == "")) && !(v.Kind == yaml.MappingNode && len(v.Content) == 0) {
		return nil, fmt.Errorf("volume %s isn't a block map; set name: %s by hand", key, name)
	}
	l := ls[k.Line-1]
	end := strings.Index(l, ":")
	if q := l[k.Column-1]; q == '"' || q == '\'' {
		end = scalarEnd(l, k.Column-1)
		end += strings.Index(l[end:], ":")
	}
	comment := ""
	if i := strings.Index(l[end:], " #"); i >= 0 {
		comment = strings.TrimRight(l[end+i:], "\r\n")
	}
	ls[k.Line-1] = l[:end+1] + comment + "\n"
	ls = insertLines(ls, k.Line, strings.Repeat(" ", indent)+"name: "+Scalar(name)+"\n")
	return []byte(strings.Join(ls, "")), nil
}

// ServiceXStacks returns a service's x-stacks value at path (update.tag), and
// whether it is set.
func ServiceXStacks(data []byte, service string, path []string) (string, bool) {
	root, err := parse(data)
	if err != nil {
		return "", false
	}
	_, svcs := get(root, "services")
	_, n := get(svcs, service)
	_, n = get(n, "x-stacks")
	for _, p := range path {
		_, n = get(n, p)
	}
	if n == nil || n.Kind != yaml.ScalarNode {
		return "", false
	}
	return n.Value, true
}

// SetServiceXStacks sets services.<service>.x-stacks.<path...> to a string,
// creating the maps on the way: in place when the key exists, else right after the
// deepest parent key that does (x-stacks itself goes at the end of the service).
func SetServiceXStacks(data []byte, service string, path []string, value string) ([]byte, error) {
	root, err := parse(data)
	if err != nil {
		return nil, err
	}
	_, svcs := get(root, "services")
	_, sv := get(svcs, service)
	if sv == nil || sv.Kind != yaml.MappingNode || len(sv.Content) == 0 {
		return nil, fmt.Errorf("no service %s to set x-stacks on", service)
	}
	full := append([]string{"x-stacks"}, path...)
	ls := lines(data)
	parent, parentKey := sv, (*yaml.Node)(nil)
	for i, p := range full {
		k, v := get(parent, p)
		if v == nil {
			// Missing from here on: write full[i:] as nested block lines.
			var indent, at int
			switch {
			case len(parent.Content) > 0:
				indent = parent.Content[0].Column - 1
				if parent == sv {
					at = lastLine(sv) + 1 // x-stacks goes at the end of the service
				} else {
					at = parentKey.Line // first child, right after the parent's key line
				}
			default:
				return nil, fmt.Errorf("%s: x-stacks.%s is empty; set it by hand", service, strings.Join(full[1:i], "."))
			}
			if parent.Style&yaml.FlowStyle != 0 {
				return nil, fmt.Errorf("%s: x-stacks.%s is a flow map; set it by hand", service, strings.Join(full[1:i], "."))
			}
			var add []string
			for j, q := range full[i:] {
				pad := strings.Repeat(" ", indent+2*j)
				if j == len(full[i:])-1 {
					add = append(add, pad+Scalar(q)+": "+Scalar(value)+"\n")
				} else {
					add = append(add, pad+Scalar(q)+":\n")
				}
			}
			ls = insertLines(ls, at, add...)
			return []byte(strings.Join(ls, "")), nil
		}
		if i == len(full)-1 {
			if v.Kind != yaml.ScalarNode {
				return nil, fmt.Errorf("%s: x-stacks.%s is not a string", service, strings.Join(path, "."))
			}
			if v.Value == value {
				return data, nil
			}
			if v.Line != k.Line || v.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
				return nil, fmt.Errorf("%s: x-stacks.%s spans lines; set it by hand", service, strings.Join(path, "."))
			}
			l := ls[v.Line-1]
			c := v.Column - 1
			ls[v.Line-1] = l[:c] + Scalar(value) + l[scalarEnd(l, c):]
			return []byte(strings.Join(ls, "")), nil
		}
		if v.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("%s: x-stacks.%s is not a map", service, strings.Join(full[1:i+1], "."))
		}
		parent, parentKey = v, k
	}
	return data, nil
}
