package next

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/status"
)

// TestNextFixedSteps proves every code has pinned step text and that the text
// is chosen by code alone: changing a finding's free-form message, severity or
// fix cannot change a step. The table is enumerated from codes(), so a new
// branch cannot be added without a row here.
func TestNextFixedSteps(t *testing.T) {
	for _, code := range codes() {
		t.Run(code, func(t *testing.T) {
			first := Next(Input{
				Findings: []model.Finding{{Code: code, Card: "a.yaml", Field: "observed.state", Message: "first message", Fix: "first fix"}},
				Cards:    []string{"a.yaml"},
			})
			if first.Code != code {
				t.Fatalf("action code = %q, want %q", first.Code, code)
			}
			if len(first.Steps) == 0 {
				t.Fatal("action has no steps")
			}
			for _, step := range first.Steps {
				if strings.TrimSpace(step) == "" {
					t.Fatal("a fixed step is blank")
				}
			}

			second := Next(Input{
				Findings: []model.Finding{{Code: code, Card: "a.yaml", Field: "observed.state", Message: "totally different message", Fix: "another fix"}},
				Cards:    []string{"a.yaml"},
			})
			if !reflect.DeepEqual(first.Steps, second.Steps) {
				t.Fatalf("steps changed with finding text:\nfirst  = %q\nsecond = %q", first.Steps, second.Steps)
			}
			if !reflect.DeepEqual(stepsFor(code), first.Steps) {
				t.Fatalf("action steps = %q, want pinned table %q", first.Steps, stepsFor(code))
			}
		})
	}

	// A clean store still yields one action with fixed steps.
	clean := Next(Input{})
	if clean.Code != cleanCode || len(clean.Steps) == 0 {
		t.Fatalf("clean action = %+v, want one action with steps", clean)
	}

	// Error findings win over warnings, independent of their order in the
	// caller's slice; the winner is still a single action.
	warnings := model.Finding{Code: string(gates.Stale), Card: "stale.yaml", Message: "stale"}
	errors := model.Finding{Code: string(gates.DuplicateID), Card: "dup.yaml", Message: "duplicate"}
	for _, findings := range [][]model.Finding{{warnings, errors}, {errors, warnings}} {
		got := Next(Input{Findings: findings})
		if got.Code != string(gates.DuplicateID) {
			t.Fatalf("next chose %q, want the error finding %q", got.Code, gates.DuplicateID)
		}
	}

	// A schema refusal names config.yaml as a file to read.
	schema := Next(Input{Findings: []model.Finding{{Code: string(gates.SchemaVersionUnsupported), Card: "config.yaml"}}})
	if !contains(schema.Files, "config.yaml") {
		t.Fatalf("schema action files = %q, want config.yaml", schema.Files)
	}

	// Mismatch and rate codes are the merged status codes, not spellings.
	if !contains(codes(), string(gates.Mismatch)) || !contains(codes(), status.RateInvalidCode) {
		t.Fatal("codes() does not cover the merged status codes")
	}
}

// TestNextWritesNothing proves the rule takes values and returns a value: it
// does not mutate its input, it is deterministic across calls (so it reads no
// clock or environment) and its action carries no timestamp or derived field.
func TestNextWritesNothing(t *testing.T) {
	in := Input{
		Findings: []model.Finding{
			{Code: string(gates.Stale), Card: "b.yaml", Field: "change_log", Message: "last observation is stale", Fix: "refresh it"},
			{Code: string(gates.Mismatch), Card: "a.yaml", Field: "observed.running_build", Message: "build differs", Fix: "align it"},
		},
		Cards: []string{"b.yaml", "a.yaml", "a.yaml"},
	}
	before := Input{
		Findings: append([]model.Finding(nil), in.Findings...),
		Cards:    append([]string(nil), in.Cards...),
	}

	first := Next(in)
	second := Next(in)
	if !reflect.DeepEqual(in, before) {
		t.Fatalf("Next mutated its input:\nbefore = %+v\nafter  = %+v", before, in)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("Next is not deterministic:\nfirst  = %+v\nsecond = %+v", first, second)
	}

	encoded, err := json.Marshal(first)
	if err != nil {
		t.Fatalf("marshal action: %v", err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &members); err != nil {
		t.Fatalf("unmarshal action: %v", err)
	}
	for _, key := range []string{"at", "time", "now", "updated", "cost", "stale"} {
		if _, found := members[key]; found {
			t.Fatalf("action carries time/derived member %q: %s", key, encoded)
		}
	}
	if len(members) != 4 {
		t.Fatalf("action members = %d, want code, reason, files and steps only: %s", len(members), encoded)
	}
}

func contains(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
