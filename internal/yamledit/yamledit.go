// Package yamledit changes compose files without reformatting them. Small edits
// (disable/enable, a tag bump) are line edits placed by the YAML tree, so the rest of
// the file keeps its exact bytes. fmt is the one whole-file rewrite, and it refuses
// when it would drop a comment.
package yamledit

import (
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

func parse(data []byte) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("not a mapping")
	}
	return doc.Content[0], nil
}

func get(m *yaml.Node, key string) (k, v *yaml.Node) {
	for i := 0; m != nil && m.Kind == yaml.MappingNode && i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i], m.Content[i+1]
		}
	}
	return nil, nil
}

func lines(data []byte) []string { return strings.SplitAfter(string(data), "\n") }

// Disabled reports x-stacks.disabled.
func Disabled(data []byte) bool {
	root, err := parse(data)
	if err != nil {
		return false
	}
	_, xs := get(root, "x-stacks")
	_, d := get(xs, "disabled")
	return d != nil && d.Value == "true"
}

// SetDisabled sets or clears x-stacks.disabled. Setting adds the line to an existing
// x-stacks block, or a new block first in the file. Clearing removes the line, and
// the block (and the blank line after it) when nothing else is left in it.
func SetDisabled(data []byte, on bool) ([]byte, error) {
	root, err := parse(data)
	if err != nil {
		return nil, err
	}
	xk, xs := get(root, "x-stacks")
	dk, dv := get(xs, "disabled")
	ls := lines(data)
	switch {
	case on && dv != nil && dv.Value == "true":
		return data, nil
	case on && dv != nil: // disabled: false -> true, in place
		i := dv.Line - 1
		ls[i] = ls[i][:dv.Column-1] + "true" + ls[i][dv.Column-1+len(dv.Value):]
	case on && xs != nil && xs.Kind == yaml.MappingNode && len(xs.Content) > 0:
		indent := strings.Repeat(" ", xs.Content[0].Column-1)
		at := xk.Line // insert right after "x-stacks:"
		ls = append(ls[:at], append([]string{indent + "disabled: true\n"}, ls[at:]...)...)
	case on && xs != nil:
		return nil, fmt.Errorf("x-stacks is not a block mapping; set disabled: true by hand")
	case on:
		ls = append([]string{"x-stacks:\n", "  disabled: true\n", "\n"}, ls...)
	case dv == nil:
		return data, nil
	default:
		if dk.Line != dv.Line {
			return nil, fmt.Errorf("x-stacks.disabled spans lines; clear it by hand")
		}
		start, end := dk.Line-1, dk.Line
		if len(xs.Content) == 2 { // the block held only disabled: drop it too
			start = xk.Line - 1
			if end < len(ls) && strings.TrimSpace(ls[end]) == "" {
				end++
			}
		}
		ls = append(ls[:start], ls[end:]...)
	}
	return []byte(strings.Join(ls, "")), nil
}

// Image returns a service's image as written.
func Image(data []byte, service string) string {
	root, err := parse(data)
	if err != nil {
		return ""
	}
	_, svcs := get(root, "services")
	_, svc := get(svcs, service)
	_, img := get(svc, "image")
	if img == nil {
		return ""
	}
	return img.Value
}

// SetImage replaces a service's image scalar in place, keeping its quoting.
func SetImage(data []byte, service, image string) ([]byte, error) {
	root, err := parse(data)
	if err != nil {
		return nil, err
	}
	_, svcs := get(root, "services")
	_, svc := get(svcs, service)
	_, img := get(svc, "image")
	if img == nil || img.Kind != yaml.ScalarNode {
		return nil, fmt.Errorf("services.%s.image not found", service)
	}
	ls := lines(data)
	i := img.Line - 1
	line := ls[i]
	col := img.Column - 1
	if img.Style == yaml.DoubleQuotedStyle || img.Style == yaml.SingleQuotedStyle {
		col++
	}
	if col+len(img.Value) > len(line) || line[col:col+len(img.Value)] != img.Value {
		return nil, fmt.Errorf("services.%s.image is not a plain one-line scalar; bump it by hand", service)
	}
	ls[i] = line[:col] + image + line[col+len(img.Value):]
	return []byte(strings.Join(ls, "")), nil
}

// Fmt renders the canonical form: labels as a map sorted by key with string values,
// blank lines between top-level keys and between services. It returns an error
// rather than drop a comment.
func Fmt(data []byte) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("not a mapping")
	}
	before := comments(&doc)
	_, svcs := get(doc.Content[0], "services")
	if svcs == nil || svcs.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("no services map")
	}
	for i := 1; i < len(svcs.Content); i += 2 {
		_, labels := get(svcs.Content[i], "labels")
		if labels != nil {
			canonicalLabels(labels)
		}
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	out := restoreBlanks(buf.Bytes())
	var check yaml.Node
	if err := yaml.Unmarshal(out, &check); err != nil {
		return nil, fmt.Errorf("fmt produced invalid YAML: %w", err)
	}
	if comments(&check) != before {
		return nil, ErrComments
	}
	return out, nil
}

// Render writes a document in fmt's form (labels as a sorted string map, indent 2,
// blank lines between top-level keys and services) without Fmt's comment check:
// for files stacks built or rewrote itself.
func Render(root *yaml.Node) ([]byte, error) {
	_, svcs := get(root, "services")
	if svcs != nil && svcs.Kind == yaml.MappingNode {
		for i := 1; i < len(svcs.Content); i += 2 {
			if _, labels := get(svcs.Content[i], "labels"); labels != nil {
				canonicalLabels(labels)
			}
		}
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{root}}); err != nil {
		return nil, err
	}
	return restoreBlanks(buf.Bytes()), nil
}

// ErrComments: formatting would drop or move a comment out of the file.
var ErrComments = fmt.Errorf("formatting would drop comments")

func canonicalLabels(n *yaml.Node) {
	type kv struct {
		k, v       string
		head, line string
	}
	var items []kv
	switch n.Kind {
	case yaml.SequenceNode:
		for _, e := range n.Content {
			k, v, _ := strings.Cut(e.Value, "=")
			items = append(items, kv{k, v, e.HeadComment, e.LineComment})
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			items = append(items, kv{n.Content[i].Value, n.Content[i+1].Value, n.Content[i].HeadComment, n.Content[i+1].LineComment + n.Content[i].LineComment})
		}
	default:
		return
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].k < items[j].k })
	n.Kind, n.Tag, n.Style, n.Content = yaml.MappingNode, "!!map", 0, nil
	for _, it := range items {
		n.Content = append(n.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: it.k, HeadComment: it.head},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: it.v, LineComment: it.line})
	}
}

func comments(n *yaml.Node) string {
	var all []string
	var walk func(*yaml.Node)
	walk = func(n *yaml.Node) {
		for _, c := range []string{n.HeadComment, n.LineComment, n.FootComment} {
			if c != "" {
				all = append(all, strings.TrimSpace(c))
			}
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(n)
	sort.Strings(all)
	return strings.Join(all, "|")
}

var topKey = regexp.MustCompile(`^[A-Za-z_][^ #]*:`)
var svcKey = regexp.MustCompile(`^  [A-Za-z0-9_.-]+:`)

// restoreBlanks puts back the blank lines the encoder drops: before each top-level
// key but the first, and before each service but the first, comments kept attached.
func restoreBlanks(data []byte) []byte {
	var out, buf []string
	seenKey, inSvc, first := false, false, false
	flush := func() { out = append(out, buf...); buf = nil }
	for _, l := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		switch {
		case strings.HasPrefix(strings.TrimLeft(l, " "), "#") && len(l)-len(strings.TrimLeft(l, " ")) <= 2:
			buf = append(buf, l)
			continue
		case topKey.MatchString(l):
			if seenKey {
				out = append(out, "")
			}
			seenKey, inSvc, first = true, strings.HasPrefix(l, "services:"), true
		case inSvc && svcKey.MatchString(l):
			if !first {
				out = append(out, "")
			}
			first = false
		}
		flush()
		out = append(out, l)
	}
	flush()
	return []byte(strings.Join(out, "\n") + "\n")
}
