package commands

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"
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
