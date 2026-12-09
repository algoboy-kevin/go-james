package status_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/status"
)

// TestBuildDraftIsNotStale is R51.1/R51.2: a store holding a draft and a stale
// bound card reports exactly one stale card, counts the draft under state
// draft, and still renders the draft's declared cost — a draft can be costed
// before it exists (S15 §2).
func TestBuildDraftIsNotStale(t *testing.T) {
	now := time.Unix(1_700_003_600, 0)
	draft := model.Card{
		ID:       "draft-1",
		Adapter:  "aws",
		Declared: model.DeclaredFields{RateSource: "manual", HourlyRate: "0.10"},
		// No observation, no provider id: the shape `new` writes.
	}
	bound := model.Card{
		ID:       "bound-1",
		Adapter:  "aws",
		Declared: model.DeclaredFields{RateSource: "manual", HourlyRate: "0.10"},
		Observed: model.ObservedFields{State: "active", ProviderID: "i-0123456789abcdef0"},
	}
	dash := status.Build(status.Input{
		Cards: []status.Card{
			{Path: "machines/draft.yaml", Card: draft},
			{Path: "machines/bound.yaml", Card: bound},
		},
		MaxAge: 24 * time.Hour,
		Now:    now,
	})

	if want := []string{"machines/bound.yaml"}; !reflect.DeepEqual(dash.Stale, want) {
		t.Fatalf("stale = %v, want only the bound card %v", dash.Stale, want)
	}
	counts := map[string]int{}
	for _, row := range dash.Counts {
		counts[row.State] = row.Count
	}
	if counts[model.StateDraft] != 1 || counts["active"] != 1 {
		t.Fatalf("counts = %+v, want one draft and one active", counts)
	}
	if len(dash.Costs) != 2 {
		t.Fatalf("costs = %d rows, want one per card (a draft is still costed)", len(dash.Costs))
	}
	if dash.Costs[0].Card == "machines/draft.yaml" && dash.Costs[0].PerDay != "2.40" {
		t.Fatalf("draft cost = %q, want the declared 2.40", dash.Costs[0].PerDay)
	}
}

// TestDeriveDraftWithholdsInstanceJudgements is R51.5: liveness, freshness and
// the service set stay UNKNOWN and no finding is fabricated, even when a watch
// block and probe facts are supplied.
func TestDeriveDraftWithholdsInstanceJudgements(t *testing.T) {
	now := time.Unix(1_700_003_600, 0)
	card := model.Card{
		Watch: &model.WatchConfig{
			Paths:     []string{"/srv/app"},
			Processes: []string{"nginx"},
			Services:  []string{"nginx"},
			Freshness: "30m",
		},
	}
	facts := status.WatchFacts{
		Processes: []string{"1 nginx -g daemon off"},
		MTimeSec:  now.Unix(),
		MTimeOK:   true,
	}
	section := status.Derive(card, facts, now)
	if section.Liveness != status.UnknownValue || section.Freshness != status.UnknownValue {
		t.Fatalf("draft derived = %+v, want UNKNOWN liveness and freshness", section)
	}
	if !reflect.DeepEqual(section.Services, []string{status.UnknownValue}) {
		t.Fatalf("draft services = %v, want the literal UNKNOWN", section.Services)
	}
	if len(section.Findings) != 0 {
		t.Fatalf("draft findings = %+v, want none", section.Findings)
	}

	// Control: the same card bound to an instance is judged normally, so the
	// UNKNOWN above comes from the draft rule and not from a broken probe.
	card.Observed = model.ObservedFields{State: "active", ProviderID: "i-0123456789abcdef0"}
	bound := status.Derive(card, facts, now)
	if bound.Liveness != status.Live || bound.Freshness != status.Fresh {
		t.Fatalf("bound derived = %+v, want live/fresh", bound)
	}
	if !reflect.DeepEqual(bound.Services, []string{"nginx"}) {
		t.Fatalf("bound services = %v, want [nginx]", bound.Services)
	}
}
