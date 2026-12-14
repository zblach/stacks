package facts

import (
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/compose-spec/compose-go/v2/types"
)

// Tile is the Homepage tile a service's homepage.* labels describe.
type Tile struct {
	Group       string            `json:"group,omitempty"`
	Name        string            `json:"name,omitempty"`
	Icon        string            `json:"icon,omitempty"`
	Description string            `json:"description,omitempty"`
	Href        string            `json:"href,omitempty"`
	SiteMonitor string            `json:"site_monitor,omitempty"`
	Server      string            `json:"server,omitempty"`
	Container   string            `json:"container,omitempty"`
	Widget      map[string]string `json:"widget,omitempty"` // homepage.widget.* keys, prefix stripped
}

// parseTile reads homepage.* labels; nil when there are none. Keys are matched
// case-insensitively; Homepage itself spells siteMonitor in camel case.
func parseTile(labels types.Labels) *Tile {
	var t *Tile
	for k, v := range labels {
		lk := strings.ToLower(k)
		if !strings.HasPrefix(lk, "homepage.") {
			continue
		}
		if t == nil {
			t = &Tile{}
		}
		v = strings.TrimSpace(v)
		switch sub := lk[len("homepage."):]; sub {
		case "group":
			t.Group = v
		case "name":
			t.Name = v
		case "icon":
			t.Icon = v
		case "description":
			t.Description = v
		case "href":
			t.Href = v
		case "sitemonitor":
			t.SiteMonitor = v
		case "server":
			t.Server = v
		case "container":
			t.Container = v
		default:
			if strings.HasPrefix(sub, "widget.") {
				if t.Widget == nil {
					t.Widget = map[string]string{}
				}
				t.Widget[k[len("homepage.widget."):]] = v
			}
		}
	}
	return t
}

// HomepageConfig is what Homepage itself knows: the docker servers in docker.yaml
// and the groups in settings.yaml's layout.
type HomepageConfig struct {
	Available bool     `json:"available"`
	Servers   []string `json:"servers,omitempty"`
	Groups    []string `json:"groups,omitempty"`
}

// LoadHomepageConfig reads dir/docker.yaml and dir/settings.yaml. Missing files:
// Available is false and rules skip the checks that need them.
func LoadHomepageConfig(dir string) *HomepageConfig {
	hc := &HomepageConfig{}
	dy, err1 := os.ReadFile(filepath.Join(dir, "docker.yaml"))
	sy, err2 := os.ReadFile(filepath.Join(dir, "settings.yaml"))
	if err1 != nil || err2 != nil {
		return hc
	}
	hc.Available = true
	hc.Servers = topKeys(dy, "")
	hc.Groups = topKeys(sy, "layout")
	return hc
}

// topKeys lists the keys of the mapping at the top level, or under key, in order.
func topKeys(data []byte, key string) []string {
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) != nil || len(doc.Content) == 0 {
		return nil
	}
	n := doc.Content[0]
	if key != "" {
		var next *yaml.Node
		for i := 0; n.Kind == yaml.MappingNode && i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == key {
				next = n.Content[i+1]
			}
		}
		if next == nil {
			return nil
		}
		n = next
	}
	var keys []string
	for i := 0; n.Kind == yaml.MappingNode && i+1 < len(n.Content); i += 2 {
		keys = append(keys, n.Content[i].Value)
	}
	return keys
}
