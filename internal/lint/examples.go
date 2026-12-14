package lint

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/zblach/stacks/internal/config"
	"github.com/zblach/stacks/internal/workspace"
)

// ExampleResult is one rule example run: Fires examples must produce the rule's
// finding on the example service, Passes examples must not.
type ExampleResult struct {
	Rule   string
	Kind   string // fires | passes
	OK     bool
	Detail string
}

// RunExamples lints each rule's examples as a one-service stack in a scratch root.
// Service-scope rules only: stack and workspace rules need more than one service.
func RunExamples(ctx context.Context, set *Set, cfg *config.Config) ([]ExampleResult, error) {
	var out []ExampleResult
	for _, r := range set.Rules {
		for _, ex := range []struct{ kind, body string }{{"fires", r.Examples.Fires}, {"passes", r.Examples.Passes}} {
			if strings.TrimSpace(ex.body) == "" {
				continue
			}
			got, err := runExample(ctx, cfg, r.Ruleset, ex.body)
			if err != nil {
				out = append(out, ExampleResult{r.ID, ex.kind, false, err.Error()})
				continue
			}
			fired := false
			for _, f := range got {
				if f.Rule == r.ID && f.Stack == "example" && (f.Service == "" || f.Service == "app") {
					fired = true
				}
			}
			ok := fired == (ex.kind == "fires")
			detail := ""
			if !ok {
				var lines []string
				for _, f := range got {
					lines = append(lines, f.String())
				}
				detail = "findings:\n  " + strings.Join(lines, "\n  ")
			}
			out = append(out, ExampleResult{r.ID, ex.kind, ok, detail})
		}
	}
	return out, nil
}

func runExample(ctx context.Context, cfg *config.Config, ruleset, body string) ([]Finding, error) {
	root, err := os.MkdirTemp("", "stacks-example-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(root)
	var b strings.Builder
	b.WriteString("services:\n  app:\n")
	for _, l := range strings.Split(strings.TrimRight(body, "\n"), "\n") {
		b.WriteString("    " + l + "\n")
	}
	if err := os.MkdirAll(filepath.Join(root, "example"), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(root, "example", "compose.yaml"), []byte(b.String()), 0o644); err != nil {
		return nil, err
	}
	w, err := workspace.Load(ctx, root, workspace.Options{Env: []string{}})
	if err != nil {
		return nil, err
	}
	for _, st := range w.Stacks {
		for _, d := range st.Diagnostics {
			if d.Level == workspace.Error {
				return nil, fmt.Errorf("example doesn't load: %s", d.String())
			}
		}
	}
	c := *cfg
	c.Root = root
	c.Homepage.Config = filepath.Join(root, "no-homepage")
	f := FromConfig(&c)
	f.Disable = nil            // examples test rules even when the config disables their rulesets
	f.Only = []string{ruleset} // example snippets often omit integration markers
	res, err := Check(w, &c, f)
	if err != nil {
		return nil, err
	}
	return res.Findings, nil
}
