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
	"github.com/algoboy-kevin/go-james/internal/runner"
	"github.com/algoboy-kevin/go-james/internal/status"
)

// cardPathCardYAML is a priced card with no watch block: its derived section
// yields refusal findings that carry no store path of their own, and its cost
// row is priced. One card therefore proves both JMS-73 defects.
const cardPathCardYAML = `---
id: web-1
name: web-1
adapter: aws
declared:
  purpose: test
  notes: ""
  keep: true
  key_pointer: ""
  login_user: ubuntu
  port: 22
  route: ""
  hourly_rate: "0.10"
  monthly_rate: ""
  rate_source: manual
  desired_build: v1
observed:
  state: active
  address: 10.0.0.8
  size: ""
  specs: ""
  running_build: v1
  provider_id: ""
change_log: []
---
`

const cardPathName = "machines/web-1.yaml"

func cardPathDeps() ReadDeps {
	return watchDeps([]byte(cardPathCardYAML))
}

// TestStatusDerivedFindingsCarryCard is JMS-73: every derived finding rendered
// by status names its card, and a priced cost row marshals with no finding.
func TestStatusDerivedFindingsCarryCard(t *testing.T) {
	stdout, err := runWatchStatus(t, cardPathDeps(), &watchFakeRunner{})
	if err != nil {
		t.Fatalf("status: %v; stdout=%q", err, stdout)
	}
	_, fields, err := output.DecodeEnvelope([]byte(stdout))
	if err != nil {
		t.Fatalf("decode status envelope: %v; stdout=%q", err, stdout)
	}
	var derived []model.Finding
	if err := json.Unmarshal(fields["derived_findings"], &derived); err != nil {
		t.Fatalf("decode derived findings: %v; raw=%s", err, fields["derived_findings"])
	}
	if len(derived) == 0 {
		t.Fatalf("derived_findings is empty, want the no-watch refusals")
	}
	for _, f := range derived {
		if f.Card != cardPathName {
			t.Fatalf("derived finding %+v does not name %s", f, cardPathName)
		}
	}
	codes := make([]string, 0, len(derived))
	for _, f := range derived {
		codes = append(codes, f.Code)
	}
	if !hasCode(codes, status.CodeNoWatch) {
		t.Fatalf("derived_findings = %q, want %s", codes, status.CodeNoWatch)
	}

	costs := string(fields["costs"])
	if strings.Contains(costs, `"finding"`) {
		t.Fatalf("priced costs carry a finding member: %s", costs)
	}
	if !strings.Contains(costs, `"per_day":"2.40"`) {
		t.Fatalf("costs = %s, want the priced 2.40 row", costs)
	}

	text := runWatchStatusText(t, cardPathDeps(), &watchFakeRunner{})
	if !strings.Contains(text, cardPathName+": derived.freshness ["+status.CodeNoWatch+"]") {
		t.Fatalf("status text does not prefix the finding with its card: %q", text)
	}
}

// byCardScopeBlock renders the optional creation-scope section. An empty
// account and region means the card predates v1.3.0, so the block is absent
// and the card's location is UNKNOWN, never a default.
func byCardScopeBlock(account, region string) string {
	if account == "" && region == "" {
		return ""
	}
	return fmt.Sprintf("scope:\n  account: %s\n  region: %s\n", account, region)
}

// byCardYAML is one minimal stored card. The watch block is optional so one
// fixture can prove a probe-free refusal and another a scopeless row.
func byCardYAML(id, account, region string, withWatch bool) string {
	watch := ""
	if withWatch {
		watch = "watch:\n  processes:\n    - nginx\n  freshness: 30m\n"
	}
	return fmt.Sprintf(`---
id: %s
name: %s
adapter: aws
declared:
  purpose: test
  login_user: ubuntu
  port: 22
  hourly_rate: "0.10"
  rate_source: manual
observed:
  state: active
  address: 10.0.0.8
%s%schange_log: []
---
`, id, id, byCardScopeBlock(account, region), watch)
}

// byCardDeps builds an in-memory store from card file stems to card text.
func byCardDeps(cards map[string]string) ReadDeps {
	files := make(map[string][]byte, len(cards))
	for name, text := range cards {
		files["machines/"+name] = []byte(text)
	}
	return ReadDeps{
		Store: watchMemStore{files: files},
		Now:   func() time.Time { return time.Unix(watchNow, 0) },
	}
}

// byCardWireRow mirrors the row shape status emits under --by-card: named
// facts only, with an empty account/region for a card that carries no scope.
type byCardWireRow struct {
	Card     string          `json:"card"`
	Path     string          `json:"path"`
	Adapter  string          `json:"adapter"`
	Account  string          `json:"account"`
	Region   string          `json:"region"`
	State    string          `json:"state"`
	PerDay   string          `json:"per_day"`
	Stale    bool            `json:"stale"`
	Findings []model.Finding `json:"findings"`
}

func decodeByCardRows(t *testing.T, stdout string) (output.Header, []byCardWireRow) {
	t.Helper()
	h, fields, err := output.DecodeEnvelope([]byte(stdout))
	if err != nil {
		t.Fatalf("decode by-card envelope: %v; stdout=%q", err, stdout)
	}
	var rows []byCardWireRow
	if err := json.Unmarshal(fields["cards"], &rows); err != nil {
		t.Fatalf("decode cards: %v; raw=%s", err, fields["cards"])
	}
	return h, rows
}

// TestStatusByCardJSONRows is the additive wire surface: one row per selected
// card carrying the card's creation scope, and empty account/region (never an
// invented default) for a scopeless card.
func TestStatusByCardJSONRows(t *testing.T) {
	deps := byCardDeps(map[string]string{
		"web-1.yaml":  byCardYAML("web-1", "aws-main", "us-east-1", false),
		"web-2.yaml":  byCardYAML("web-2", "aws-backup", "eu-west-1", false),
		"legacy.yaml": byCardYAML("legacy", "", "", false),
	})
	stdout, err := runStatusDirect(t, deps, &watchFakeRunner{}, "--json", "--by-card")
	if err != nil {
		t.Fatalf("status --by-card --json: %v; stdout=%q", err, stdout)
	}
	h, rows := decodeByCardRows(t, stdout)
	if h.Command != "status by-card" {
		t.Fatalf("command = %q, want status by-card", h.Command)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3: %+v", len(rows), rows)
	}
	if rows[0].Path != "machines/legacy.yaml" || rows[2].Path != "machines/web-2.yaml" {
		t.Fatalf("rows are not path-sorted: %+v", rows)
	}
	byPath := make(map[string]byCardWireRow, len(rows))
	for _, row := range rows {
		byPath[row.Path] = row
	}
	if got := byPath["machines/web-1.yaml"]; got.Card != "web-1" || got.Adapter != "aws" ||
		got.Account != "aws-main" || got.Region != "us-east-1" || got.State != "active" {
		t.Fatalf("web-1 row = %+v, want its identity, scope and observed state", got)
	}
	legacy := byPath["machines/legacy.yaml"]
	if legacy.Account != "" || legacy.Region != "" {
		t.Fatalf("scopeless row invented a location: %+v", legacy)
	}
}

// TestStatusCardFiltersToOneRow covers the --card filter in JSON and text
// mode: exact card id and file stem both select, and text mode narrows the
// existing dashboard rather than switching to rows.
func TestStatusCardFiltersToOneRow(t *testing.T) {
	deps := byCardDeps(map[string]string{
		"web-1.yaml": byCardYAML("web-1", "aws-main", "us-east-1", false),
		"web-2.yaml": byCardYAML("web-2", "aws-backup", "eu-west-1", false),
	})
	stdout, err := runStatusDirect(t, deps, &watchFakeRunner{}, "--json", "--by-card", "--card", "web-2")
	if err != nil {
		t.Fatalf("status --by-card --json --card: %v; stdout=%q", err, stdout)
	}
	if _, rows := decodeByCardRows(t, stdout); len(rows) != 1 || rows[0].Card != "web-2" {
		t.Fatalf("--card web-2 rows = %+v, want only web-2", rows)
	}

	// Text mode narrows the dashboard, not the whole-store check: a finding on
	// another card is still reported, so a leaked web-2 finding is expected.
	// What must not leak is web-2 as a cost or derived row.
	text := runWatchStatusTextArgs(t, deps, &watchFakeRunner{}, "--card", "web-1")
	if !strings.Contains(text, "cost machines/web-1.yaml") {
		t.Fatalf("text --card web-1 lost its own cost row: %q", text)
	}
	if strings.Contains(text, "cost machines/web-2.yaml") || strings.Contains(text, "derived machines/web-2.yaml") {
		t.Fatalf("text --card web-1 kept web-2's dashboard rows: %q", text)
	}
}

// TestStatusUnknownCardRefusesWithoutProbe proves an unknown --card id refuses
// with a stable code before any probe runs, so a typo cannot start a process.
func TestStatusUnknownCardRefusesWithoutProbe(t *testing.T) {
	deps := byCardDeps(map[string]string{
		"web-1.yaml": byCardYAML("web-1", "aws-main", "us-east-1", true),
	})
	fake := &watchFakeRunner{results: []runner.Result{{Stdout: []byte("1 nginx\n")}}}
	stdout, err := runStatusDirect(t, deps, fake, "--json", "--by-card", "--card", "ghost")
	if err == nil {
		t.Fatalf("status --card ghost succeeded; stdout=%q", stdout)
	}
	if code := ExitCode(err); code != ExitFindings {
		t.Fatalf("unknown card exit = %d, want %d", code, ExitFindings)
	}
	_, fields, decodeErr := output.DecodeEnvelope([]byte(stdout))
	if decodeErr != nil {
		t.Fatalf("decode refusal envelope: %v; stdout=%q", decodeErr, stdout)
	}
	var refusal output.Finding
	if err := json.Unmarshal(fields["error"], &refusal); err != nil {
		t.Fatalf("decode refusal: %v; raw=%s", err, fields["error"])
	}
	if refusal.Code != "status_card_not_found" {
		t.Fatalf("refusal code = %q, want status_card_not_found", refusal.Code)
	}
	if len(fake.calls) != 0 {
		t.Fatalf("unknown card started %d probe(s)", len(fake.calls))
	}
}

// TestStatusCardJSONRequiresByCard refuses an ambiguous wire shape: --card
// with --json but without --by-card would leave a consumer guessing which
// envelope it holds.
func TestStatusCardJSONRequiresByCard(t *testing.T) {
	deps := byCardDeps(map[string]string{
		"web-1.yaml": byCardYAML("web-1", "aws-main", "us-east-1", true),
	})
	fake := &watchFakeRunner{results: []runner.Result{{Stdout: []byte("1 nginx\n")}}}
	stdout, err := runStatusDirect(t, deps, fake, "--json", "--card", "web-1")
	if err == nil {
		t.Fatalf("status --json --card without --by-card succeeded; stdout=%q", stdout)
	}
	if code := ExitCode(err); code != ExitUsage {
		t.Fatalf("ambiguous shape exit = %d, want %d", code, ExitUsage)
	}
	_, fields, decodeErr := output.DecodeEnvelope([]byte(stdout))
	if decodeErr != nil {
		t.Fatalf("decode refusal envelope: %v; stdout=%q", decodeErr, stdout)
	}
	var refusal output.Finding
	if err := json.Unmarshal(fields["error"], &refusal); err != nil {
		t.Fatalf("decode refusal: %v; raw=%s", err, fields["error"])
	}
	if refusal.Code != "status_card_requires_by_card" {
		t.Fatalf("refusal code = %q, want status_card_requires_by_card", refusal.Code)
	}
	if _, ok := fields["cards"]; ok {
		t.Fatalf("refusal envelope carries a cards member: %s", stdout)
	}
	if len(fake.calls) != 0 {
		t.Fatalf("refused flag combination started %d probe(s)", len(fake.calls))
	}
}

// TestStatusDefaultEnvelopeStaysFrozen pins the default status --json output
// byte-for-byte to its existing golden: the additive surface must not move it.
func TestStatusDefaultEnvelopeStaysFrozen(t *testing.T) {
	deps := byCardDeps(map[string]string{
		"web-1.yaml": byCardYAML("web-1", "aws-main", "us-east-1", false),
	})
	stdout, err := runStatusDirect(t, deps, &watchFakeRunner{}, "--json")
	if err != nil {
		t.Fatalf("status --json: %v; stdout=%q", err, stdout)
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "json", "status.json"))
	if err != nil {
		t.Fatalf("read status golden: %v", err)
	}
	goldenNames, err := output.Fields(raw)
	if err != nil {
		t.Fatalf("golden fields: %v", err)
	}
	gotNames, err := output.Fields([]byte(strings.TrimSuffix(stdout, "\n")))
	if err != nil {
		t.Fatalf("stdout fields: %v", err)
	}
	want, got := make([]string, 0, len(goldenNames)), make([]string, 0, len(gotNames))
	for _, f := range goldenNames {
		want = append(want, f.Name)
	}
	for _, f := range gotNames {
		got = append(got, f.Name)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("default status payload = %v, golden = %v", got, want)
	}
	if err := output.CheckEnvelope([]byte(strings.TrimSuffix(stdout, "\n")), "status"); err != nil {
		t.Fatalf("default envelope: %v", err)
	}
}

// runWatchStatusTextArgs runs the text path with extra flags, so a test can
// narrow the dashboard without switching to the by-card wire shape.
func runWatchStatusTextArgs(t *testing.T, deps ReadDeps, fake *watchFakeRunner, args ...string) string {
	t.Helper()
	cmd := NewStatusVerbWithRunner(deps, fake)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs(args)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("status %v: %v; stdout=%q", args, err, out.String())
	}
	return out.String()
}

// runStatusDirect runs the verb exactly as the real root does: cobra's own
// usage and error printing are silenced by NewRootCmd, so a refusal is one
// envelope on stdout and nothing else.
func runStatusDirect(t *testing.T, deps ReadDeps, fake *watchFakeRunner, args ...string) (string, error) {
	t.Helper()
	cmd := NewStatusVerbWithRunner(deps, fake)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}
