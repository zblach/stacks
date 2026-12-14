package updates

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

// WUD reads what a WUD instance already knows: GET <url>/api/containers. The auth
// header lives in its own 0600 file ("Authorization: Basic ..."), never the config.
type WUD struct {
	URL            string
	AuthHeaderFile string
	Client         *http.Client
}

func (WUD) Name() string { return "wud" }

type wudContainer struct {
	Name            string `json:"name"`
	UpdateAvailable bool   `json:"updateAvailable"`
	UpdateKind      struct {
		Kind        string `json:"kind"`
		LocalValue  string `json:"localValue"`
		RemoteValue string `json:"remoteValue"`
	} `json:"updateKind"`
}

func (w WUD) Check(ctx context.Context, ts []Target) ([]Bump, []Note, error) {
	if w.URL == "" {
		return nil, nil, fmt.Errorf("updates.source is wud but updates.wud.url is not set")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(w.URL, "/")+"/api/containers", nil)
	if err != nil {
		return nil, nil, err
	}
	if w.AuthHeaderFile != "" {
		k, v, err := readHeader(w.AuthHeaderFile)
		if err != nil {
			return nil, nil, err
		}
		req.Header.Set(k, v)
	}
	c := w.Client
	if c == nil {
		c = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("wud: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("wud: %s from %s/api/containers", resp.Status, w.URL)
	}
	var cs []wudContainer
	if err := json.NewDecoder(resp.Body).Decode(&cs); err != nil {
		return nil, nil, fmt.Errorf("wud: %w", err)
	}
	byName := map[string]wudContainer{}
	for _, c := range cs {
		byName[c.Name] = c
	}
	var bs []Bump
	var ns []Note
	for _, t := range ts {
		c, ok := byName[t.Container]
		switch {
		case t.Container == "":
			ns = append(ns, Note{t, "no container_name, so WUD's entry can't be matched"})
		case !ok:
			ns = append(ns, Note{t, "WUD doesn't watch " + t.Container})
		case !c.UpdateAvailable:
		case c.UpdateKind.Kind != "tag":
			ns = append(ns, Note{t, "WUD reports a " + c.UpdateKind.Kind + " update; stacks pull picks it up"})
		default:
			_, tag, _ := SplitTag(t.Image)
			bs = append(bs, Bump{t, tag, c.UpdateKind.RemoteValue})
		}
	}
	return bs, ns, nil
}

// readHeader reads the first "Name: value" line of the file. A file readable by
// others is refused: it holds a credential.
func readHeader(path string) (string, string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", "", err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return "", "", fmt.Errorf("%s is readable by others (mode %o); chmod 600 it", path, fi.Mode().Perm())
	}
	f, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			return "", "", fmt.Errorf("%s: want one 'Header-Name: value' line", path)
		}
		return strings.TrimSpace(k), strings.TrimSpace(v), nil
	}
	return "", "", fmt.Errorf("%s is empty", path)
}
