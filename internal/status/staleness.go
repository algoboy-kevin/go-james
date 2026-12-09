// R62/S21 §3: one staleness predicate. This file holds the one decision every
// verb reports through, plus the two helpers that let a verb apply it to a
// finding slice: the stale finding a gate produced is kept or withheld by
// asking the verdict, never by re-deriving the comparison in the verb.
package status

import (
	"path/filepath"
	"strings"
	"time"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// StaleCode is the stable finding code for a stale observation (ARCHITECTURE
// A6). It is spelled beside the predicate rather than in gates so a reporting
// verb can recognise the stale finding without importing gates -- gates already
// imports this package, and one constant is the point of R62.
const StaleCode = "stale"

// Staleness is one card's staleness verdict and the fact behind it. The reason
// is for a test or a diagnosis; no verb prints it, so every surface keeps its
// own wording (R62 keeps the human output unchanged).
type Staleness struct {
	Stale  bool
	Reason string
}

// Reasons the verdict can report. They are values, not sentences a renderer
// quotes, so changing one cannot change a verb's output.
const (
	// ReasonDraft is a card with no observed.provider_id (R51/S15 §1): a
	// draft has no instance whose facts could age, so it is never stale.
	ReasonDraft = "draft: no observed.provider_id"
	// ReasonNoWindow is a non-positive max-age: the caller disabled the rule.
	ReasonNoWindow = "freshness window disabled"
	// ReasonNeverObserved is a bound card with no observe entry: there is
	// nothing to call fresh, so the answer is stale.
	ReasonNeverObserved = "bound card has no observation"
	// ReasonOlderThan is a bound card whose last observation is past the
	// window.
	ReasonOlderThan = "last observation is older than the freshness window"
	// ReasonFresh is a bound card observed inside the window.
	ReasonFresh = "last observation is inside the freshness window"
)

// StaleVerdict is the ONE staleness decision (R62.1). `list`, `status`, `doctor`
// and `check` report through it and none of them re-derives the comparison.
//
// A card with no observed.provider_id is a draft and is never stale, even when
// it carries an observation older than the window: a draft is not a machine
// whose facts age (R62.3, R51.2). A bound card with no readable observation is
// stale, because there is no observation to call fresh. The age comparison is
// strict -- exactly maxAge old is fresh -- and it delegates to Stale so the
// boundary stays the one bare comparison this package has always applied. A
// non-positive maxAge disables the rule.
func StaleVerdict(card model.Card, maxAge time.Duration, now time.Time) Staleness {
	if model.IsDraft(card) {
		return Staleness{Reason: ReasonDraft}
	}
	if maxAge <= 0 {
		return Staleness{Reason: ReasonNoWindow}
	}
	last := strings.TrimSpace(LastObservation(card))
	if last == "" {
		return Staleness{Stale: true, Reason: ReasonNeverObserved}
	}
	if Stale(last, maxAge, now) {
		return Staleness{Stale: true, Reason: ReasonOlderThan}
	}
	return Staleness{Reason: ReasonFresh}
}

// StaleFindings returns findings with the stale finding withheld for every card
// the one verdict says is not stale (R62.1). `status`, `check` and `doctor` call
// it on the gates' finding slice, so a draft can never be raised as stale by one
// verb while another withholds it.
//
// The cards map is the decoded store, keyed by the card path a finding carries.
// A finding for a path that is not in the map is KEPT: a card that did not
// decode is not evidence that its observation is fresh, and a withheld finding
// is a silent one. A non-positive maxAge answers every known card as not stale,
// which is exactly the question a caller that only knows draft paths asks.
func StaleFindings(findings []model.Finding, cards map[string]model.Card, maxAge time.Duration, now time.Time) []model.Finding {
	if len(findings) == 0 {
		return findings
	}
	out := make([]model.Finding, 0, len(findings))
	for _, f := range findings {
		if f.Code == StaleCode {
			if card, known := cards[f.Card]; known && !StaleVerdict(card, maxAge, now).Stale {
				continue
			}
		}
		out = append(out, f)
	}
	return out
}

// ReadCards decodes every machine file of a store into path -> card, skipping
// files that are not YAML and cards that do not decode strictly. It supplies the
// facts StaleVerdict asks for (observed.provider_id and the last observation),
// which no finding carries: the verbs that hold bytes rather than decoded cards
// (`doctor`, `check`) read them through this one function instead of decoding a
// second, differently lenient card.
func ReadCards(files map[string][]byte) map[string]model.Card {
	out := make(map[string]model.Card, len(files))
	for name, data := range files {
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		var card model.Card
		if _, problems := yamlio.Decode(name, data, &card); len(problems) != 0 {
			continue
		}
		out[name] = card
	}
	return out
}
