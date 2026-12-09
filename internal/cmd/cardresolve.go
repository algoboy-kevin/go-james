// One card resolver for every verb (R52/S16 §1-2). The read verbs resolve a
// reference through findCard; the write verbs must accept exactly the same
// spellings in exactly the same order (id, name, file name, stem,
// store-relative path) and must refuse an ambiguous name instead of taking the
// first match. This file is the single store-backed path both `set` and
// `observe` take, so the two cannot drift from each other or from the read
// verbs.
package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/algoboy-kevin/go-james/internal/cmd/resolve"
	"github.com/algoboy-kevin/go-james/internal/model"
	cardstore "github.com/algoboy-kevin/go-james/internal/store"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// ambiguousCardCode is the stable refusal for a reference that names more than
// one card. S16 §1 rules that ambiguity refuses and lists the candidates: a
// silent first match would write to a card the owner did not name.
const ambiguousCardCode = "ambiguous_reference"

// resolvedCard is one card proven to sit inside <root>/machines.
type resolvedCard struct {
	// Name is the store-relative name the store listed (machines/<file>).
	Name string
	// Path is the absolute file the reference proved.
	Path string
}

// resolveWriteCard resolves ref against the store at root through the one S16
// order (id, name, file name, stem, store-relative path). It performs no
// write and proves the resolved file is a card directly inside
// <root>/machines before returning, so no verb can be pointed outside the
// store by a name. Whether the card decodes is the caller's strict read.
func resolveWriteCard(root, ref string) (resolvedCard, *setProblem) {
	if err := cardstore.CheckRef(ref); err != nil {
		return resolvedCard{}, cardRefProblem(root, ref, err)
	}
	cards, problem := indexStoreCards(root)
	if problem != nil {
		return resolvedCard{}, problem
	}
	hit, _, err := resolve.CardRef(ref, cards)
	if err != nil {
		var ambiguous *resolve.AmbiguousError
		switch {
		case errors.As(err, &ambiguous):
			return resolvedCard{}, &setProblem{
				Code:    ambiguousCardCode,
				Field:   "card",
				Message: ambiguous.Error(),
				Fix:     "address the card by its immutable id (james list --json), then run the command again",
			}
		case errors.Is(err, resolve.ErrEmpty):
			return resolvedCard{}, &setProblem{
				Code:    "usage",
				Field:   "card",
				Message: "a card reference cannot be empty",
				Fix:     "name the card by its id, file name or store path, then run the command again",
			}
		default:
			// The reference is well shaped but names nothing. It keeps the
			// read verbs' unresolved_ref spelling so text and JSON agree.
			return resolvedCard{}, &setProblem{
				Code:    unresolvedCardCode,
				Field:   "card",
				Message: fmt.Sprintf("reference %q resolves to no card: searched %s", ref, cardDir(root)),
				Fix:     "check the card exists (james list), then run the command again",
			}
		}
	}
	path, err := cardstore.CardPath(root, hit.Path)
	if err != nil {
		return resolvedCard{}, cardRefProblem(root, ref, err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return resolvedCard{}, cardRefProblem(root, ref, err)
	}
	if !info.Mode().IsRegular() {
		return resolvedCard{}, &setProblem{
			Code:    "unreadable_card",
			Field:   "card",
			Message: fmt.Sprintf("card %q under %s is not a regular file (symlinks are refused)", ref, cardDir(root)),
			Fix:     "replace it with a regular card file, then run the command again",
		}
	}
	return resolvedCard{Name: hit.Path, Path: path}, nil
}

// indexStoreCards lists the store's card files with the identity fields the
// resolver matches on. A card that does not decode is still listed: its file
// name, stem and path remain usable references, and the verb's own strict read
// reports the content problem instead of pretending the file does not exist.
// A missing machines/ directory is an empty store, not a cannot-run error, so
// a miss keeps the read verbs' unresolved_ref refusal.
func indexStoreCards(root string) ([]resolve.Card, *setProblem) {
	store := dirReadStore{root: root}
	names, err := store.List()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, &setProblem{
			Code:    "store_unusable",
			Field:   "card",
			Message: "cannot list the store's machines directory: " + err.Error(),
			Fix:     "run 'james init' first, or make the ~/.james store readable, then run the command again",
		}
	}
	cards := make([]resolve.Card, 0, len(names))
	for _, name := range names {
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		item := resolve.Card{Path: name}
		if data, readErr := store.Read(name); readErr == nil {
			var card model.Card
			_, _ = yamlio.Decode(name, data, &card)
			item.ID, item.Name = card.ID, card.Name
		}
		cards = append(cards, item)
	}
	return cards, nil
}
