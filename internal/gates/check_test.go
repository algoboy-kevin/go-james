package gates_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/algoboy-kevin/go-james/internal/fields"
	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/status"
)

const (
	testPath = "machines/web-1.yaml"
	testNow  = "2026-12-01T11:00:00Z"
)

// TestStateGates proves every A6 row has one stable code, a locating field,
// a severity and an actionable fix. Reused rules (ResolveEvidence, fields and
// status) are exercised through these gates, not reimplemented here.
func TestStateGates(t *testing.T) {
	cases := []struct {
		name     string
		gate     func() model.Finding
		code     string
		severity model.Severity
		field    string
		fixHas   string
	}{
		{"evidence_missing", func() model.Finding {
			return gates.EvidenceGate(testPath, "how", "")
		}, "evidence_missing", model.SeverityError, "how", "--how"},
		{"evidence_free_text", func() model.Finding {
			return gates.EvidenceGate(testPath, "how", "I think it is running")
		}, "evidence_free_text", model.SeverityError, "how", "--how"},
		{"field_owner_violation_declared", func() model.Finding {
			return gates.FieldOwnerGate(testPath, "declared.purpose", fields.Observe)
		}, "field_owner_violation", model.SeverityError, "declared.purpose", "james set"},
		{"field_owner_violation_observed", func() model.Finding {
			return gates.FieldOwnerGate(testPath, "observed.state", fields.Set)
		}, "field_owner_violation", model.SeverityError, "observed.state", "james observe"},
		{"rate_source_unknown", func() model.Finding {
			return gates.RateSourceGate(testPath, "guessed")
		}, status.RateSourceCode, model.SeverityError, "declared.rate_source", "api, catalog or manual"},
		{"plan_required", func() model.Finding {
			return gates.PlanRequiredGate(testPath, "james stop", true, "")
		}, "plan_required", model.SeverityError, "plan", "--plan"},
		{"denied_read", func() model.Finding {
			_, f := gates.DeniedReadGate(testPath, "active", "aws ec2 describe-instances")
			return f
		}, "denied_read", model.SeverityWarning, "observed.state", "UNKNOWN"},
		{"derived_field_typed", func() model.Finding {
			return gates.DerivedFieldGate(testPath, "declared.cost_per_day")
		}, "derived_field_typed", model.SeverityError, "declared.cost_per_day", "computed at read time"},
		{"deleted_card", func() model.Finding {
			return gates.DeletedCardGate(testPath, "absent", "", false)
		}, "deleted_card", model.SeverityError, "observed.state", "destroyed"},
		{"stale", func() model.Finding {
			return gates.StaleGate(testPath, "2026-11-01T10:00:00Z", 24*time.Hour, time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC))
		}, "stale", model.SeverityWarning, "change_log", "older than"},
		{"mismatch", func() model.Finding {
			return gates.MismatchGate(testPath, "v1", "v2")
		}, status.MismatchCode, model.SeverityWarning, "observed.running_build", "differs"},
		{"duplicate_id", func() model.Finding {
			return gates.DuplicateIDGate(testPath, "web-1", "machines/other.yaml")
		}, "duplicate_id", model.SeverityError, "id", "unique"},
		{"unresolved_ref", func() model.Finding {
			return gates.UnresolvedRefGate(testPath, "declared.notes", "card:ghost")
		}, "unresolved_ref", model.SeverityError, "declared.notes", "no card"},
		{"unsupported_state", func() model.Finding {
			return gates.UnsupportedStateGate(testPath, "paused")
		}, "unsupported_state", model.SeverityError, "observed.state", "draft, active, stopped, destroyed"},
		{"schema_version_unsupported", func() model.Finding {
			return gates.SchemaVersionUnsupportedGate("config.yaml", 9, gates.SupportedSchemaVersion)
		}, "schema_version_unsupported", model.SeverityError, "schema_version", "schema_version"},
		{"id_filename_mismatch", func() model.Finding {
			return gates.IDFilenameMismatchGate(testPath, "db-2")
		}, "id_filename_mismatch", model.SeverityError, "id", "file name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := tc.gate()
			if f.Code != tc.code {
				t.Errorf("code = %q, want %q", f.Code, tc.code)
			}
			if f.Severity != tc.severity {
				t.Errorf("severity = %q, want %q", f.Severity, tc.severity)
			}
			if f.Card == "" || f.Field != tc.field {
				t.Errorf("card/field = %q/%q, want a path and %q", f.Card, f.Field, tc.field)
			}
			if f.Message == "" || f.Fix == "" {
				t.Errorf("message and fix must both be set: %+v", f)
			}
			// Reused rules supply their own fix text; assert the actionable
			// text is in the message or the fix, not in one specific member.
			if !strings.Contains(f.Message+" "+f.Fix, tc.fixHas) {
				t.Errorf("message/fix %q / %q does not contain %q", f.Message, f.Fix, tc.fixHas)
			}
		})
	}
}

// TestCodeTableIsComplete proves the central table has exactly the A6 rows
// and the five other stable codes, with one row per code.
func TestCodeTableIsComplete(t *testing.T) {
	want := map[string]bool{
		"evidence_missing": true, "evidence_free_text": true, "field_owner_violation": true,
		"rate_source_unknown": true, "plan_required": true, "denied_read": true,
		"derived_field_typed": true, "deleted_card": true, "stale": true, "mismatch": true,
		"duplicate_id": true, "unresolved_ref": true, "unsupported_state": true,
		"schema_version_unsupported": true, "id_filename_mismatch": true,
	}
	rules := gates.Rules()
	if len(rules) != len(want) {
		t.Fatalf("code table has %d rows, want %d: %+v", len(rules), len(want), rules)
	}
	seen := make(map[string]bool, len(rules))
	for _, r := range rules {
		if seen[string(r.Code)] {
			t.Errorf("code %q appears twice in the table", r.Code)
		}
		seen[string(r.Code)] = true
		if !want[string(r.Code)] {
			t.Errorf("unexpected code %q in table", r.Code)
		}
		if r.Field == "" || r.Fix == "" || r.Severity == "" {
			t.Errorf("incomplete table row: %+v", r)
		}
		if _, ok := gates.RuleOf(r.Code); !ok {
			t.Errorf("RuleOf(%q) missed a table row", r.Code)
		}
	}
	if len(seen) != len(want) {
		t.Fatalf("codes covered = %d, want %d (%v)", len(seen), len(want), seen)
	}
}

// TestStateGatesAllowCleanAndBoundaryInputs proves the gates are not
// over-broad: clean values and exact boundaries produce zero findings.
func TestStateGatesAllowCleanAndBoundaryInputs(t *testing.T) {
	if f := gates.RateSourceGate(testPath, "catalog"); f.Code != "" {
		t.Errorf("named rate source refused: %+v", f)
	}
	if f := gates.PlanRequiredGate(testPath, "james stop", true, "plan-1"); f.Code != "" {
		t.Errorf("confirmed exact plan refused: %+v", f)
	}
	if f := gates.PlanRequiredGate(testPath, "james stop", false, ""); f.Code != "" {
		t.Errorf("unconfirmed plan refused: %+v", f)
	}
	if f := gates.DerivedFieldGate(testPath, "declared.purpose"); f.Code != "" {
		t.Errorf("owned declared field reported as derived: %+v", f)
	}
	if state, f := gates.DeniedReadGate(testPath, "active", ""); state != "active" || f.Code != "" {
		t.Errorf("empty call changed state or produced a finding: %q, %+v", state, f)
	}
	if f := gates.DeletedCardGate(testPath, "destroyed", "retired", true); f.Code != "" {
		t.Errorf("destroyed with reason and log refused: %+v", f)
	}
	now := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	if f := gates.StaleGate(testPath, "2026-11-30T11:00:00Z", 24*time.Hour, now); f.Code != "" {
		t.Errorf("exactly max-age old was called stale: %+v", f)
	}
	if f := gates.MismatchGate(testPath, "v1", "v1"); f.Code != "" {
		t.Errorf("equal build tags reported as mismatch: %+v", f)
	}
	if f := gates.UnsupportedStateGate(testPath, "draft"); f.Code != "" {
		t.Errorf("published state refused: %+v", f)
	}
	if f := gates.IDFilenameMismatchGate(testPath, "web-1"); f.Code != "" {
		t.Errorf("matching id/filename refused: %+v", f)
	}
}

// TestDeniedReadNeverLowersState is the A7/R5 invariant: a denial returns the
// state it was given for every published state, plus a warning only.
func TestDeniedReadNeverLowersState(t *testing.T) {
	for _, state := range append(gates.AllowedStates(), "UNKNOWN") {
		got, f := gates.DeniedReadGate(testPath, state, "GET /v1/machines/web-1")
		if got != state {
			t.Errorf("state %q became %q after a denied read", state, got)
		}
		if f.Code != "denied_read" || f.Severity != model.SeverityWarning {
			t.Errorf("denied read finding = %+v, want a warning", f)
		}
	}
}

// tempStore is a file-backed store rooted at t.TempDir(): no real ~/.james,
// no cloud and no credential value is read.
type tempStore struct{ root string }

func (s tempStore) List() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(s.root, "machines"))
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		out = append(out, "machines/"+e.Name())
	}
	return out, nil
}

func (s tempStore) Read(name string) ([]byte, error) {
	return os.ReadFile(filepath.Join(s.root, filepath.FromSlash(name)))
}

type failListStore struct{}

func (failListStore) List() ([]string, error)     { return nil, os.ErrPermission }
func (failListStore) Read(string) ([]byte, error) { return nil, os.ErrPermission }

type failReadStore struct{}

func (failReadStore) List() ([]string, error)     { return []string{testPath}, nil }
func (failReadStore) Read(string) ([]byte, error) { return nil, os.ErrPermission }

// cardYAML renders one strict machine card. Every field the schema requires
// is present, so a test finding can be attributed to the changed value only.
func cardYAML(id, state, desired, running, source, at, notes, body string) string {
	return `---
id: "` + id + `"
name: "Test machine"
adapter: "aws"
declared:
  purpose: "test"
  notes: "` + notes + `"
  keep: true
  key_pointer: ""
  login_user: "ubuntu"
  port: 22
  route: ""
  hourly_rate: "0.10"
  monthly_rate: ""
  rate_source: "` + source + `"
  desired_build: "` + desired + `"
observed:
  state: "` + state + `"
  address: ""
  size: ""
  specs: ""
  running_build: "` + running + `"
  provider_id: ""
change_log:
  - field: "state"
    verb: "observe"
    how: "aws ec2 describe-instances"
    at: "` + at + `"
---
` + body + "\n"
}

func writeCard(t *testing.T, root, name, yaml string) {
	t.Helper()
	dir := filepath.Join(root, "machines")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
}

func hasCode(findings []model.Finding, code string) bool {
	for _, f := range findings {
		if f.Code == code {
			return true
		}
	}
	return false
}

// TestCheckExitCodes proves A7's 0/1/2 mapping on real temp-dir stores, that
// warnings do not fail a run, and that whole-store references become findings
// instead of a crash.
func TestCheckExitCodes(t *testing.T) {
	now, err := time.Parse(time.RFC3339, testNow)
	if err != nil {
		t.Fatal(err)
	}
	const fresh = "2026-12-01T10:00:00Z"
	const old = "2026-11-01T10:00:00Z"

	clean := t.TempDir()
	writeCard(t, clean, "web-1.yaml", cardYAML("web-1", "active", "v1", "v1", "manual", fresh, "", ""))

	stale := t.TempDir()
	writeCard(t, stale, "web-1.yaml", cardYAML("web-1", "active", "v1", "v1", "manual", old, "", ""))

	badState := t.TempDir()
	writeCard(t, badState, "web-1.yaml", cardYAML("web-1", "paused", "v1", "v1", "manual", fresh, "", ""))

	refs := t.TempDir()
	writeCard(t, refs, "web-1.yaml", cardYAML("duplicate", "active", "v1", "v1", "manual", fresh, "card:ghost", ""))
	writeCard(t, refs, "web-2.yaml", cardYAML("duplicate", "active", "v1", "v1", "manual", fresh, "", ""))

	unsupported := []byte("---\nschema_version: 9\n")

	cases := []struct {
		name string
		opts gates.Options
		code int
		want string // a code that must appear, when any
	}{
		{"clean", gates.Options{Store: tempStore{clean}, MaxAge: 24 * time.Hour, Now: now}, 0, ""},
		{"warning is clean", gates.Options{Store: tempStore{stale}, MaxAge: 24 * time.Hour, Now: now}, 0, "stale"},
		{"denied read is a warning", gates.Options{Store: tempStore{clean}, MaxAge: 24 * time.Hour, Now: now,
			DeniedReads: map[string]string{testPath: "GET /v1/machines/web-1"}}, 0, "denied_read"},
		{"strict warning is a finding", gates.Options{Store: tempStore{stale}, MaxAge: 24 * time.Hour, Now: now,
			Strict: true}, 1, "stale"},
		{"error finding", gates.Options{Store: tempStore{badState}, MaxAge: 24 * time.Hour, Now: now}, 1, "unsupported_state"},
		{"cannot list store", gates.Options{Store: failListStore{}}, 2, ""},
		{"cannot read card", gates.Options{Store: failReadStore{}}, 2, ""},
		{"unsupported schema version", gates.Options{Store: tempStore{clean}, Config: unsupported,
			MaxAge: 24 * time.Hour, Now: now}, 2, "schema_version_unsupported"},
		{"whole-store references", gates.Options{Store: tempStore{refs}, MaxAge: 24 * time.Hour, Now: now}, 1, "unresolved_ref"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := gates.Check(tc.opts)
			if got := gates.ExitCode(result); got != tc.code {
				t.Fatalf("exit = %d, want %d (err=%v findings=%+v)", got, tc.code, result.Err, result.Findings)
			}
			if tc.want != "" && !hasCode(result.Findings, tc.want) {
				t.Errorf("no %q finding: %+v", tc.want, result.Findings)
			}
			for _, f := range result.Findings {
				if f.Card == "" || f.Message == "" || f.Fix == "" {
					t.Errorf("finding lacks path/message/fix: %+v", f)
				}
			}
		})
	}

	// Both whole-store codes must be present, not just one of them.
	result := gates.Check(gates.Options{Store: tempStore{refs}, MaxAge: 24 * time.Hour, Now: now})
	if !hasCode(result.Findings, "duplicate_id") || !hasCode(result.Findings, "unresolved_ref") {
		t.Errorf("whole-store findings = %+v, want duplicate_id and unresolved_ref", result.Findings)
	}
}
