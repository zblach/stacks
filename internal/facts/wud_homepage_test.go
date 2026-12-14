package facts

import (
	"reflect"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
)

func TestParseWatch(t *testing.T) {
	w := parseWatch(types.Labels{
		"wud.watch":        "true",
		"wud.tag.include":  `^3\.\d+\.\d+$`,
		"wud.watch.digest": "false",
		"wud.display.icon": "sh:bookorbit",
		"homepage.name":    "ignored",
	})
	want := &Watch{Watch: true, WatchSet: true, TagInclude: `^3\.\d+\.\d+$`, DisplayIcon: "sh:bookorbit"}
	if !reflect.DeepEqual(w, want) {
		t.Errorf("got %+v, want %+v", w, want)
	}
	if parseWatch(types.Labels{"x": "y"}) != nil {
		t.Error("want nil without wud labels")
	}
}

func TestParseTile(t *testing.T) {
	tl := parseTile(types.Labels{
		"homepage.group":       "Apps",
		"homepage.siteMonitor": "http://app:3000",
		"homepage.widget.type": "wud",
		"homepage.container":   "app",
	})
	want := &Tile{Group: "Apps", SiteMonitor: "http://app:3000", Container: "app", Widget: map[string]string{"type": "wud"}}
	if !reflect.DeepEqual(tl, want) {
		t.Errorf("got %+v, want %+v", tl, want)
	}
}
