// Package updates finds newer image tags. Sources are pluggable: the registry itself
// (default, needs nothing) or a WUD instance that already watches the containers.
// Either way the result is a list of tag bumps; writing them into compose.yaml is
// the caller's job, so the file stays the only state.
package updates

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/zblach/stacks/internal/config"
)

// Target is one service whose image may be bumped.
type Target struct {
	Stack, Service, Container string
	Image                     string // as resolved: repo[:tag][@digest]
	Include, Exclude          string // tag filters (wud.tag.include/exclude, or x-stacks.update.tag)
	Digest                    bool   // wud.watch.digest: floating tag, nothing to bump
}

// Bump is a newer tag for a target.
type Bump struct {
	Target
	Current, Latest string
}

// Image is the bumped image reference.
func (b Bump) Image() string {
	repo, _, _ := SplitTag(b.Target.Image)
	return repo + ":" + b.Latest
}

// Note is a target a source skipped, and why.
type Note struct {
	Target
	Why string
}

// Source finds bumps for targets.
type Source interface {
	Name() string
	Check(ctx context.Context, ts []Target) ([]Bump, []Note, error)
}

// MetadataProvider adds integration-specific labels when normalizing a service.
type MetadataProvider interface {
	Labels(image string, current map[string]string) (map[string]string, []string)
	CopyLabels(current map[string]string) map[string]string
}

// NewSource constructs a configured update-checking source.
func NewSource(name string, cfg *config.Config) (Source, error) {
	switch name {
	case "registry":
		return Registry{}, nil
	case "wud":
		if cfg == nil {
			return WUD{}, nil
		}
		return WUD{URL: cfg.Updates.WUD.URL, AuthHeaderFile: cfg.Updates.WUD.AuthHeaderFile}, nil
	default:
		return nil, fmt.Errorf("updates.source: want registry or wud, got %q", name)
	}
}

// NewTrackingProvider constructs optional Compose metadata for the selected
// update-tracking integration. It is separate from Source because some ways of
// checking for updates (such as registry queries) need no Compose metadata.
func NewTrackingProvider(name string, cfg *config.Config) (MetadataProvider, error) {
	switch name {
	case "registry":
		return nil, nil
	case "wud":
		pinMajor := true
		if cfg != nil && cfg.Updates.WUD.PinMajor != nil {
			pinMajor = *cfg.Updates.WUD.PinMajor
		}
		w := WUD{PinMajor: pinMajor}
		if cfg != nil {
			w.URL = cfg.Updates.WUD.URL
			w.AuthHeaderFile = cfg.Updates.WUD.AuthHeaderFile
		}
		return w, nil
	default:
		return nil, fmt.Errorf("updates.source: want registry or wud, got %q", name)
	}
}

// SplitTag splits repo[:tag][@digest]. The tag is empty when there is none.
func SplitTag(image string) (repo, tag, digest string) {
	if i := strings.Index(image, "@"); i >= 0 {
		image, digest = image[:i], image[i+1:]
	}
	slash := strings.LastIndex(image, "/")
	if i := strings.LastIndex(image, ":"); i > slash {
		return image[:i], image[i+1:], digest
	}
	return image, "", digest
}

var digits = regexp.MustCompile(`\d+`)

// shape is the regexp a tag's own form implies when there's no include filter:
// 1.27.0 -> ^\d+\.\d+\.\d+$, v2.5.0-alpine -> ^v\d+\.\d+\.\d+-alpine$.
func shape(tag string) *regexp.Regexp { return regexp.MustCompile(Shape(tag)) }

// Shape is the include pattern a tag implies by its own form.
func Shape(tag string) string {
	parts := digits.Split(tag, -1)
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	return "^" + strings.Join(parts, `\d+`) + "$"
}

// Newest picks the highest tag above current that passes the filters, comparing
// the numbers in each tag left to right. "" when current is already newest.
func Newest(current string, tags []string, include, exclude string) (string, error) {
	inc := shape(current)
	if include != "" {
		r, err := regexp.Compile(include)
		if err != nil {
			return "", fmt.Errorf("tag include %q: %w", include, err)
		}
		inc = r
	}
	var exc *regexp.Regexp
	if exclude != "" {
		r, err := regexp.Compile(exclude)
		if err != nil {
			return "", fmt.Errorf("tag exclude %q: %w", exclude, err)
		}
		exc = r
	}
	if !inc.MatchString(current) {
		return "", fmt.Errorf("current tag %s doesn't match the include filter %s", current, inc)
	}
	// Shape-only matching can't tell a version from a date or a base-image tag
	// (linuxserver's 20.04.1 next to qbittorrent 5.x), so without an explicit
	// include it never proposes more than one major step at a time.
	maxMajor := -1
	if include == "" {
		if n := nums(current); len(n) > 0 {
			maxMajor = n[0] + 1
		}
	}
	var ok []string
	for _, t := range tags {
		if maxMajor >= 0 {
			if n := nums(t); len(n) > 0 && n[0] > maxMajor {
				continue
			}
		}
		if inc.MatchString(t) && (exc == nil || !exc.MatchString(t)) && compare(t, current) > 0 {
			ok = append(ok, t)
		}
	}
	if len(ok) == 0 {
		return "", nil
	}
	sort.Slice(ok, func(i, j int) bool { return compare(ok[i], ok[j]) > 0 })
	return ok[0], nil
}

// compare orders tags by their numbers; a tag with more numbers wins a tie.
func compare(a, b string) int {
	na, nb := nums(a), nums(b)
	for i := 0; i < len(na) && i < len(nb); i++ {
		if na[i] != nb[i] {
			if na[i] > nb[i] {
				return 1
			}
			return -1
		}
	}
	switch {
	case len(na) > len(nb):
		return 1
	case len(na) < len(nb):
		return -1
	}
	return 0
}

func nums(s string) []int {
	var out []int
	for _, d := range digits.FindAllString(s, -1) {
		n, _ := strconv.Atoi(d)
		out = append(out, n)
	}
	return out
}
