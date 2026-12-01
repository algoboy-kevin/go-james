package store

import (
	"go/parser"
	"go/token"
	"os"
	"testing"
)

type fakeStore struct{}

func (fakeStore) List() ([]string, error) { return []string{"a.yaml", "b.yaml"}, nil }

func (fakeStore) Read(name string) ([]byte, error) { return []byte(name), nil }

var _ Store = fakeStore{}

func TestStoreReadOnlyContract(t *testing.T) {
	var s Store = fakeStore{}
	names, err := s.List()
	if err != nil || len(names) != 2 || names[0] != "a.yaml" {
		t.Fatalf("List() = %v, %v; want two names", names, err)
	}
	data, err := s.Read("b.yaml")
	if err != nil || string(data) != "b.yaml" {
		t.Fatalf("Read() = %q, %v; want the name bytes", data, err)
	}
}

// TestStoreHasNoIOImports proves the interface file cannot call file, network
// or clock APIs itself: only a command-layer implementation can do I/O.
func TestStoreHasNoIOImports(t *testing.T) {
	src, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatalf("read store.go: %v", err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), "store.go", src, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse store.go: %v", err)
	}
	for _, spec := range f.Imports {
		path := spec.Path.Value
		switch path {
		case `"os"`, `"net"`, `"net/http"`, `"time"`, `"os/exec"`, `"database/sql"`:
			t.Errorf("store.go imports %s; the interface must stay free of I/O", path)
		}
	}
	if len(f.Imports) != 0 {
		t.Errorf("store.go imports %d packages; want none", len(f.Imports))
	}
}
