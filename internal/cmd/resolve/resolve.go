// Package resolve owns the ONE order every verb uses to turn a user-typed
// card reference into a card (S16 §1/§2, R52): exact id, exact card name,
// file name, file stem, then store-relative path. It is pure: a reference and
// a listing in, one card or one refusal out. No file, network, clock or
// stdout I/O, so `show`, `set` and `observe` can share it without any of them
// gaining a write.
//
// Ambiguity is a refusal, never a first match: two cards that answer to the
// same name cannot be told apart by that name, so the caller is handed the
// candidates and asked to use the immutable id.
package resolve

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/algoboy-kevin/go-james/internal/ids"
)

// Card is the slice of one decoded card the resolver needs. Path is the
// store-relative name the store listed (`machines/<file>`); ID and Name are
// the card's identity and are empty when the file did not decode far enough
// to carry them, which still leaves the file/stem/path forms usable.
type Card struct {
	Path string
	ID   string
	Name string
}

// Form names the spelling a reference matched. It is carried so a verb can
// echo how a loose name was understood without re-implementing the order.
type Form string

const (
	ByID   Form = "id"
	ByName Form = "name"
	ByFile Form = "file"
	ByStem Form = "stem"
	ByPath Form = "path"
)

// ErrEmpty is a blank reference: it names no card.
var ErrEmpty = errors.New("card reference is empty")

// ErrNotFound is a reference that matches no card in the listing.
var ErrNotFound = errors.New("no card matches the reference")

// AmbiguousError is two or more cards matching one reference at the same
// precedence level. Ref is the reference as typed, Form the spelling that
// matched, Candidates the store-relative names it matched, sorted so the
// message is deterministic.
type AmbiguousError struct {
	Ref        string
	Form       Form
	Candidates []string
}

func (e *AmbiguousError) Error() string {
	return fmt.Sprintf("card reference %q is ambiguous: %d cards share that %s (%s); address the card by its immutable id",
		e.Ref, len(e.Candidates), e.Form, strings.Join(e.Candidates, ", "))
}

// CardRef resolves ref against cards in the S16 order. It returns the matched
// card and the spelling that matched. A reference that matches more than one
// card at the same level returns *AmbiguousError and never a first match; a
// reference that matches nothing returns ErrNotFound.
func CardRef(ref string, cards []Card) (Card, Form, error) {
	want := strings.TrimSpace(ref)
	if want == "" {
		return Card{}, "", ErrEmpty
	}
	slashed := filepath.ToSlash(want)
	// A bare name names a file directly in machines/, never a path segment.
	// File and stem forms therefore only apply to a segment with no slash, so
	// a store-relative path can only be answered by the last rule.
	bare := !strings.Contains(slashed, "/")

	levels := []struct {
		form  Form
		match func(Card) bool
	}{
		{ByID, func(c Card) bool { return c.ID != "" && c.ID == want }},
		{ByName, func(c Card) bool { return c.Name != "" && c.Name == want }},
		{ByFile, func(c Card) bool {
			return bare && filepath.Base(c.Path) == slashed
		}},
		{ByStem, func(c Card) bool {
			return bare && stem(c.Path) == slashed
		}},
		{ByPath, func(c Card) bool {
			path := filepath.ToSlash(c.Path)
			if path == slashed {
				return true
			}
			return bare && path == ids.MachinesDir+"/"+slashed
		}},
	}

	for _, level := range levels {
		var hits []Card
		for _, card := range cards {
			if level.match(card) {
				hits = append(hits, card)
			}
		}
		switch len(hits) {
		case 0:
			continue
		case 1:
			return hits[0], level.form, nil
		default:
			names := make([]string, 0, len(hits))
			for _, hit := range hits {
				names = append(names, hit.Path)
			}
			sort.Strings(names)
			return Card{}, level.form, &AmbiguousError{
				Ref: want, Form: level.form, Candidates: names,
			}
		}
	}
	return Card{}, "", ErrNotFound
}

// stem is a card file name without its extension: `machines/aws-web-1-2.yaml`
// answers to `aws-web-1-2`.
func stem(path string) string {
	base := filepath.Base(path)
	return strings.TrimSuffix(base, filepath.Ext(base))
}
