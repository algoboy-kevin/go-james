// R62/S21 §3: the table the contract tabulates, asserted against the one
// predicate itself, so the decision is pinned where it is made and not only
// through a verb that renders it.
package status

import (
	"testing"
	"time"

	"github.com/algoboy-kevin/go-james/internal/model"
)

// stalenessCard builds the two facts the verdict reads: observed.provider_id
// (bound or draft) and the last observe entry (or none).
func stalenessCard(providerID, observedAt string) model.Card {
	card := model.Card{Observed: model.ObservedFields{ProviderID: providerID}}
	if observedAt != "" {
		card.ChangeLog = []model.Change{{Field: "state", Verb: "observe", At: observedAt, How: "aws ec2 describe-instances"}}
	}
	return card
}

// TestStaleVerdictIsTheOneTable is R62.1/R62.3: the five rows of S21 §3, decided
// in one function. A draft is never stale whichever stamp it carries; a bound
// card with no observation or one past the window is stale; one inside the
// window is fresh.
func TestStaleVerdictIsTheOneTable(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	maxAge := 24 * time.Hour
	staleStamp := now.Add(-48 * time.Hour).Format(time.RFC3339)
	freshStamp := now.Add(-time.Hour).Format(time.RFC3339)

	cases := []struct {
		name      string
		card      model.Card
		wantStale bool
		wantWhy   string
	}{
		{name: "draft-never-observed", card: stalenessCard("", ""), wantStale: false, wantWhy: ReasonDraft},
		{name: "draft-observed", card: stalenessCard("", staleStamp), wantStale: false, wantWhy: ReasonDraft},
		{name: "bound-never-observed", card: stalenessCard("i-0123456789abcdef0", ""), wantStale: true, wantWhy: ReasonNeverObserved},
		{name: "bound-stale", card: stalenessCard("i-0123456789abcdef0", staleStamp), wantStale: true, wantWhy: ReasonOlderThan},
		{name: "bound-fresh", card: stalenessCard("i-0123456789abcdef0", freshStamp), wantStale: false, wantWhy: ReasonFresh},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := StaleVerdict(tc.card, maxAge, now)
			if got.Stale != tc.wantStale || got.Reason != tc.wantWhy {
				t.Fatalf("StaleVerdict = %+v, want stale=%t reason=%q", got, tc.wantStale, tc.wantWhy)
			}
		})
	}
}

// TestStaleFindingsWithholdsWhatTheVerdictCallsFresh is R62.1 on the finding
// slice: a stale finding for a card the verdict calls fresh is dropped, and a
// finding for a card the caller could not decode is kept rather than hidden.
func TestStaleFindingsWithholdsWhatTheVerdictCallsFresh(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	maxAge := 24 * time.Hour
	finding := func(path string) model.Finding {
		return model.Finding{Code: StaleCode, Severity: model.SeverityWarning, Card: path}
	}
	other := model.Finding{Code: MismatchCode, Severity: model.SeverityWarning, Card: "machines/draft.yaml"}
	findings := []model.Finding{
		finding("machines/draft.yaml"),
		finding("machines/bound.yaml"),
		finding("machines/undecodable.yaml"),
		other,
	}
	cards := map[string]model.Card{
		"machines/draft.yaml": stalenessCard("", ""),
		"machines/bound.yaml": stalenessCard("i-0123456789abcdef0", ""),
	}

	got := StaleFindings(findings, cards, maxAge, now)
	if len(got) != 3 {
		t.Fatalf("StaleFindings kept %d findings, want 3: %+v", len(got), got)
	}
	for _, f := range got {
		if f.Code == StaleCode && f.Card == "machines/draft.yaml" {
			t.Fatal("a stale finding survived for a card the verdict calls a draft")
		}
	}
	var keptBound, keptUndecodable bool
	for _, f := range got {
		if f.Code != StaleCode {
			continue
		}
		switch f.Card {
		case "machines/bound.yaml":
			keptBound = true
		case "machines/undecodable.yaml":
			keptUndecodable = true
		}
	}
	if !keptBound {
		t.Fatal("StaleFindings dropped the stale finding of a bound, never-observed card")
	}
	if !keptUndecodable {
		t.Fatal("StaleFindings dropped a finding for a card it could not decode")
	}
}
