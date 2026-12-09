package cmd_test

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/cmd"
	"github.com/algoboy-kevin/go-james/internal/fields"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
)

const truthfulHow = "hermes ops show WEB-1"

// recorder is the injected write boundary. A refusal must never reach it.
type recorder struct {
	batches [][]cmd.Observation
}

func (r *recorder) sink(batch []cmd.Observation) error {
	r.batches = append(r.batches, batch)
	return nil
}

// calls flattens the batches the sink saw, so a single-observation case reads
// exactly as it did before the batch shape.
func (r *recorder) calls() []cmd.Observation {
	var out []cmd.Observation
	for _, batch := range r.batches {
		out = append(out, batch...)
	}
	return out
}

func runObserve(args ...string) (string, string, error, *recorder) {
	rec := &recorder{}
	var stdout, stderr bytes.Buffer
	cmd := cmd.NewObserveVerb(rec.sink)
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return stdout.String(), stderr.String(), err, rec
}

func sampleCard() *model.Card {
	return &model.Card{
		ID: "web-1", Name: "web", Adapter: "do",
		Declared: model.DeclaredFields{
			Purpose: "web server", Keep: true, DesiredBuild: "wave/1-ledger",
			HourlyRate: "0.10", MonthlyRate: "72", RateSource: "catalog",
		},
		Observed: model.ObservedFields{
			State: "draft", Address: "203.0.113.1", RunningBuild: "wave/1-ledger",
		},
	}
}

func cloneCard(c *model.Card) *model.Card {
	data, err := json.Marshal(c)
	if err != nil {
		panic(err)
	}
	var out model.Card
	if err := json.Unmarshal(data, &out); err != nil {
		panic(err)
	}
	return &out
}

var observedGetters = map[string]func(*model.Card) string{
	"state":         func(c *model.Card) string { return c.Observed.State },
	"address":       func(c *model.Card) string { return c.Observed.Address },
	"size":          func(c *model.Card) string { return c.Observed.Size },
	"specs":         func(c *model.Card) string { return c.Observed.Specs },
	"running_build": func(c *model.Card) string { return c.Observed.RunningBuild },
	"provider_id":   func(c *model.Card) string { return c.Observed.ProviderID },
}

// TestObserveRequiresHow is the A11 acceptance test for a missing source. It
// checks the command refuses before the sink and the pure Apply leaves every
// card field untouched, on both the text and --json surfaces.
func TestObserveRequiresHow(t *testing.T) {
	stdout, _, err, rec := runObserve("machines/web-1.yaml", "state=active")
	if err == nil {
		t.Fatal("observe without --how should refuse")
	}
	if code := cmd.ExitCode(err); code != cmd.ExitFindings {
		t.Errorf("exit code = %d, want %d", code, cmd.ExitFindings)
	}
	if len(rec.calls()) != 0 {
		t.Fatalf("sink called %d time(s) on missing --how; want zero writes", len(rec.calls()))
	}
	if !strings.Contains(stdout, "evidence_missing") || !strings.Contains(stdout, "fix:") {
		t.Errorf("text refusal lacks code/fix: %q", stdout)
	}

	card := sampleCard()
	before := cloneCard(card)
	findings := cmd.Apply(card, cmd.Observation{Card: "machines/web-1.yaml", Field: "state", Value: "active"})
	if len(findings) == 0 || findings[0].Code != "evidence_missing" {
		t.Fatalf("Apply findings = %+v, want evidence_missing", findings)
	}
	if !reflect.DeepEqual(card, before) {
		t.Fatal("missing --how changed the card")
	}

	stdout, _, err, rec = runObserve("--json", "machines/web-1.yaml", "state=active")
	if err == nil || cmd.ExitCode(err) != cmd.ExitFindings {
		t.Fatalf("--json refusal err = %v, want ExitFindings", err)
	}
	if len(rec.calls()) != 0 {
		t.Fatalf("--json refusal wrote %d time(s)", len(rec.calls()))
	}
	if err := output.ValidateFinding(envelopeError(t, stdout)); err != nil {
		t.Errorf("JSON refusal finding: %v", err)
	}
	if !strings.Contains(stdout, `"code":"evidence_missing"`) {
		t.Errorf("JSON refusal lacks the stable code: %q", stdout)
	}
}

// TestHowRejectsGuess is the A11 acceptance test for guess-form sources.
func TestHowRejectsGuess(t *testing.T) {
	guesses := []struct{ how, code string }{
		{"I think it is up", "evidence_free_text"},
		{"probably stopped", "evidence_free_text"},
		{"I guess so", "evidence_free_text"},
		{"maybe active", "evidence_free_text"},
		{"seems up", "evidence_free_text"},
		{"the box looks up", "evidence_free_text"},
		{"", "evidence_missing"},
		{"   ", "evidence_missing"},
	}
	for _, tc := range guesses {
		t.Run(tc.how, func(t *testing.T) {
			stdout, _, err, rec := runObserve("machines/web-1.yaml", "state=active", "--how", tc.how)
			if err == nil {
				t.Fatal("guess --how should refuse")
			}
			if len(rec.calls()) != 0 {
				t.Fatalf("sink called %d time(s) on guess --how", len(rec.calls()))
			}
			if !strings.Contains(stdout, tc.code) {
				t.Errorf("refusal %q lacks code %q", stdout, tc.code)
			}
			card := sampleCard()
			before := cloneCard(card)
			findings := cmd.Apply(card, cmd.Observation{
				Card: "machines/web-1.yaml", Field: "state", Value: "active", How: tc.how,
			})
			if len(findings) == 0 || findings[0].Code != tc.code {
				t.Fatalf("Apply findings = %+v, want %s", findings, tc.code)
			}
			if !reflect.DeepEqual(card, before) {
				t.Fatal("guess --how changed the card")
			}
		})
	}
}

func TestObserveRefusesDeclaredFieldWithExactRetry(t *testing.T) {
	for _, name := range fields.Names(fields.Declared) {
		t.Run(name, func(t *testing.T) {
			card := sampleCard()
			before := cloneCard(card)
			findings := cmd.Apply(card, cmd.Observation{
				Card: "c.yaml", Field: name, Value: "x", How: truthfulHow,
			})
			if len(findings) != 1 {
				t.Fatalf("findings = %+v, want one refusal", findings)
			}
			if findings[0].Code != "field_owner_violation" {
				t.Errorf("code = %q, want field_owner_violation", findings[0].Code)
			}
			wantFix := fields.RetryCommand(fields.Set, name)
			if findings[0].Fix != wantFix {
				t.Errorf("fix = %q, want the exact retry command %q", findings[0].Fix, wantFix)
			}
			if !reflect.DeepEqual(card, before) {
				t.Fatal("declared-field refusal changed the card")
			}

			stdout, _, err, rec := runObserve("c.yaml", name+"=x", "--how", truthfulHow)
			if err == nil {
				t.Fatal("declared field should be refused even with truthful --how")
			}
			if len(rec.calls()) != 0 {
				t.Fatalf("sink called %d time(s) on declared field", len(rec.calls()))
			}
			if !strings.Contains(stdout, wantFix) {
				t.Errorf("text refusal %q lacks retry command %q", stdout, wantFix)
			}
		})
	}
}

func TestObserveWritesOnlyObservedField(t *testing.T) {
	for _, name := range fields.Names(fields.Observed) {
		// workloads is keyed: one observation writes one entry, proven by
		// TestObserveWritesOneWorkloadEntry (R38.1).
		if name == "workloads" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			card := sampleCard()
			before := cloneCard(card)
			findings := cmd.Apply(card, cmd.Observation{
				Card: "c.yaml", Field: name, Value: "new-value", How: truthfulHow,
			})
			if len(findings) != 0 {
				t.Fatalf("observed write refused: %+v", findings)
			}
			if !reflect.DeepEqual(card.Declared, before.Declared) {
				t.Error("declared fields changed during an observation")
			}
			for fieldName, get := range observedGetters {
				got, want := get(card), get(before)
				if fieldName == name {
					if got != "new-value" {
						t.Errorf("%s = %q, want new-value", fieldName, got)
					}
				} else if got != want {
					t.Errorf("%s = %q, want unchanged %q", fieldName, got, want)
				}
			}
			if len(card.ChangeLog) != len(before.ChangeLog)+1 {
				t.Fatalf("change log has %d entries, want %d", len(card.ChangeLog), len(before.ChangeLog)+1)
			}
			last := card.ChangeLog[len(card.ChangeLog)-1]
			if last.Field != name || last.Verb != "observe" || last.How != truthfulHow {
				t.Errorf("change entry = %+v, want field=%s verb=observe how=%q", last, name, truthfulHow)
			}
		})
	}
}

func TestObserveRejectsUnknownAndDerivedFields(t *testing.T) {
	cases := []struct{ field, code string }{
		{"cost_per_day", "derived_field_typed"},
		{"stale", "derived_field_typed"},
		{"mismatch", "derived_field_typed"},
		{"progress", "derived_field_typed"},
		{"bogus", "unknown_field"},
	}
	for _, tc := range cases {
		t.Run(tc.field, func(t *testing.T) {
			card := sampleCard()
			before := cloneCard(card)
			findings := cmd.Apply(card, cmd.Observation{
				Card: "c.yaml", Field: tc.field, Value: "x", How: truthfulHow,
			})
			if len(findings) != 1 || findings[0].Code != tc.code {
				t.Fatalf("findings = %+v, want %s", findings, tc.code)
			}
			if !reflect.DeepEqual(card, before) {
				t.Fatal("refusal changed the card")
			}
			_, _, err, rec := runObserve("c.yaml", tc.field+"=x", "--how", truthfulHow)
			if err == nil || len(rec.calls()) != 0 {
				t.Fatalf("err = %v, sink calls = %d; want refusal and zero writes", err, len(rec.calls()))
			}
		})
	}
}

func TestObserveBadArgsNeverWrites(t *testing.T) {
	cases := []struct {
		name string
		args []string
		code string
	}{
		{"no args", nil, "no_card"},
		{"no assignment", []string{"c.yaml"}, "no_assignment"},
		{"second assignment without equals", []string{"c.yaml", "state=active", "extra"}, "bad_assignment"},
		{"no equals", []string{"c.yaml", "state"}, "bad_assignment"},
		{"empty field", []string{"c.yaml", "=active"}, "bad_assignment"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err, rec := runObserve(tc.args...)
			if err == nil {
				t.Fatal("bad args should refuse")
			}
			if len(rec.calls()) != 0 {
				t.Fatalf("sink called %d time(s) on bad args", len(rec.calls()))
			}
			if !strings.Contains(err.Error(), tc.code) && !strings.Contains(err.Error(), "observe needs") &&
				!strings.Contains(err.Error(), "observe takes") {
				t.Errorf("refusal %q does not name %q", err.Error(), tc.code)
			}
		})
	}
}

func TestObserveSuccessCallsSinkOnce(t *testing.T) {
	stdout, _, err, rec := runObserve("c.yaml", "state=active", "--how", truthfulHow)
	if err != nil {
		t.Fatalf("valid observe failed: %v", err)
	}
	if len(rec.calls()) != 1 {
		t.Fatalf("sink calls = %d, want 1", len(rec.calls()))
	}
	want := cmd.Observation{Card: "c.yaml", Field: "state", Value: "active", How: truthfulHow}
	if rec.calls()[0] != want {
		t.Errorf("observation = %+v, want %+v", rec.calls()[0], want)
	}
	if !strings.Contains(stdout, "observe: c.yaml state=active") {
		t.Errorf("text success output = %q", stdout)
	}

	stdout, _, err, rec = runObserve("--json", "c.yaml", "address=203.0.113.9", "--how", truthfulHow)
	if err != nil {
		t.Fatalf("valid --json observe failed: %v", err)
	}
	if err := output.CheckEnvelope([]byte(stdout), "observe"); err != nil {
		t.Errorf("success envelope: %v", err)
	}
	if len(rec.calls()) != 1 || rec.calls()[0].Field != "address" {
		t.Errorf("--json sink calls = %+v, want one address observation", rec.calls())
	}
}

// envelopeError extracts the error member of a refusal envelope for the
// shared A7 finding-shape check.
func envelopeError(t *testing.T, stdout string) []byte {
	t.Helper()
	_, members, err := output.DecodeEnvelope([]byte(stdout))
	if err != nil {
		t.Fatalf("decode refusal envelope: %v (stdout=%q)", err, stdout)
	}
	raw, ok := members["error"]
	if !ok {
		t.Fatalf("refusal envelope has no error member: %q", stdout)
	}
	return raw
}
