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
func shape(tag string) *regexp.Regexp {
	parts := digits.Split(tag, -1)
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	return regexp.MustCompile("^" + strings.Join(parts, `\d+`) + "$")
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
	var ok []string
	for _, t := range tags {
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
