package updates

import (
	"context"
	"sync"
)

// Registry asks each image's registry for its tags, anonymously; a private image
// gets a note, not a failure.
type Registry struct {
	// ListTags lists an image's tags; nil means the package's ListTags. Tests replace it.
	ListTags func(ctx context.Context, image string) ([]string, error)
}

func (Registry) Name() string { return "registry" }

func (r Registry) Check(ctx context.Context, ts []Target) ([]Bump, []Note, error) {
	list := r.ListTags
	if list == nil {
		list = func(ctx context.Context, image string) ([]string, error) { return ListTags(ctx, nil, image) }
	}
	type res struct {
		b *Bump
		n *Note
	}
	out := make([]res, len(ts))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, t := range ts {
		_, tag, _ := SplitTag(t.Image)
		switch {
		case t.Digest:
			out[i].n = &Note{t, "follows a digest (wud.watch.digest); stacks apply --pull picks it up"}
			continue
		case tag == "" || tag == "latest":
			out[i].n = &Note{t, "no pinned tag to bump"}
			continue
		}
		wg.Add(1)
		go func(i int, t Target, tag string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			tags, err := list(ctx, t.Image)
			if err != nil {
				out[i].n = &Note{t, "registry: " + err.Error()}
				return
			}
			latest, err := Newest(tag, tags, t.Include, t.Exclude)
			if err != nil {
				out[i].n = &Note{t, err.Error()}
				return
			}
			if latest != "" {
				out[i].b = &Bump{t, tag, latest}
			}
		}(i, t, tag)
	}
	wg.Wait()
	var bs []Bump
	var ns []Note
	for _, o := range out {
		if o.b != nil {
			bs = append(bs, *o.b)
		}
		if o.n != nil {
			ns = append(ns, *o.n)
		}
	}
	return bs, ns, ctx.Err()
}
