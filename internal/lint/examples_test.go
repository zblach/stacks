package lint

import (
	"context"
	"testing"

	"github.com/zblach/stacks/internal/config"
)

// Every built-in rule's examples hold, fixes included (examples.fixed).
func TestBuiltinExamples(t *testing.T) {
	set, err := LoadSet(nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := RunExamples(context.Background(), set, &config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	fixed := 0
	for _, r := range res {
		if r.Kind == "fixed" {
			fixed++
		}
		if !r.OK {
			t.Errorf("%s %s: %s", r.Rule, r.Kind, r.Detail)
		}
	}
	if fixed == 0 {
		t.Error("no examples.fixed ran")
	}
}
