package propose_test

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/propose"
)

func TestDiffProposesOnlyChangedFields(t *testing.T) {
	current := propose.Values{
		"state":         "stopped",
		"running_build": "same-build",
		"size":          "s-1",
		"address":       "10.0.0.1",
	}
	observed := propose.Values{
		"state":         "running",
		"running_build": "same-build",
		"size":          "m-2",
		"provider_id":   "i-123",
	}
	how := "fake describe-instances"

	got := propose.Diff(current, observed, how)
	want := []propose.Change{
		{Field: "provider_id", From: "", To: "i-123", How: how},
		{Field: "size", From: "s-1", To: "m-2", How: how},
		{Field: "state", From: "stopped", To: "running", How: how},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Diff = %+v; want %+v", got, want)
	}

	// A second call with the same inputs must return the same values and must
	// not have mutated either input map.
	again := propose.Diff(current, observed, how)
	if !reflect.DeepEqual(again, want) {
		t.Errorf("second Diff = %+v; want %+v", again, want)
	}
	if current["state"] != "stopped" || observed["state"] != "running" {
		t.Errorf("Diff mutated its inputs: current=%v observed=%v", current, observed)
	}
}

// TestDiffIsPureLeavesStoreByteIdentical writes a small fake store to a temp
// dir, snapshots every byte, calls Diff with real-looking declared and
// observed values, and proves no file changed. The I/O is in the test, not
// in the package under test.
func TestDiffIsPureLeavesStoreByteIdentical(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"config.yaml":                "schema_version: 1\n",
		"machines/aws-dev-1.yaml":    "id: aws-dev-1\ndeclared:\n  desired_build: old-build\nobserved:\n  state: stopped\n",
		"schema/machine.schema.json": `{"type":"object"}`,
	}
	for name, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", path, err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	before := snapshot(t, dir)
	declared := propose.Values{"desired_build": "old-build", "state": "stopped"}
	observed := propose.Values{"state": "running", "desired_build": "old-build"}
	changes := propose.Diff(declared, observed, "fake describe-instances")
	if len(changes) != 1 || changes[0].Field != "state" {
		t.Fatalf("Diff = %+v; want one state change", changes)
	}
	after := snapshot(t, dir)
	if !reflect.DeepEqual(before, after) {
		t.Errorf("Diff changed the store:\nbefore = %v\nafter  = %v", before, after)
	}
}

func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = string(body)
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", dir, err)
	}
	return out
}

// TestDiffHasNoIOImports proves the pure package cannot read a store, call
// the network, read a clock or print: those imports are absent by source.
func TestDiffHasNoIOImports(t *testing.T) {
	src, err := os.ReadFile("propose.go")
	if err != nil {
		t.Fatalf("read propose.go: %v", err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), "propose.go", src, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse propose.go: %v", err)
	}
	for _, spec := range f.Imports {
		if path := spec.Path.Value; path != `"sort"` {
			t.Errorf("propose.go imports %s; the diff must stay pure", path)
		}
	}
}
