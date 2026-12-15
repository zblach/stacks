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
			got, _, err := runExample(ctx, cfg, r, ex.body)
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
		if strings.TrimSpace(r.Examples.Fixed) != "" {
			out = append(out, fixedExample(ctx, cfg, r))
		}
	}
	return out, nil
}

// fixedExample applies the rule's fix to its fires example, compares the result
// with examples.fixed, and checks the fix is idempotent: the fixed file doesn't
// fire the rule, and a second pass changes nothing.
func fixedExample(ctx context.Context, cfg *config.Config, r *Rule) ExampleResult {
	res := ExampleResult{Rule: r.ID, Kind: "fixed"}
	if len(r.Fix) == 0 {
		res.Detail = "examples.fixed without a fix"
		return res
	}
	got, file, err := runExample(ctx, cfg, r, r.Examples.Fires)
	if err != nil {
		res.Detail = err.Error()
		return res
	}
	changed, _, errs := ApplyFixes(map[string][]byte{"example": file}, onlyRule(got, r.ID))
	if len(errs) > 0 {
		res.Detail = errs[0].Error()
		return res
	}
	after, ok := changed["example"]
	if !ok {
		after = file
	}
	if want := exampleFile(r.Examples.Fixed); string(after) != want {
		res.Detail = "fixed file:\n" + string(after) + "want:\n" + want
		return res
	}
	again, _, err := runExample(ctx, cfg, r, serviceBody(after))
	if err != nil {
		res.Detail = "fixed file: " + err.Error()
		return res
	}
	for _, f := range again {
		if f.Rule == r.ID {
			res.Detail = "still fires after the fix: " + f.String()
			return res
		}
	}
	if twice, _, _ := ApplyFixes(map[string][]byte{"example": after}, onlyRule(again, r.ID)); len(twice) > 0 {
		res.Detail = "a second fix pass changed the file again"
		return res
	}
	res.OK = true
	return res
}

func onlyRule(fs []Finding, id string) []Finding {
	var out []Finding
	for _, f := range fs {
		if f.Rule == id && f.Stack == "example" {
			out = append(out, f)
		}
	}
	return out
}

func exampleFile(body string) string {
	var b strings.Builder
	b.WriteString("services:\n  app:\n")
	for _, l := range strings.Split(strings.TrimRight(body, "\n"), "\n") {
		b.WriteString("    " + l + "\n")
	}
	return b.String()
}

// serviceBody undoes exampleFile.
func serviceBody(file []byte) string {
	var out []string
	for _, l := range strings.Split(strings.TrimRight(string(file), "\n"), "\n")[2:] {
		out = append(out, strings.TrimPrefix(l, "    "))
	}
	return strings.Join(out, "\n") + "\n"
}

func runExample(ctx context.Context, cfg *config.Config, r *Rule, body string) ([]Finding, []byte, error) {
	root, err := os.MkdirTemp("", "stacks-example-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(root)
	file := exampleFile(body)
	if err := os.MkdirAll(filepath.Join(root, "example"), 0o755); err != nil {
		return nil, nil, err
	}
	if err := os.WriteFile(filepath.Join(root, "example", "compose.yaml"), []byte(file), 0o644); err != nil {
		return nil, nil, err
	}
	w, err := workspace.Load(ctx, root, workspace.Options{Env: []string{}})
	if err != nil {
		return nil, nil, err
	}
	for _, st := range w.Stacks {
		for _, d := range st.Diagnostics {
			if d.Level == workspace.Error {
				return nil, nil, fmt.Errorf("example doesn't load: %s", d.String())
			}
		}
	}
	c := *cfg
	c.Root = root
	c.Homepage.Config = filepath.Join(root, "no-homepage")
	f := FromConfig(&c)
	f.Disable = nil              // examples test rules even when the config disables their rulesets
	f.Only = []string{r.Ruleset} // example snippets often omit integration markers
	if r.WhenDisabled != "" {
		f.Disable = []string{r.WhenDisabled} // the state the rule is for
	}
	res, err := Check(w, &c, f)
	if err != nil {
		return nil, nil, err
	}
	return res.Findings, []byte(file), nil
}
