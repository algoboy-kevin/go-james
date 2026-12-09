package resolve_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/cmd/resolve"
)

// cards is one store shape with five distinct ways to name its first card, so
// every precedence level can be exercised on its own.
func cards() []resolve.Card {
	return []resolve.Card{
		{Path: "machines/web-one.yaml", ID: "aws-web-1", Name: "web-one"},
		{Path: "machines/db.yaml", ID: "aws-db-2", Name: "database"},
	}
}

// TestCardRefAcceptsEveryForm pins the S16 §1 order and spellings (R52).
func TestCardRefAcceptsEveryForm(t *testing.T) {
	cases := []struct {
		ref  string
		want string
		form resolve.Form
	}{
		{"aws-web-1", "machines/web-one.yaml", resolve.ByID},
		{"web-one", "machines/web-one.yaml", resolve.ByName},
		{"web-one.yaml", "machines/web-one.yaml", resolve.ByFile},
		{"db", "machines/db.yaml", resolve.ByStem},
		{"machines/web-one.yaml", "machines/web-one.yaml", resolve.ByPath},
		{"machines/db.yaml", "machines/db.yaml", resolve.ByPath},
		{"  aws-db-2  ", "machines/db.yaml", resolve.ByID},
	}
	for _, tc := range cases {
		t.Run(tc.ref, func(t *testing.T) {
			got, form, err := resolve.CardRef(tc.ref, cards())
			if err != nil {
				t.Fatalf("CardRef(%q) error = %v", tc.ref, err)
			}
			if got.Path != tc.want || form != tc.form {
				t.Errorf("CardRef(%q) = %q via %q, want %q via %q", tc.ref, got.Path, form, tc.want, tc.form)
			}
		})
	}
}

// TestCardRefPrefersIDOverEveryLooseForm proves the id wins even when a stem
// or a bare file name spells the same string, which is what R52's "the write
// verbs use the read verbs' order" means in practice.
func TestCardRefPrefersIDOverEveryLooseForm(t *testing.T) {
	shared := []resolve.Card{
		{Path: "machines/a.yaml", ID: "web", Name: "first"},
		{Path: "machines/web.yaml", ID: "other-1", Name: "second"},
	}
	got, form, err := resolve.CardRef("web", shared)
	if err != nil {
		t.Fatalf("CardRef(web) error = %v", err)
	}
	if got.Path != "machines/a.yaml" || form != resolve.ByID {
		t.Fatalf("CardRef(web) = %q via %q, want the exact id machines/a.yaml via id", got.Path, form)
	}
}

// TestCardRefRefusesAmbiguousName is S16 §1's no-silent-first-match rule: two
// cards that answer to one name refuse, and the error lists both files.
func TestCardRefRefusesAmbiguousName(t *testing.T) {
	shared := []resolve.Card{
		{Path: "machines/a.yaml", ID: "aws-a-1", Name: "web"},
		{Path: "machines/b.yaml", ID: "aws-b-2", Name: "web"},
	}
	got, _, err := resolve.CardRef("web", shared)
	var ambiguous *resolve.AmbiguousError
	if !errors.As(err, &ambiguous) {
		t.Fatalf("CardRef(web) error = %v, want *AmbiguousError", err)
	}
	if got.Path != "" {
		t.Errorf("an ambiguous reference returned card %q; want none", got.Path)
	}
	want := []string{"machines/a.yaml", "machines/b.yaml"}
	if !reflect.DeepEqual(ambiguous.Candidates, want) {
		t.Errorf("candidates = %v, want %v", ambiguous.Candidates, want)
	}
	for _, name := range want {
		if !strings.Contains(ambiguous.Error(), name) {
			t.Errorf("error %q does not list %q", ambiguous.Error(), name)
		}
	}
	if !strings.Contains(ambiguous.Error(), "immutable id") {
		t.Errorf("error %q does not say to use the immutable id", ambiguous.Error())
	}
}

// TestCardRefMissAndEmpty pins the two remaining refusals.
func TestCardRefMissAndEmpty(t *testing.T) {
	if _, _, err := resolve.CardRef("   ", cards()); !errors.Is(err, resolve.ErrEmpty) {
		t.Errorf("blank reference error = %v, want ErrEmpty", err)
	}
	if _, _, err := resolve.CardRef("nobody", cards()); !errors.Is(err, resolve.ErrNotFound) {
		t.Errorf("unknown reference error = %v, want ErrNotFound", err)
	}
	// A nested path is never a card: the store's machines/ directory is flat.
	if _, _, err := resolve.CardRef("machines/sub/web-one.yaml", cards()); !errors.Is(err, resolve.ErrNotFound) {
		t.Errorf("nested reference error = %v, want ErrNotFound", err)
	}
}
