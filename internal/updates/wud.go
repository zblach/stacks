package updates

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

// WUD reads what a WUD instance already knows: GET <url>/api/containers. The auth
// header lives in its own 0600 file ("Authorization: Basic ..."), never the config.
type WUD struct {
	URL            string
	AuthHeaderFile string
	Client         *http.Client
	PinMajor       bool // constrain generated tag filters to the current major version
}

func (WUD) Name() string { return "wud" }

// Labels returns WUD-specific Compose labels for an image. Existing watch labels
// are left alone so user policy remains authoritative.
func (w WUD) Labels(image string, current map[string]string) (map[string]string, []string) {
	if image == "" || has(current, "wud.watch") {
		return nil, nil
	}
	labels := map[string]string{"wud.watch": "true"}
	_, tag, _ := SplitTag(image)
	switch {
	case strings.Contains(image, "${"):
		return labels, []string{"wud.watch added; the image uses a variable, so add wud.tag.include by hand"}
	case tag == "" || tag == "latest":
		return labels, []string{"wud.watch added; pin a version tag (not :latest), then add wud.tag.include"}
	case len(tagDigits.FindAllString(tag, -1)) < 2:
		labels["wud.watch.digest"] = "true"
		labels["wud.tag.include"] = "^" + regexp.QuoteMeta(tag) + "$$"
		return labels, []string{fmt.Sprintf("floating tag %s: WUD watches its digest", tag)}
	default:
		filter := TagFilter(tag, w.PinMajor)
		labels["wud.tag.include"] = filter
		return labels, []string{"WUD labels, tag filter " + filter}
	}
}

// CopyLabels keeps WUD policy when fix copies an existing socket proxy service.
func (WUD) CopyLabels(current map[string]string) map[string]string {
	labels := map[string]string{}
	for key, value := range current {
		if strings.HasPrefix(key, "wud.") {
			labels[key] = value
		}
	}
	return labels
}

var tagDigits = regexp.MustCompile(`\d+`)

// TagFilter makes a Compose-escaped regexp matching a tag's numeric shape.
// pinMajor keeps the first number literal, e.g. v3.0.0 -> ^v3\.\d+\.\d+$$.
func TagFilter(tag string, pinMajor bool) string {
	locs := tagDigits.FindAllStringIndex(tag, -1)
	var b strings.Builder
	prev := 0
	for i, l := range locs {
		b.WriteString(regexp.QuoteMeta(tag[prev:l[0]]))
		if i == 0 && pinMajor {
			b.WriteString(tag[l[0]:l[1]])
		} else {
			b.WriteString(`\d+`)
		}
		prev = l[1]
	}
	b.WriteString(regexp.QuoteMeta(tag[prev:]))
	return "^" + b.String() + "$$"
}

func has(m map[string]string, key string) bool {
	_, ok := m[key]
	return ok
}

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
			ns = append(ns, Note{t, "WUD reports a " + c.UpdateKind.Kind + " update; stacks apply --pull picks it up"})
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
