// R62 / S21 §3: one staleness predicate decides staleness for every verb.
// This file drives the four reporting verbs -- list, status, check and doctor
// -- over the same store in one process and holds their verdicts to one
// another, so a verb that re-derives the comparison cannot stay green while a
// sibling disagrees about the same card.
package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
)

// stalenessCardYAML renders the two stored facts staleness is decided from:
// observed.provider_id (bound or draft) and the last observe entry (or none).
// state is "" for a draft and "active" for a bound machine, so no unrelated
// unsupported-state finding muddies the run.
func stalenessCardYAML(id, providerID, observedAt string) string {
	state := "active"
	if providerID == "" {
		state = `""`
	}
	changeLog := "change_log: []"
	if observedAt != "" {
		changeLog = fmt.Sprintf("change_log:\n  - field: state\n    verb: observe\n    at: %s\n    how: aws ec2 describe-instances --instance-ids %s", observedAt, providerID)
	}
	return fmt.Sprintf(`---
id: %s
name: %s
adapter: aws
declared:
  purpose: staleness
  hourly_rate: "0.10"
  rate_source: manual
observed:
  state: %s
  provider_id: %q
scope:
  account: default
  region: us-east-1
%s
---
`, id, id, state, providerID, changeLog)
}

// stalenessReadDeps writes one card into a throwaway store and returns read
// deps whose clock is the same instant the stale rows are measured against.
func stalenessReadDeps(t *testing.T, now time.Time, yaml string) (ReadDeps, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, ".james")
	dir := filepath.Join(root, "machines")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create store: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "machine.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatalf("write card: %v", err)
	}
	return ReadDeps{
		Store:  dirReadStore{root: root},
		Now:    func() time.Time { return now },
		MaxAge: 24 * time.Hour,
	}, root
}

// listStaleVerdict runs `list --json` and returns the row's stale flag.
func listStaleVerdict(t *testing.T, deps ReadDeps) bool {
	t.Helper()
	verb := NewListVerb(deps)
	var out bytes.Buffer
	verb.SetOut(&out)
	verb.SetArgs([]string{"--json"})
	if err := verb.Execute(); err != nil {
		if _, ok := err.(*readExit); !ok {
			t.Fatalf("list --json: %v; stdout=%q", err, out.String())
		}
	}
	_, fields, err := output.DecodeEnvelope(out.Bytes())
	if err != nil {
		t.Fatalf("decode list envelope: %v; stdout=%q", err, out.String())
	}
	var rows []listRow
	if err := json.Unmarshal(fields["cards"], &rows); err != nil {
		t.Fatalf("decode list cards: %v; raw=%s", err, fields["cards"])
	}
	if len(rows) != 1 {
		t.Fatalf("list rows = %d, want 1", len(rows))
	}
	return rows[0].Stale
}

// statusStaleVerdict runs `status --json` and returns whether the card is in
// the dashboard's stale list.
func statusStaleVerdict(t *testing.T, deps ReadDeps) bool {
	t.Helper()
	verb := NewStatusVerbWithRunner(deps, &watchFakeRunner{})
	var out bytes.Buffer
	verb.SetOut(&out)
	verb.SetErr(&out)
	verb.SetArgs([]string{"--json"})
	if err := verb.Execute(); err != nil {
		if _, ok := err.(*readExit); !ok {
			t.Fatalf("status --json: %v; stdout=%q", err, out.String())
		}
	}
	_, fields, err := output.DecodeEnvelope(out.Bytes())
	if err != nil {
		t.Fatalf("decode status envelope: %v; stdout=%q", err, out.String())
	}
	var stale []string
	if err := json.Unmarshal(fields["stale"], &stale); err != nil {
		t.Fatalf("decode status stale: %v; raw=%s", err, fields["stale"])
	}
	return len(stale) != 0
}

// findingCodesStale reports whether a finding slice carries the stable stale
// code for this card. It is how check and doctor -- both finding surfaces --
// answer the same question list and status answer with a flag.
func findingCodesStale(findings []model.Finding) bool {
	for _, f := range findings {
		if f.Code == "stale" {
			return true
		}
	}
	return false
}

// checkStaleVerdict runs `check --max-age 24h --json` and returns whether the
// findings carry a stale finding. Standard error is kept out of the buffer the
// envelope is decoded from.
func checkStaleVerdict(t *testing.T, root string) bool {
	t.Helper()
	verb := NewCheckVerb(CheckDeps{Store: dirCheckStore{root: root}})
	// check reports its exit code as an error even when it is 0; cobra would
	// then print the usage block after the one-line envelope.
	verb.SilenceUsage = true
	verb.SilenceErrors = true
	var out, errOut bytes.Buffer
	verb.SetOut(&out)
	verb.SetErr(&errOut)
	verb.SetArgs([]string{"--json", "--max-age", "24h"})
	if err := verb.Execute(); err != nil {
		if _, ok := err.(*exitStatus); !ok {
			t.Fatalf("check --json: %v; stdout=%q", err, out.String())
		}
	}
	_, fields, decodeErr := output.DecodeEnvelope(out.Bytes())
	if decodeErr != nil {
		t.Fatalf("decode check envelope: %v; stdout=%q", decodeErr, out.String())
	}
	var findings []model.Finding
	if err := json.Unmarshal(fields["findings"], &findings); err != nil {
		t.Fatalf("decode check findings: %v; raw=%s", err, fields["findings"])
	}
	return findingCodesStale(findings)
}

// doctorStaleVerdict runs `doctor --json` and returns whether the findings
// carry a stale finding.
func doctorStaleVerdict(t *testing.T, deps ReadDeps) bool {
	t.Helper()
	verb := NewDoctorVerb(deps)
	var out bytes.Buffer
	verb.SetOut(&out)
	verb.SetErr(&out)
	verb.SetArgs([]string{"--json"})
	if err := verb.Execute(); err != nil {
		if _, ok := err.(*readExit); !ok {
			t.Fatalf("doctor --json: %v; stdout=%q", err, out.String())
		}
	}
	_, fields, err := output.DecodeEnvelope(out.Bytes())
	if err != nil {
		t.Fatalf("decode doctor envelope: %v; stdout=%q", err, out.String())
	}
	var findings []model.Finding
	if err := json.Unmarshal(fields["findings"], &findings); err != nil {
		t.Fatalf("decode doctor findings: %v; raw=%s", err, fields["findings"])
	}
	return findingCodesStale(findings)
}

// TestDoctorRaisesNoStaleFindingForADraft is R62.3: the v1.7.0 defect verbatim.
// A card with no observed.provider_id, unobserved, must produce no stale finding
// from doctor -- neither in --json nor in the text renderer -- while the same
// finding is still raised for the identical card once it carries a provider id.
func TestDoctorRaisesNoStaleFindingForADraft(t *testing.T) {
	now := time.Now().UTC()
	unobserved := ""
	draftDeps, _ := stalenessReadDeps(t, now, stalenessCardYAML("machine", "", unobserved))
	if doctorStaleVerdict(t, draftDeps) {
		t.Fatal("doctor raised a stale finding for a card with no observed.provider_id")
	}

	doctor := NewDoctorVerb(draftDeps)
	var out bytes.Buffer
	doctor.SetOut(&out)
	doctor.SetErr(&out)
	doctor.SetArgs(nil)
	if err := doctor.Execute(); err != nil {
		if _, ok := err.(*readExit); !ok {
			t.Fatalf("doctor: %v; stdout=%q", err, out.String())
		}
	}
	if strings.Contains(out.String(), "older than") {
		t.Fatalf("doctor text names a stale observation for a draft: %q", out.String())
	}

	// The same card, bound and never observed, must still be stale: the rule is
	// draft-ness, not a blanket silence.
	boundDeps, _ := stalenessReadDeps(t, now, stalenessCardYAML("machine", "i-0123456789abcdef0", unobserved))
	if !doctorStaleVerdict(t, boundDeps) {
		t.Fatal("doctor dropped the stale finding for a bound card that was never observed")
	}
}

// TestStalenessVerbsAgree is R62.2 / R62.3: the five cards S21 §3 tabulates run
// through all four verbs, and every verb must answer the table's verdict. The
// draft rows are the R62.3 defect: doctor used to raise a stale finding for a
// card that has no provider id while list, status and check withheld it.
func TestStalenessVerbsAgree(t *testing.T) {
	now := time.Now().UTC()
	stale := now.Add(-72 * time.Hour).Format(time.RFC3339)
	fresh := now.Add(-1 * time.Hour).Format(time.RFC3339)

	cases := []struct {
		name      string
		provider  string
		observed  string
		wantStale bool
	}{
		{name: "draft-never-observed", provider: "", observed: "", wantStale: false},
		{name: "draft-observed", provider: "", observed: stale, wantStale: false},
		{name: "bound-never-observed", provider: "i-0123456789abcdef0", observed: "", wantStale: true},
		{name: "bound-stale", provider: "i-0123456789abcdef0", observed: stale, wantStale: true},
		{name: "bound-fresh", provider: "i-0123456789abcdef0", observed: fresh, wantStale: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			deps, root := stalenessReadDeps(t, now, stalenessCardYAML("machine", tc.provider, tc.observed))

			verdicts := map[string]bool{
				"list":   listStaleVerdict(t, deps),
				"status": statusStaleVerdict(t, deps),
				"check":  checkStaleVerdict(t, root),
				"doctor": doctorStaleVerdict(t, deps),
			}
			for _, verb := range []string{"list", "status", "check", "doctor"} {
				if verdicts[verb] != tc.wantStale {
					t.Errorf("%s: stale = %t, want %t (all verbs: %v)", verb, verdicts[verb], tc.wantStale, verdicts)
				}
				if verdicts[verb] != verdicts["list"] {
					t.Errorf("%s and list disagree about the same card: %v", verb, verdicts)
				}
			}
		})
	}
}
