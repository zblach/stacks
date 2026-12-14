package yamledit

import (
	"strings"
	"testing"
)

func TestSetDisabledNewBlock(t *testing.T) {
	in := "# my stack\nservices:\n  a:\n    image: x:1  # pinned\n"
	out, err := SetDisabled([]byte(in), true)
	if err != nil {
		t.Fatal(err)
	}
	want := "x-stacks:\n  disabled: true\n\n" + in
	if string(out) != want {
		t.Fatalf("got:\n%s", out)
	}
	if !Disabled(out) {
		t.Error("not disabled")
	}
	back, err := SetDisabled(out, false)
	if err != nil || string(back) != in {
		t.Fatalf("enable did not restore the file exactly:\n%s (%v)", back, err)
	}
}

func TestSetDisabledExistingBlock(t *testing.T) {
	in := "x-stacks:\n  lint:\n    ignore: [a/b]\nservices:\n  a:\n    image: x:1\n"
	out, err := SetDisabled([]byte(in), true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(out), "x-stacks:\n  disabled: true\n  lint:\n") {
		t.Fatalf("got:\n%s", out)
	}
	back, _ := SetDisabled(out, false)
	if string(back) != in {
		t.Fatalf("enable must keep the rest of the block:\n%s", back)
	}
	// false -> true in place
	out, _ = SetDisabled([]byte("x-stacks:\n  disabled: false\nservices: {}\n"), true)
	if string(out) != "x-stacks:\n  disabled: true\nservices: {}\n" {
		t.Fatalf("got:\n%s", out)
	}
}

func TestSetImage(t *testing.T) {
	in := "services:\n  a:\n    image: \"ghcr.io/x/a:1.2.3\"  # keep\n  b:\n    image: b:4\n"
	out, err := SetImage([]byte(in), "a", "ghcr.io/x/a:1.3.0")
	if err != nil {
		t.Fatal(err)
	}
	want := "services:\n  a:\n    image: \"ghcr.io/x/a:1.3.0\"  # keep\n  b:\n    image: b:4\n"
	if string(out) != want {
		t.Fatalf("got:\n%s", out)
	}
	if Image(out, "b") != "b:4" {
		t.Error("Image")
	}
}

func TestFmt(t *testing.T) {
	in := `name: s
services:
  a:
    image: x:1
    labels:
      - wud.watch=true
      - traefik.enable=true
      - wud.tag.include=^1\.\d+$$
  b:
    image: y:2
networks:
  n: {}
`
	out, err := Fmt([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	want := `name: s

services:
  a:
    image: x:1
    labels:
      traefik.enable: "true"
      wud.tag.include: ^1\.\d+$$
      wud.watch: "true"

  b:
    image: y:2

networks:
  n: {}
`
	if string(out) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
	again, err := Fmt(out)
	if err != nil || string(again) != string(out) {
		t.Fatalf("not idempotent:\n%s", again)
	}
}

func TestFmtKeepsComments(t *testing.T) {
	in := "# top\nservices:\n  a:\n    # the app\n    image: x:1 # pinned\n    labels:\n      - b=1 # why b\n      - a=2\n"
	out, err := Fmt([]byte(in))
	if err != nil {
		t.Fatalf("%v", err)
	}
	for _, c := range []string{"# top", "# the app", "# pinned", "# why b"} {
		if !strings.Contains(string(out), c) {
			t.Errorf("lost %q:\n%s", c, out)
		}
	}
}
