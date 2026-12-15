package yamledit

import (
	"strings"
	"testing"
)

const mapStyle = `services:
  app:
    image: nginx:1.27.0
    # the tile
    labels:
      # dashboard tile
      homepage.group: Apps
      homepage.name: App # shown name
      traefik.enable: "true"
      # routed
      traefik.http.routers.app.middlewares: tinyauth@docker
  db:
    image: postgres:17
`

const listStyle = `services:
  app:
    image: nginx:1.27.0
    labels:
      - homepage.group=Apps
      - "traefik.enable=true"
      - traefik.http.routers.app.middlewares=tinyauth@docker
`

func TestRemoveLabelsKeepsOtherComments(t *testing.T) {
	out, removed, err := RemoveLabels([]byte(mapStyle), "app", func(k string) bool { return strings.HasPrefix(k, "homepage.") })
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 2 {
		t.Fatalf("removed %v", removed)
	}
	want := `services:
  app:
    image: nginx:1.27.0
    # the tile
    labels:
      traefik.enable: "true"
      # routed
      traefik.http.routers.app.middlewares: tinyauth@docker
  db:
    image: postgres:17
`
	if string(out) != want {
		t.Fatalf("got\n%s", out)
	}
}

func TestRemoveAllDropsKey(t *testing.T) {
	out, _, err := RemoveLabels([]byte(listStyle), "app", func(string) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "labels") {
		t.Fatalf("labels key left:\n%s", out)
	}
}

func TestSetLabelInPlaceAndSorted(t *testing.T) {
	out, err := SetLabel([]byte(mapStyle), "app", "homepage.name", "App 2")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "homepage.name: App 2 # shown name\n") {
		t.Fatalf("in place:\n%s", out)
	}
	out, err = SetLabel(out, "app", "traefik.http.routers.app.rule", "Host(`a.example.com`)")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "      # routed\n      traefik.http.routers.app.middlewares: tinyauth@docker\n      traefik.http.routers.app.rule: Host(`a.example.com`)\n  db:") {
		t.Fatalf("sorted insert:\n%s", out)
	}
	again, _ := SetLabel(out, "app", "traefik.http.routers.app.rule", "Host(`a.example.com`)")
	if string(again) != string(out) {
		t.Fatal("not idempotent")
	}
}

func TestSetLabelList(t *testing.T) {
	out, err := SetLabel([]byte(listStyle), "app", "dev.dozzle.group", "apps")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(strings.SplitN(string(out), "labels:\n", 2)[1], "      - dev.dozzle.group=apps\n      - homepage.group=Apps\n") {
		t.Fatalf("got\n%s", out)
	}
	out, err = SetLabel(out, "app", "traefik.enable", "false")
	if err != nil || !strings.Contains(string(out), "- traefik.enable=false\n") {
		t.Fatalf("got %v\n%s", err, out)
	}
}

func TestSetLabelNoBlock(t *testing.T) {
	out, err := SetLabel([]byte(mapStyle), "db", "wud.watch", "true")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(out), "  db:\n    image: postgres:17\n    labels:\n      wud.watch: \"true\"\n") {
		t.Fatalf("got\n%s", out)
	}
}

func TestRenameLabel(t *testing.T) {
	out, err := RenameLabel([]byte(mapStyle), "app", "traefik.http.routers.app.middlewares", "traefik.http.routers.web.middlewares")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "      # routed\n      traefik.http.routers.web.middlewares: tinyauth@docker\n") {
		t.Fatalf("got\n%s", out)
	}
	if _, err := RenameLabel([]byte(mapStyle), "app", "homepage.group", "homepage.name"); err == nil {
		t.Fatal("want conflict")
	}
	out, err = RenameLabel([]byte(listStyle), "app", "homepage.group", "dev.dozzle.group")
	if err != nil || !strings.Contains(string(out), "- dev.dozzle.group=Apps\n") {
		t.Fatalf("list: %v\n%s", err, out)
	}
}

func TestSetVolumeName(t *testing.T) {
	src := "services:\n  db:\n    image: x\nvolumes:\n  data: # pg\n  cache: {}\n  logs:\n    driver: local\n"
	out, err := SetVolumeName([]byte(src), "data", "old_data")
	if err != nil {
		t.Fatal(err)
	}
	out, _ = SetVolumeName(out, "cache", "old_cache")
	out, _ = SetVolumeName(out, "logs", "old_logs")
	want := "services:\n  db:\n    image: x\nvolumes:\n  data: # pg\n    name: old_data\n  cache:\n    name: old_cache\n  logs:\n    name: old_logs\n    driver: local\n"
	if string(out) != want {
		t.Fatalf("got\n%s", out)
	}
	again, _ := SetVolumeName(out, "data", "old_data")
	if string(again) != string(out) {
		t.Fatal("not idempotent")
	}
}

func TestSetServiceXStacks(t *testing.T) {
	in := "services:\n  app:\n    image: x:1\n    labels:\n      a: \"1\"\n  db:\n    image: y\n"
	got, err := SetServiceXStacks([]byte(in), "app", []string{"update", "tag"}, `^1\.\d+$$`)
	want := "services:\n  app:\n    image: x:1\n    labels:\n      a: \"1\"\n    x-stacks:\n      update:\n        tag: ^1\\.\\d+$$\n  db:\n    image: y\n"
	if err != nil || string(got) != want {
		t.Fatalf("new block: %v\n%s", err, got)
	}
	got2, err := SetServiceXStacks(got, "app", []string{"update", "exclude"}, "rc")
	if err != nil || !strings.Contains(string(got2), "      update:\n        exclude: rc\n        tag: ") {
		t.Fatalf("sibling: %v\n%s", err, got2)
	}
	got3, err := SetServiceXStacks(got2, "app", []string{"update", "tag"}, "^2$$")
	if err != nil || !strings.Contains(string(got3), "        tag: ^2$$\n") {
		t.Fatalf("in place: %v\n%s", err, got3)
	}
	if v, ok := ServiceXStacks(got3, "app", []string{"update", "exclude"}); !ok || v != "rc" {
		t.Fatalf("read back: %q %v", v, ok)
	}
	same, _ := SetServiceXStacks(got3, "app", []string{"update", "tag"}, "^2$$")
	if string(same) != string(got3) {
		t.Fatal("second set changed the file")
	}
	in2 := "services:\n  app:\n    image: x:1\n    x-stacks:\n      ports:\n        \"80\": web\n"
	got4, err := SetServiceXStacks([]byte(in2), "app", []string{"update", "tag"}, "^1$$")
	if err != nil || string(got4) != "services:\n  app:\n    image: x:1\n    x-stacks:\n      update:\n        tag: ^1$$\n      ports:\n        \"80\": web\n" {
		t.Fatalf("under existing x-stacks: %v\n%s", err, got4)
	}
}
