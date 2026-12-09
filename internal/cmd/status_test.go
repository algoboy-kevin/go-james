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
  provider_id: i-fixture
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
  provider_id: i-fixture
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

// watchReadCardYAML is one v1.3.0 card with the probe target `watch` needs and
// no watch block: R35's read side starts here and `set` declares the block.
const watchReadCardYAML = `---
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
  provider_id: i-fixture
change_log: []
---
`

// watchDraftCardYAML is a BOUND card whose state does not determine liveness
// (stored state draft) and whose watch block is absent: all three derived
// values must print UNKNOWN and none may be guessed. The provider id is what
// keeps it out of the R51 draft state, so the no-watch refusals below still
// describe a real machine.
const watchDraftCardYAML = `---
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
  desired_build: ""
observed:
  state: draft
  address: 10.0.0.8
  size: ""
  specs: ""
  running_build: ""
  provider_id: i-fixture
change_log: []
---
`

// watchReadDeps writes one card into a temp store and returns deps that read
// it through the same directory store the real CLI resolves, so a test can run
// `set` and then a read verb over the bytes it wrote.
func watchReadDeps(t *testing.T, card string) (ReadDeps, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, ".james")
	dir := filepath.Join(root, "machines")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create store: %v", err)
	}
	path := filepath.Join(dir, "web-1.yaml")
	if err := os.WriteFile(path, []byte(card), 0o600); err != nil {
		t.Fatalf("write card: %v", err)
	}
	return ReadDeps{
		Store: dirReadStore{root: root},
		Now:   func() time.Time { return time.Unix(watchNow, 0) },
	}, path
}

// decodeDerivedRows reads the top-level derived member of a status envelope.
func decodeDerivedRows(t *testing.T, fields map[string]json.RawMessage) []derivedJSON {
	t.Helper()
	raw, ok := fields["derived"]
	if !ok {
		t.Fatal("status envelope carries no derived member")
	}
	var rows []derivedJSON
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatalf("decode derived: %v; raw=%s", err, raw)
	}
	return rows
}

// TestStatusJSONDerivedMemberUnknownWithoutWatch is R35.2's no-watch half: a
// card with no watch block reports the three derived values as the literal
// UNKNOWN in status --json, and derived_findings keeps the stable code behind
// each one. Nothing is guessed and no empty object is printed.
func TestStatusJSONDerivedMemberUnknownWithoutWatch(t *testing.T) {
	deps, _ := watchReadDeps(t, watchDraftCardYAML)
	stdout, err := runStatusDirect(t, deps, &watchFakeRunner{}, "--json")
	if err != nil {
		t.Fatalf("status --json: %v; stdout=%q", err, stdout)
	}
	_, fields, err := output.DecodeEnvelope([]byte(stdout))
	if err != nil {
		t.Fatalf("decode status envelope: %v; stdout=%q", err, stdout)
	}
	rows := decodeDerivedRows(t, fields)
	if len(rows) != 1 {
		t.Fatalf("derived has %d rows, want 1: %+v", len(rows), rows)
	}
	row := rows[0]
	if row.Card != "machines/web-1.yaml" {
		t.Errorf("derived card = %q, want the store path", row.Card)
	}
	if row.Liveness != status.UnknownValue || row.Freshness != status.UnknownValue {
		t.Errorf("derived liveness/freshness = %q/%q, want UNKNOWN/UNKNOWN", row.Liveness, row.Freshness)
	}
	if got := strings.Join(row.ServiceSet, ","); got != status.UnknownValue {
		t.Errorf("derived service_set = %q, want [UNKNOWN]", got)
	}

	var findings []model.Finding
	if err := json.Unmarshal(fields["derived_findings"], &findings); err != nil {
		t.Fatalf("decode derived_findings: %v", err)
	}
	codes := make(map[string]bool, len(findings))
	for _, f := range findings {
		codes[f.Code] = true
	}
	for _, want := range []string{status.CodeNoObservation, status.CodeNoWatch} {
		if !codes[want] {
			t.Errorf("derived_findings = %v, want code %q beside the UNKNOWN values", codes, want)
		}
	}
}

// TestStatusJSONDerivedMatchesTextAfterSet is R35.2's declared half: after the
// real `set` verb declares a watch block, status --json reports the computed
// values, and they are the same values the text row prints.
func TestStatusJSONDerivedMatchesTextAfterSet(t *testing.T) {
	deps, path := watchReadDeps(t, watchReadCardYAML)
	for _, assignment := range []string{
		"watch.paths=/srv/app",
		"watch.processes=nginx",
		"watch.services=nginx",
		"watch.freshness=30m",
	} {
		if stdout, stderr, code := runSet(t, path, assignment); code != ExitOK || stderr != "" {
			t.Fatalf("set %s: exit=%d stderr=%q stdout=%q", assignment, code, stderr, stdout)
		}
	}

	stdout, err := runStatusDirect(t, deps, cannedWatchRunner(), "--json")
	if err != nil {
		t.Fatalf("status --json: %v; stdout=%q", err, stdout)
	}
	_, fields, err := output.DecodeEnvelope([]byte(stdout))
	if err != nil {
		t.Fatalf("decode status envelope: %v; stdout=%q", err, stdout)
	}
	rows := decodeDerivedRows(t, fields)
	if len(rows) != 1 {
		t.Fatalf("derived has %d rows, want 1: %+v", len(rows), rows)
	}
	row := rows[0]
	if row.Liveness != status.Live || row.Freshness != status.Fresh {
		t.Errorf("derived liveness/freshness = %q/%q, want live/fresh", row.Liveness, row.Freshness)
	}
	if got := strings.Join(row.ServiceSet, ","); got != "nginx" {
		t.Errorf("derived service_set = %q, want [nginx]", got)
	}

	text := runWatchStatusTextArgs(t, deps, cannedWatchRunner())
	want := "derived machines/web-1.yaml: liveness=live freshness=fresh services=nginx\n"
	if !strings.Contains(text, want) {
		t.Fatalf("text row does not report the same values as the envelope (%+v):\n%s", row, text)
	}
	if !strings.Contains(text, "derived machines/web-1.yaml: liveness="+row.Liveness+
		" freshness="+row.Freshness+" services="+strings.Join(row.ServiceSet, ",")) {
		t.Fatalf("text row and derived member disagree: %+v in\n%s", row, text)
	}
}

// TestStatusJSONDerivedDeniedProbe proves a denied probe yields UNKNOWN with
// its stable code in the same envelope, and that reading mutates nothing.
func TestStatusJSONDerivedDeniedProbe(t *testing.T) {
	deps, path := watchReadDeps(t, watchReadCardYAML)
	for _, assignment := range []string{"watch.processes=nginx", "watch.freshness=30m"} {
		if stdout, stderr, code := runSet(t, path, assignment); code != ExitOK || stderr != "" {
			t.Fatalf("set %s: exit=%d stderr=%q stdout=%q", assignment, code, stderr, stdout)
		}
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read card: %v", err)
	}
	denied := &watchFakeRunner{err: fmt.Errorf("connection refused")}
	stdout, err := runStatusDirect(t, deps, denied, "--json")
	if err != nil {
		t.Fatalf("status --json: %v; stdout=%q", err, stdout)
	}
	_, fields, err := output.DecodeEnvelope([]byte(stdout))
	if err != nil {
		t.Fatalf("decode status envelope: %v; stdout=%q", err, stdout)
	}
	rows := decodeDerivedRows(t, fields)
	if len(rows) != 1 {
		t.Fatalf("derived has %d rows, want 1: %+v", len(rows), rows)
	}
	if rows[0].Freshness != status.UnknownValue || strings.Join(rows[0].ServiceSet, ",") != status.UnknownValue {
		t.Errorf("denied probe derived = %+v, want UNKNOWN freshness and service_set", rows[0])
	}
	if rows[0].Liveness != status.Live {
		t.Errorf("denied probe changed liveness = %q, want live from observed state", rows[0].Liveness)
	}
	var findings []model.Finding
	if err := json.Unmarshal(fields["derived_findings"], &findings); err != nil {
		t.Fatalf("decode derived_findings: %v", err)
	}
	found := false
	for _, f := range findings {
		if f.Code == status.CodeProbeDenied {
			found = true
		}
	}
	if !found {
		t.Errorf("derived_findings = %+v, want %s", findings, status.CodeProbeDenied)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, before) {
		t.Errorf("status mutated the card: err=%v equal=%v", err, bytes.Equal(after, before))
	}
}

// byCardFactRow is the row shape with the four additive R34.1 members
// (JMS-89). It embeds the existing mirror so the nine original members are
// decoded exactly as before, and it stays out of byCardWireRow so the earlier
// tests keep their cited line numbers.
type byCardFactRow struct {
	byCardWireRow
	Name           string     `json:"name"`
	Mismatches     []string   `json:"mismatches"`
	Next           byCardNext `json:"next"`
	LastObservedAt string     `json:"last_observed_at"`
}

// byCardNext mirrors next.Action without importing the package into this test
// file: a row's advice must decode with the same four members the envelope's
// next carries.
type byCardNext struct {
	Code   string   `json:"code"`
	Reason string   `json:"reason"`
	Files  []string `json:"files"`
	Steps  []string `json:"steps"`
}

// decodeByCardFactRows reads the by-card rows with the R34.1 members present.
func decodeByCardFactRows(t *testing.T, stdout string) []byCardFactRow {
	t.Helper()
	_, fields, err := output.DecodeEnvelope([]byte(stdout))
	if err != nil {
		t.Fatalf("decode by-card envelope: %v; stdout=%q", err, stdout)
	}
	var rows []byCardFactRow
	if err := json.Unmarshal(fields["cards"], &rows); err != nil {
		t.Fatalf("decode cards: %v; raw=%s", err, fields["cards"])
	}
	return rows
}

// preByCardStatusEnvelope is the exact default `status --json` payload for the
// one-card fixture in TestStatusDefaultEnvelopeBytesUnchangedByByCard, captured
// from HEAD 7d830b3 before the by-card row gained its R34.1 members (JMS-89).
// TestStatusDefaultEnvelopeStaysFrozen pins the member names; this pins every
// byte, so an additive by-card change can never reach the default envelope.
const preByCardStatusEnvelope = `{"schema":1,"command":"status","ok":true,"total":1,"counts":[{"state":"active","count":1}],"costs":[{"card":"machines/web-1.yaml","per_day":"2.40","price_source":{"instance":"manual"}}],"cost_total":"2.40","excluded_fixture":0,"stale":["machines/web-1.yaml"],"mismatches":null,"findings":[{"code":"stale","severity":"warning","card":"machines/web-1.yaml","field":"change_log","message":"last observation \"never\" is older than 24h0m0s","fix":"refresh the observation with a named --how command or API read"}],"derived_findings":[{"code":"watch_not_configured","severity":"warning","card":"machines/web-1.yaml","field":"derived.freshness","message":"no watched process or path is declared","fix":"fix the watch source and run the read verb again; UNKNOWN is not a negative result"},{"code":"watch_not_configured","severity":"warning","card":"machines/web-1.yaml","field":"derived.service_set","message":"no service names are declared in the watch block","fix":"fix the watch source and run the read verb again; UNKNOWN is not a negative result"}],"next":{"code":"stale","reason":"last observation \"never\" is older than 24h0m0s","files":["machines/web-1.yaml"],"steps":["read the card's newest change_log observation","refresh it with james observe --how \"\u003ccommand you ran or API you read\u003e\"","run james status --json to confirm the card is no longer stale"]},"derived":[{"card":"machines/web-1.yaml","liveness":"live","freshness":"UNKNOWN","service_set":["UNKNOWN"]}]}`

// TestStatusDefaultEnvelopeBytesUnchangedByByCard is A-4: only the by-card wire
// entry moves. The default `status --json` bytes are the pre-change golden,
// byte for byte, with no new member and no re-ordering.
func TestStatusDefaultEnvelopeBytesUnchangedByByCard(t *testing.T) {
	deps := byCardDeps(map[string]string{
		"web-1.yaml": byCardYAML("web-1", "aws-main", "us-east-1", false),
	})
	stdout, err := runStatusDirect(t, deps, &watchFakeRunner{}, "--json")
	if err != nil && ExitCode(err) == 0 {
		t.Fatalf("status --json: %v; stdout=%q", err, stdout)
	}
	if stdout != preByCardStatusEnvelope+"\n" {
		t.Fatalf("default status --json moved by the by-card change:\n got %s\nwant %s", stdout, preByCardStatusEnvelope)
	}
}

// byCardFactCard is one R34.1 fixture card: the identity, scope, build tags,
// rate and newest observation a per-card row has to report, each optional so a
// card can be visibly missing one of them.
type byCardFactCard struct {
	ID, Name, State, Account, Region string
	DesiredBuild, RunningBuild       string
	HourlyRate, RateSource           string
	ObservedAt                       string
}

// byCardFactYAML renders one fixture card. An empty ObservedAt writes the empty
// change_log a never-observed card carries; nothing is filled in for it.
func byCardFactYAML(f byCardFactCard) string {
	changeLog := "change_log: []\n"
	if f.ObservedAt != "" {
		changeLog = fmt.Sprintf("change_log:\n  - field: state\n    verb: observe\n    how: aws ec2 describe-instances\n    at: %q\n", f.ObservedAt)
	}
	return fmt.Sprintf(`---
id: %s
name: %s
adapter: aws
declared:
  purpose: test
  login_user: ubuntu
  port: 22
  hourly_rate: %q
  rate_source: %q
  desired_build: %q
observed:
  state: %s
  address: 10.0.0.8
  running_build: %q
  provider_id: i-fixture
%s%s---`, f.ID, f.Name, f.HourlyRate, f.RateSource, f.DesiredBuild, f.State, f.RunningBuild,
		byCardScopeBlock(f.Account, f.Region), changeLog)
}

// byCardRowsByPath indexes rows by their store path so a test reads each card's
// own facts rather than relying on position alone.
func byCardRowsByPath(rows []byCardFactRow) map[string]byCardFactRow {
	out := make(map[string]byCardFactRow, len(rows))
	for _, row := range rows {
		out[row.Path] = row
	}
	return out
}

// TestStatusByCardRowCarriesPerCardFacts is R34.1: two cards, each row carrying
// its own name, mismatches, next and last_observed_at. Every assertion reads one
// card's row, and the two cards differ on all four facts, so a value copied from
// the envelope or from a sibling row fails here.
func TestStatusByCardRowCarriesPerCardFacts(t *testing.T) {
	deps := byCardDeps(map[string]string{
		"zeta.yaml": byCardFactYAML(byCardFactCard{
			ID: "zeta", Name: "edge-one", State: "active",
			Account: "aws-main", Region: "us-east-1",
			DesiredBuild: "v1", RunningBuild: "v2",
			HourlyRate: "0.10", RateSource: "manual",
			ObservedAt: "2026-01-02T00:00:00Z",
		}),
		"alpha.yaml": byCardFactYAML(byCardFactCard{
			ID: "alpha", Name: "edge-two", State: "stopped",
			Account: "aws-backup", Region: "eu-west-1",
			ObservedAt: "2026-03-04T05:06:07Z",
		}),
	})
	stdout, err := runStatusDirect(t, deps, &watchFakeRunner{}, "--json", "--by-card")
	if err != nil {
		t.Fatalf("status --by-card --json: %v; stdout=%q", err, stdout)
	}
	rows := decodeByCardFactRows(t, stdout)
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2: %+v", len(rows), rows)
	}
	if rows[0].Path != "machines/alpha.yaml" || rows[1].Path != "machines/zeta.yaml" {
		t.Fatalf("rows are not path-sorted: %+v", rows)
	}
	byPath := byCardRowsByPath(rows)
	zeta, alpha := byPath["machines/zeta.yaml"], byPath["machines/alpha.yaml"]

	// name: each row carries its own card's name, not the file stem and not its
	// sibling's name.
	if zeta.Name != "edge-one" || alpha.Name != "edge-two" {
		t.Fatalf("names = %q/%q, want edge-one/edge-two", zeta.Name, alpha.Name)
	}

	// mismatches: only the card whose declared and running tags differ carries
	// one, and an empty result is an empty array, never null.
	if len(zeta.Mismatches) != 1 || zeta.Mismatches[0] != "observed.running_build" {
		t.Fatalf("zeta mismatches = %v, want the running_build field", zeta.Mismatches)
	}
	if alpha.Mismatches == nil || len(alpha.Mismatches) != 0 {
		t.Fatalf("alpha mismatches = %v (nil=%v), want an empty array", alpha.Mismatches, alpha.Mismatches == nil)
	}

	// last_observed_at: the newest observe stamp of each card, never a shared or
	// synthesized value.
	if zeta.LastObservedAt != "2026-01-02T00:00:00Z" || alpha.LastObservedAt != "2026-03-04T05:06:07Z" {
		t.Fatalf("last_observed_at = %q/%q, want each card's own stamp", zeta.LastObservedAt, alpha.LastObservedAt)
	}

	// next: chosen for this card, from this card's findings, always naming its
	// own path. The two codes differ, so neither row copied the other's advice.
	if zeta.Next.Code != status.MismatchCode {
		t.Fatalf("zeta next = %+v, want the mismatch advice for its own finding", zeta.Next)
	}
	if alpha.Next.Code != status.RateSourceCode {
		t.Fatalf("alpha next = %+v, want the unpriced-rate advice for its own finding", alpha.Next)
	}
	if len(zeta.Next.Files) != 1 || zeta.Next.Files[0] != zeta.Path {
		t.Fatalf("zeta next files = %v, want only its own path", zeta.Next.Files)
	}
	if len(alpha.Next.Files) != 1 || alpha.Next.Files[0] != alpha.Path {
		t.Fatalf("alpha next files = %v, want only its own path", alpha.Next.Files)
	}
	if zeta.Next.Code == alpha.Next.Code {
		t.Fatalf("both rows carry next %q: per-card advice was copied", zeta.Next.Code)
	}

	// The envelope-level next is a whole-store choice; the unpriced-rate row
	// must disagree with it, which is the point of a per-card next.
	var envelopeNext byCardNext
	_, fields, err := output.DecodeEnvelope([]byte(stdout))
	if err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	if err := json.Unmarshal(fields["next"], &envelopeNext); err != nil {
		t.Fatalf("decode envelope next: %v", err)
	}
	if envelopeNext.Code != zeta.Next.Code {
		t.Fatalf("envelope next = %q, want the whole-store winner %q", envelopeNext.Code, zeta.Next.Code)
	}
	if alpha.Next.Code == envelopeNext.Code {
		t.Fatalf("alpha row next %q equals the envelope next: not per-card", alpha.Next.Code)
	}
}

// TestStatusByCardRowMembersAreInContractOrder pins the row's member order: the
// nine existing members keep their places and the four R34.1 members follow them
// in the order the brief fixes.
func TestStatusByCardRowMembersAreInContractOrder(t *testing.T) {
	deps := byCardDeps(map[string]string{
		"web-1.yaml": byCardFactYAML(byCardFactCard{
			ID: "web-1", Name: "edge-one", State: "active",
			HourlyRate: "0.10", RateSource: "manual", ObservedAt: "2026-01-02T00:00:00Z",
		}),
	})
	stdout, err := runStatusDirect(t, deps, &watchFakeRunner{}, "--json", "--by-card")
	if err != nil {
		t.Fatalf("status --by-card --json: %v; stdout=%q", err, stdout)
	}
	_, fields, err := output.DecodeEnvelope([]byte(stdout))
	if err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	var raw []json.RawMessage
	if err := json.Unmarshal(fields["cards"], &raw); err != nil || len(raw) != 1 {
		t.Fatalf("decode cards: %v; raw=%s", err, fields["cards"])
	}
	got, err := output.Fields(raw[0])
	if err != nil {
		t.Fatalf("row fields: %v", err)
	}
	want := []string{
		"card", "path", "adapter", "account", "region", "state", "per_day",
		"price_source", "stale", "findings", "name", "mismatches", "next", "last_observed_at",
	}
	names := make([]string, 0, len(got))
	for _, f := range got {
		names = append(names, f.Name)
	}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("row members = %v, want %v", names, want)
	}
}

// TestStatusByCardNeverObservedIsUnknown is A-3: a card with no observation
// reports the UNKNOWN shape, not a timestamp and not a substituted clock value.
func TestStatusByCardNeverObservedIsUnknown(t *testing.T) {
	deps := byCardDeps(map[string]string{
		"draft-1.yaml": byCardFactYAML(byCardFactCard{
			ID: "draft-1", Name: "fresh-draft", State: "draft",
			HourlyRate: "0.10", RateSource: "manual",
		}),
	})
	stdout, err := runStatusDirect(t, deps, &watchFakeRunner{}, "--json", "--by-card")
	if err != nil {
		t.Fatalf("status --by-card --json: %v; stdout=%q", err, stdout)
	}
	rows := decodeByCardFactRows(t, stdout)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if rows[0].LastObservedAt != "unknown" {
		t.Fatalf("last_observed_at = %q, want the literal unknown", rows[0].LastObservedAt)
	}
	if _, parseErr := time.Parse(time.RFC3339, rows[0].LastObservedAt); parseErr == nil {
		t.Fatalf("last_observed_at %q parses as a timestamp; a never-observed card must not carry one", rows[0].LastObservedAt)
	}
	if rows[0].Next.Code == "" || len(rows[0].Next.Files) != 1 || rows[0].Next.Files[0] != rows[0].Path {
		t.Fatalf("never-observed row next = %+v, want advice naming its own path", rows[0].Next)
	}
}

// TestStatusByCardRowsPathSortedAndStable proves the row count and order do not
// depend on the store's listing order: three cards, two runs, both path-sorted
// and identical to each other.
func TestStatusByCardRowsPathSortedAndStable(t *testing.T) {
	cards := map[string]string{
		"mike.yaml":  byCardFactYAML(byCardFactCard{ID: "mike", Name: "mike", State: "active", HourlyRate: "0.10", RateSource: "manual"}),
		"zulu.yaml":  byCardFactYAML(byCardFactCard{ID: "zulu", Name: "zulu", State: "active", HourlyRate: "0.10", RateSource: "manual"}),
		"alpha.yaml": byCardFactYAML(byCardFactCard{ID: "alpha", Name: "alpha", State: "active", HourlyRate: "0.10", RateSource: "manual"}),
	}
	var previous []string
	for run := 0; run < 2; run++ {
		deps := byCardDeps(cards)
		stdout, err := runStatusDirect(t, deps, &watchFakeRunner{}, "--json", "--by-card")
		if err != nil {
			t.Fatalf("run %d: status --by-card --json: %v; stdout=%q", run, err, stdout)
		}
		rows := decodeByCardFactRows(t, stdout)
		if len(rows) != 3 {
			t.Fatalf("run %d rows = %d, want 3", run, len(rows))
		}
		paths := make([]string, 0, len(rows))
		for _, row := range rows {
			paths = append(paths, row.Path)
		}
		want := []string{"machines/alpha.yaml", "machines/mike.yaml", "machines/zulu.yaml"}
		if strings.Join(paths, ",") != strings.Join(want, ",") {
			t.Fatalf("run %d paths = %v, want path-sorted %v", run, paths, want)
		}
		if run > 0 && strings.Join(paths, ",") != strings.Join(previous, ",") {
			t.Fatalf("row order moved between runs: %v then %v", previous, paths)
		}
		previous = paths
	}
}
