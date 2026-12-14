package workspace

import (
	"fmt"
	"os"
	"strings"

	composeoverride "github.com/compose-spec/compose-go/v2/override"
	"go.yaml.in/yaml/v3"
)

// Source is the merged YAML view of a Compose project. Origins preserve each input
// file's positions; compose-go's resolved project does not retain source locations.
type Source struct {
	Doc     *yaml.Node // merged document; nil if the source did not parse
	Origins []*Source  // original files in Compose merge order
}

// ParseSource parses data into a Source. A parse error carries the yaml.v3 position text.
func ParseSource(data []byte) (*Source, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	return &Source{Doc: &doc}, nil
}

// ParseFiles parses and merges Compose YAML files in order using compose-go's merge
// rules. The merged node is for lint/model reads; Origins retain file-local positions.
func ParseFiles(files []string) (*Source, error) {
	var origins []*Source
	var merged map[string]any
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		source, err := ParseSource(data)
		if err != nil {
			return nil, err
		}
		origins = append(origins, source)
		var next map[string]any
		if err := source.root().Decode(&next); err != nil {
			return nil, err
		}
		if merged == nil {
			merged = next
			continue
		}
		merged, err = composeoverride.Merge(merged, next)
		if err != nil {
			return nil, err
		}
	}
	data, err := yaml.Marshal(merged)
	if err != nil {
		return nil, err
	}
	effective, err := ParseSource(data)
	if err != nil {
		return nil, err
	}
	effective.Origins = origins
	return effective, nil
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
	if len(s.Origins) > 0 {
		bestDepth := -1
		best := Pos{}
		for i := len(s.Origins) - 1; i >= 0; i-- {
			pos, depth := s.Origins[i].keyPosDepth(path...)
			if pos.Line > 0 && depth > bestDepth {
				best, bestDepth = pos, depth
			}
		}
		return best
	}
	return s.keyPosLocal(path...)
}

func (s *Source) keyPosLocal(path ...string) Pos {
	pos, _ := s.keyPosDepth(path...)
	return pos
}

func (s *Source) keyPosDepth(path ...string) (Pos, int) {
	n := s.root()
	best := Pos{}
	depth := 0
	for _, p := range path {
		k, v := mapGet(n, p)
		if k == nil {
			return best, depth
		}
		best = Pos{Line: k.Line, Col: k.Column}
		depth++
		n = v
	}
	return best, depth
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
	if len(s.Origins) > 0 {
		bestDepth := -1
		best := Pos{}
		for i := len(s.Origins) - 1; i >= 0; i-- {
			pos, depth := s.Origins[i].entryPosDepth(service, field, key)
			if pos.Line > 0 && depth > bestDepth {
				best, bestDepth = pos, depth
			}
		}
		return best
	}
	return s.entryPosLocal(service, field, key)
}

func (s *Source) entryPosLocal(service, field, key string) Pos {
	pos, _ := s.entryPosDepth(service, field, key)
	return pos
}

func (s *Source) entryPosDepth(service, field, key string) (Pos, int) {
	n := s.Node("services", service, field)
	if n != nil {
		switch n.Kind {
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				if n.Content[i].Value == key {
					return Pos{Line: n.Content[i].Line, Col: n.Content[i].Column}, 4
				}
			}
		case yaml.SequenceNode:
			for _, item := range n.Content {
				k, _, _ := strings.Cut(item.Value, "=")
				if strings.TrimSpace(k) == key {
					return Pos{Line: item.Line, Col: item.Column}, 4
				}
			}
		}
	}
	return s.keyPosDepth("services", service, field)
}

// ServiceNames lists services in file order.
func (s *Source) ServiceNames() []string {
	if len(s.Origins) > 0 {
		var names []string
		seen := map[string]bool{}
		for _, origin := range s.Origins {
			for _, name := range origin.ServiceNames() {
				if !seen[name] {
					seen[name] = true
					names = append(names, name)
				}
			}
		}
		active := map[string]bool{}
		if n := s.Node("services"); n != nil && n.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(n.Content); i += 2 {
				active[n.Content[i].Value] = true
			}
		}
		filtered := names[:0]
		for _, name := range names {
			if active[name] {
				filtered = append(filtered, name)
			}
		}
		return filtered
	}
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
