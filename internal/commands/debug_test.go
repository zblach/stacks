package commands

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/zblach/stacks/internal/workspace"
)

func TestDebugFacts(t *testing.T) {
	root := NewRoot("test")
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"--root", filepath.Join("..", "..", "tests", "fixtures", "root"), "debug", "facts"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	var d DumpOut
	if err := json.Unmarshal(out.Bytes(), &d); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if len(d.Stacks) != 5 || d.Facts == nil || len(d.Facts.Services) == 0 {
		t.Errorf("stacks=%d facts=%v", len(d.Stacks), d.Facts != nil)
	}
	// The resolved config holds secrets and must never be printed.
	if bytes.Contains(out.Bytes(), []byte("hunter2")) {
		t.Error("debug facts printed a resolved secret")
	}
}

func TestDebugRedactsDiagnosticMessagesWithoutMutatingWorkspace(t *testing.T) {
	stack := &workspace.Stack{Diagnostics: []workspace.Diagnostic{{Message: "token=secret-value"}}}
	dump := Dump(&workspace.Workspace{Stacks: []*workspace.Stack{stack}}, nil)
	data, err := json.Marshal(dump)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("secret-value")) {
		t.Fatal("debug dump exposed a diagnostic message")
	}
	if stack.Diagnostics[0].Message != "token=secret-value" {
		t.Fatal("debug dump mutated the live diagnostic")
	}
}
