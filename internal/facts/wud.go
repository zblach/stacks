package facts

import (
	"strconv"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"
)

// Watch is what a service's wud.* labels say. Values are resolved, so a $$ in the
// file is already a single $ here.
type Watch struct {
	Watch       bool   `json:"watch"`
	WatchSet    bool   `json:"watch_set"` // wud.watch present at all
	TagInclude  string `json:"tag_include,omitempty"`
	TagExclude  string `json:"tag_exclude,omitempty"`
	Digest      bool   `json:"digest,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	DisplayIcon string `json:"display_icon,omitempty"`
}

// parseWatch reads wud.* labels; nil when there are none.
func parseWatch(labels types.Labels) *Watch {
	var w *Watch
	for k, v := range labels {
		lk := strings.ToLower(k)
		if !strings.HasPrefix(lk, "wud.") {
			continue
		}
		if w == nil {
			w = &Watch{}
		}
		v = strings.TrimSpace(v)
		switch lk {
		case "wud.watch":
			w.WatchSet = true
			w.Watch, _ = strconv.ParseBool(v)
		case "wud.tag.include":
			w.TagInclude = v
		case "wud.tag.exclude":
			w.TagExclude = v
		case "wud.watch.digest":
			w.Digest, _ = strconv.ParseBool(v)
		case "wud.display.name":
			w.DisplayName = v
		case "wud.display.icon":
			w.DisplayIcon = v
		}
	}
	return w
}
