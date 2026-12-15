package updates

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSplitTag(t *testing.T) {
	for _, c := range []struct{ in, repo, tag, digest string }{
		{"nginx", "nginx", "", ""},
		{"nginx:1.27.0", "nginx", "1.27.0", ""},
		{"localhost:5000/app:2", "localhost:5000/app", "2", ""},
		{"localhost:5000/app", "localhost:5000/app", "", ""},
		{"ghcr.io/a/b:v1@sha256:abc", "ghcr.io/a/b", "v1", "sha256:abc"},
	} {
		r, tg, d := SplitTag(c.in)
		if r != c.repo || tg != c.tag || d != c.digest {
			t.Errorf("%s: got %s %s %s", c.in, r, tg, d)
		}
	}
}

func TestRegistryRepo(t *testing.T) {
	for _, c := range []struct{ in, host, repo string }{
		{"nginx:1", "registry-1.docker.io", "library/nginx"},
		{"pocketid/pocket-id:v2", "registry-1.docker.io", "pocketid/pocket-id"},
		{"docker.io/library/postgres:18", "registry-1.docker.io", "library/postgres"},
		{"ghcr.io/steveiliop56/tinyauth:v5.2.0", "ghcr.io", "steveiliop56/tinyauth"},
		{"lscr.io/linuxserver/qbittorrent:5.1.2", "lscr.io", "linuxserver/qbittorrent"},
	} {
		h, r := registryRepo(c.in)
		if h != c.host || r != c.repo {
			t.Errorf("%s: got %s %s", c.in, h, r)
		}
	}
}

func TestNewest(t *testing.T) {
	tags := []string{"1.26.0", "1.27.0", "1.27.3", "1.28.0-alpine", "1.28.1", "2.0.0", "latest", "1.9.10", "mainline"}
	for _, c := range []struct{ cur, inc, exc, want string }{
		{"1.27.0", "", "", "2.0.0"},                       // shape d.d.d
		{"1.27.0", `^1\.\d+\.\d+$`, "", "1.28.1"},         // include pins the major
		{"1.27.0", `^1\.\d+\.\d+$`, `^1\.28\.`, "1.27.3"}, // exclude
		{"2.0.0", "", "", ""},                             // already newest
		{"1.27.0-alpine", "", "", "1.28.0-alpine"},        // suffix kept
		{"1.9.9", `^1\.9\.\d+$`, "", "1.9.10"},            // numeric, not lexical
	} {
		got, err := Newest(c.cur, tags, c.inc, c.exc)
		if err != nil || got != c.want {
			t.Errorf("%s inc=%q exc=%q: got %q %v, want %q", c.cur, c.inc, c.exc, got, err, c.want)
		}
	}
	if _, err := Newest("1.27.0", tags, `^2\.`, ""); err == nil {
		t.Error("a current tag outside the include filter should be an error")
	}
}

func TestRegistrySource(t *testing.T) {
	r := Registry{ListTags: func(_ context.Context, image string) ([]string, error) {
		if strings.HasPrefix(image, "private") {
			return nil, errors.New("unauthorized")
		}
		return []string{"1.0.0", "1.1.0"}, nil
	}}
	bs, ns, err := r.Check(context.Background(), []Target{
		{Stack: "a", Service: "x", Image: "nginx:1.0.0"},
		{Stack: "a", Service: "y", Image: "nginx:latest"},
		{Stack: "a", Service: "z", Image: "postgres:18", Digest: true},
		{Stack: "b", Service: "p", Image: "private/app:1.0.0"},
	})
	if err != nil || len(bs) != 1 || bs[0].Latest != "1.1.0" || bs[0].Image() != "nginx:1.1.0" {
		t.Fatalf("bumps %+v err %v", bs, err)
	}
	if len(ns) != 3 {
		t.Errorf("notes %+v", ns)
	}
}

func TestListTagsTokenAndPaging(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			if r.URL.Query().Get("scope") != "repository:me/app:pull" {
				http.Error(w, "bad scope", 400)
				return
			}
			w.Write([]byte(`{"token":"t0k"}`))
		case r.Header.Get("Authorization") != "Bearer t0k":
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+srv.URL+`/token",service="test"`)
			w.WriteHeader(401)
		case r.URL.Query().Get("last") == "":
			w.Header().Set("Link", `</v2/me/app/tags/list?n=1000&last=b>; rel="next"`)
			w.Write([]byte(`{"tags":["a","b"]}`))
		default:
			w.Write([]byte(`{"tags":["c"]}`))
		}
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "https://")
	tags, err := ListTags(context.Background(), srv.Client(), host+"/me/app:1")
	if err != nil || strings.Join(tags, ",") != "a,b,c" {
		t.Fatalf("tags %v err %v", tags, err)
	}
}

func TestWUDSource(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Basic abc" {
			w.WriteHeader(401)
			return
		}
		w.Write([]byte(`[
		  {"name":"web","updateAvailable":true,"updateKind":{"kind":"tag","localValue":"1.0.0","remoteValue":"1.2.0"}},
		  {"name":"db","updateAvailable":true,"updateKind":{"kind":"digest"}},
		  {"name":"idle","updateAvailable":false}
		]`))
	}))
	defer srv.Close()
	dir := t.TempDir()
	auth := filepath.Join(dir, "wud-auth")
	os.WriteFile(auth, []byte("Authorization: Basic abc\n"), 0o644)
	w := WUD{URL: srv.URL, AuthHeaderFile: auth}
	ts := []Target{{Service: "web", Container: "web", Image: "nginx:1.0.0"}, {Service: "db", Container: "db", Image: "pg:18"}, {Service: "idle", Container: "idle", Image: "x:1"}, {Service: "nc", Image: "x:1"}}
	if _, _, err := w.Check(context.Background(), ts); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Errorf("world-readable auth file accepted: %v", err)
	}
	os.Chmod(auth, 0o600)
	bs, ns, err := w.Check(context.Background(), ts)
	if err != nil || len(bs) != 1 || bs[0].Image() != "nginx:1.2.0" || len(ns) != 2 {
		t.Errorf("bumps %+v notes %+v err %v", bs, ns, err)
	}
}

// Shape matching alone never leaps majors: linuxserver keeps old base-image tags
// like 20.04.1 beside qbittorrent 5.x.
func TestNewestCapsMajorJumpWithoutInclude(t *testing.T) {
	tags := []string{"5.1.4", "5.3.1", "5.3.2", "6.0.0", "14.2.0", "20.04.1"}
	if got, _ := Newest("5.3.1", tags, "", ""); got != "6.0.0" {
		t.Fatalf("shape-only: got %s, want 6.0.0", got)
	}
	if got, _ := Newest("5.3.1", tags, `^\d+\.\d+\.\d+$`, ""); got != "20.04.1" {
		t.Fatalf("an explicit include owns the choice: got %s", got)
	}
}
