package workspace

import (
	"fmt"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Source is the comment- and position-preserving view of one compose file. Findings
// take their positions from it, and edits (internal/yamledit) change it. compose-go
// keeps no positions, so this view maps resolved keys back to the lines they came from.
type Source struct {
	Doc *yaml.Node // the document node; nil if the file did not parse
}

// ParseSource parses data into a Source. A parse error carries the yaml.v3 position text.
func ParseSource(data []byte) (*Source, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	return &Source{Doc: &doc}, nil
}

func (s *Source) root() *yaml.Node {
	if s == nil || s.Doc == nil || len(s.Doc.Content) == 0 {
		return nil
	}
	return s.Doc.Content[0]
}

// mapGet returns the key and value nodes of key in mapping m.
func mapGet(m *yaml.Node, key string) (k, v *yaml.Node) {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i], m.Content[i+1]
		}
	}
	return nil, nil
}

// Node walks mapping keys from the document root and returns the value node at path,
// or nil.
func (s *Source) Node(path ...string) *yaml.Node {
	n := s.root()
	for _, p := range path {
		if _, n = mapGet(n, p); n == nil {
			return nil
		}
	}
	return n
}

// KeyPos returns the position of the last key in path, falling back to the nearest
// ancestor that exists. Missing everything: Pos{}.
func (s *Source) KeyPos(path ...string) Pos {
	n := s.root()
	best := Pos{}
	for _, p := range path {
		k, v := mapGet(n, p)
		if k == nil {
			return best
		}
		best = Pos{Line: k.Line, Col: k.Column}
		n = v
	}
	return best
}

// ServicePos is the line of the service's key under services:.
func (s *Source) ServicePos(service string) Pos { return s.KeyPos("services", service) }

// LabelPos finds label key in the service's labels, in map or list form. Not found
// (for example a key built by interpolation): the labels: key, else the service.
func (s *Source) LabelPos(service, key string) Pos {
	return s.entryPos(service, "labels", key)
}

// EnvPos finds an environment key, in map or list form.
func (s *Source) EnvPos(service, key string) Pos {
	return s.entryPos(service, "environment", key)
}

func (s *Source) entryPos(service, field, key string) Pos {
	n := s.Node("services", service, field)
	if n != nil {
		switch n.Kind {
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				if n.Content[i].Value == key {
					return Pos{Line: n.Content[i].Line, Col: n.Content[i].Column}
				}
			}
		case yaml.SequenceNode:
			for _, item := range n.Content {
				k, _, _ := strings.Cut(item.Value, "=")
				if strings.TrimSpace(k) == key {
					return Pos{Line: item.Line, Col: item.Column}
				}
			}
		}
	}
	return s.KeyPos("services", service, field)
}

// ServiceNames lists services in file order.
func (s *Source) ServiceNames() []string {
	n := s.Node("services")
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	names := make([]string, 0, len(n.Content)/2)
	for i := 0; i+1 < len(n.Content); i += 2 {
		names = append(names, n.Content[i].Value)
	}
	return names
}

// parseErrorPos pulls "line N" out of a yaml.v3 error, if present.
func parseErrorPos(err error) Pos {
	var line int
	msg := err.Error()
	if i := strings.Index(msg, "line "); i >= 0 {
		fmt.Sscanf(msg[i:], "line %d", &line)
	}
	return Pos{Line: line}
}
