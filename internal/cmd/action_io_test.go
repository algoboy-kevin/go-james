package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReplaceAtomicUpdatesExistingCardWithoutLeftovers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "card.yaml")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := replaceAtomic(path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new" {
		t.Fatalf("card = %q, want new", got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".james-apply-") {
			t.Errorf("temp file left behind: %s", e.Name())
		}
	}
}

func TestCardPathRefusesEscape(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, name := range []string{"../etc/passwd", "/etc/passwd", "machines/../../x"} {
		if path, err := cardPath(name); err == nil {
			t.Errorf("cardPath(%q) = %q, want refusal", name, path)
		}
	}
}
