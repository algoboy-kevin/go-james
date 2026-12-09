package store_test

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/store"
)

// TestCardPathAcceptsOnlyStoreNames is R49.1/R49.4's pure half: a reference
// names a card file directly in <root>/machines, and every other shape is
// refused with a sentinel a command can map onto one stable code.
func TestCardPathAcceptsOnlyStoreNames(t *testing.T) {
	root := t.TempDir()
	machines := filepath.Join(root, "machines")

	accepted := map[string]string{
		"machines/web-1.yaml":  filepath.Join(machines, "web-1.yaml"),
		"web-1.yaml":           filepath.Join(machines, "web-1.yaml"),
		"./machines/web-1.yml": filepath.Join(machines, "web-1.yml"),
		"machines//web-1.yaml": filepath.Join(machines, "web-1.yaml"),
	}
	for ref, want := range accepted {
		got, err := store.CardPath(root, ref)
		if err != nil {
			t.Errorf("CardPath(%q) refused a store name: %v", ref, err)
			continue
		}
		if got != want {
			t.Errorf("CardPath(%q) = %q, want %q", ref, got, want)
		}
		if !strings.HasPrefix(got, machines+string(filepath.Separator)) {
			t.Errorf("CardPath(%q) = %q, which is outside %s", ref, got, machines)
		}
	}

	refused := map[string]error{
		"":                          store.ErrRefEmpty,
		"   ":                       store.ErrRefEmpty,
		"/etc/passwd":               store.ErrRefAbsolute,
		"/tmp/machines/web-1.yaml":  store.ErrRefAbsolute,
		`\windows\machines\a.yaml`:  store.ErrRefAbsolute,
		"../web-1.yaml":             store.ErrRefEscapes,
		"machines/../config.yaml":   store.ErrRefEscapes,
		"machines/../../escape.yml": store.ErrRefEscapes,
		"a/../../b.yaml":            store.ErrRefEscapes,
		"machines":                  store.ErrRefNotCard,
		"machines/":                 store.ErrRefNotCard,
		"machines/nested/web.yaml":  store.ErrRefNotCard,
	}
	for ref, want := range refused {
		got, err := store.CardPath(root, ref)
		if !errors.Is(err, want) {
			t.Errorf("CardPath(%q) err = %v, want %v", ref, err, want)
		}
		if got != "" {
			t.Errorf("CardPath(%q) returned %q on refusal, want no path", ref, got)
		}
	}
}

// TestCardPathStaysUnderMachinesForEveryRef keeps the escape rule honest: no
// accepted reference can name a path outside <root>/machines, whatever the
// root's own shape.
func TestCardPathStaysUnderMachinesForEveryRef(t *testing.T) {
	root := filepath.Join(t.TempDir(), "nested", "store")
	machines := filepath.Join(root, "machines")
	for _, ref := range []string{
		"machines/a.yaml", "a.yaml", "machines/b.yml", "./machines/c.yaml",
	} {
		got, err := store.CardPath(root, ref)
		if err != nil {
			t.Fatalf("CardPath(%q): %v", ref, err)
		}
		rel, err := filepath.Rel(machines, got)
		if err != nil || strings.HasPrefix(rel, "..") || strings.Contains(rel, string(filepath.Separator)) {
			t.Errorf("CardPath(%q) = %q, which is not a file directly in %s (rel=%q, err=%v)", ref, got, machines, rel, err)
		}
	}
}
