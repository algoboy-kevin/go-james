package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/status"
)

// TestShowDerivedFindingsCarryCard is JMS-73: show renders each derived finding
// under the store path, in both the text detail and the JSON envelope.
func TestShowDerivedFindingsCarryCard(t *testing.T) {
	detail := NewShowVerbWithRunner(cardPathDeps(), &watchFakeRunner{})
	var text bytes.Buffer
	detail.SetOut(&text)
	detail.SetArgs([]string{"web-1"})
	if err := detail.Execute(); err != nil {
		if _, ok := err.(*readExit); !ok {
			t.Fatalf("show detail: %v; stdout=%q", err, text.String())
		}
	}
	if got := text.String(); !bytes.Contains([]byte(got), []byte(cardPathName+": derived.freshness ["+status.CodeNoWatch+"]")) {
		t.Fatalf("show text does not prefix the finding with its card: %q", got)
	}

	envelope := NewShowVerbWithRunner(cardPathDeps(), &watchFakeRunner{})
	var out bytes.Buffer
	envelope.SetOut(&out)
	envelope.SetArgs([]string{"web-1", "--json"})
	if err := envelope.Execute(); err != nil {
		if _, ok := err.(*readExit); !ok {
			t.Fatalf("show --json: %v; stdout=%q", err, out.String())
		}
	}
	_, fields, err := output.DecodeEnvelope(out.Bytes())
	if err != nil {
		t.Fatalf("decode show envelope: %v; stdout=%q", err, out.String())
	}
	var findings []model.Finding
	if err := json.Unmarshal(fields["findings"], &findings); err != nil {
		t.Fatalf("decode show findings: %v; raw=%s", err, fields["findings"])
	}
	if len(findings) == 0 {
		t.Fatal("show findings is empty, want the no-watch refusals")
	}
	for _, f := range findings {
		if f.Card != cardPathName {
			t.Fatalf("show finding %+v does not name %s", f, cardPathName)
		}
	}
}

// showScopedCardYAML is one v1.3.0 card: a creation scope, one incarnation and
// a named observation with a timestamp. Every fact the new show surfaces carry
// is present exactly once, so a missing member is visible.
const showScopedCardYAML = `---
id: web-1
name: web-1
adapter: aws
declared:
  purpose: test
  notes: ""
  keep: true
  key_pointer: keys/web-1.pem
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
scope:
  account: dev-profile
  region: us-east-1
incarnations:
  - n: 1
    provider_id: i-fixture
change_log:
  - field: state
    verb: observe
    how: aws ec2 describe-instances
    at: 2023-11-14T22:00:00Z
---
# web-1

the body is never rewritten.
`

// showCardWire is the lower-case projection `show --json` must emit. It is a
// test-local mirror, so the test asserts the wire shape rather than the
// emitter's own type: a Go field name leaking onto the wire fails it.
type showCardWire struct {
	ID           string                `json:"id"`
	Name         string                `json:"name"`
	Adapter      string                `json:"adapter"`
	Declared     map[string]any        `json:"declared"`
	Observed     map[string]any        `json:"observed"`
	Watch        *showWatchWire        `json:"watch"`
	Scope        *showScopeWire        `json:"scope"`
	Incarnations []showIncarnationWire `json:"incarnations"`
	ChangeLog    []showChangeWire      `json:"change_log"`
}

type showScopeWire struct {
	Account string `json:"account"`
	Region  string `json:"region"`
}

type showIncarnationWire struct {
	N          int    `json:"n"`
	ProviderID string `json:"provider_id"`
}

type showChangeWire struct {
	Field string `json:"field"`
	Verb  string `json:"verb"`
	How   string `json:"how"`
	At    string `json:"at"`
}

type showWatchWire struct {
	Paths     []string `json:"paths"`
	Processes []string `json:"processes"`
	Services  []string `json:"services"`
	Freshness string   `json:"freshness"`
}

// runShowCapture runs one show invocation against an injected store.
func runShowCapture(t *testing.T, deps ReadDeps, args ...string) (string, error) {
	t.Helper()
	command := NewShowVerbWithRunner(deps, &watchFakeRunner{})
	var out bytes.Buffer
	command.SetOut(&out)
	command.SilenceUsage = true
	command.SilenceErrors = true
	command.SetArgs(args)
	err := command.Execute()
	return out.String(), err
}

// decodeShowCard returns the envelope's card member as raw key/value pairs.
func decodeShowCard(t *testing.T, stdout string) map[string]json.RawMessage {
	t.Helper()
	_, fields, err := output.DecodeEnvelope([]byte(stdout))
	if err != nil {
		t.Fatalf("decode show envelope: %v; stdout=%q", err, stdout)
	}
	var card map[string]json.RawMessage
	if err := json.Unmarshal(fields["card"], &card); err != nil {
		t.Fatalf("decode show card: %v; raw=%s", err, fields["card"])
	}
	return card
}

// TestShowJSONCardUsesLowerCaseKeys is JMS-83: the card member decodes with the
// snake_case spellings a card uses on disk, under a frozen key set, and the
// old Go-name payload is refused by a strict decoder.
func TestShowJSONCardUsesLowerCaseKeys(t *testing.T) {
	stdout, err := runShowCapture(t, watchDeps([]byte(showScopedCardYAML)), "web-1", "--json")
	if err != nil {
		t.Fatalf("show --json: %v; stdout=%q", err, stdout)
	}
	card := decodeShowCard(t, stdout)

	wantKeys := []string{"adapter", "change_log", "declared", "id", "incarnations", "name", "observed", "scope", "watch"}
	gotKeys := make([]string, 0, len(card))
	for key := range card {
		gotKeys = append(gotKeys, key)
	}
	sort.Strings(gotKeys)
	if strings.Join(gotKeys, ",") != strings.Join(wantKeys, ",") {
		t.Fatalf("card keys = %v, want exactly %v", gotKeys, wantKeys)
	}

	// A strict decoder must accept the payload: an unknown or Go-cased member
	// is a wire break, not a tolerated extra.
	raw, err := json.Marshal(card)
	if err != nil {
		t.Fatalf("re-encode card: %v", err)
	}
	var wire showCardWire
	strict := json.NewDecoder(bytes.NewReader(raw))
	strict.DisallowUnknownFields()
	if err := strict.Decode(&wire); err != nil {
		t.Fatalf("strict decode of the show card failed: %v; raw=%s", err, raw)
	}
	// The same strict decoder refuses the pre-JMS-83 Go-name payload, which is
	// exactly the defect: a consumer written to the documented shape could not
	// decode the old wire at all.
	oldPayload := `{"ID":"web-1","Name":"web-1","Adapter":"aws","Declared":{},"Observed":{},"ChangeLog":[]}`
	old := json.NewDecoder(strings.NewReader(oldPayload))
	old.DisallowUnknownFields()
	if err := old.Decode(&showCardWire{}); err == nil {
		t.Fatal("strict decode accepted the Go-name payload; the test does not discriminate")
	}

	if wire.ID != "web-1" || wire.Name != "web-1" || wire.Adapter != "aws" {
		t.Fatalf("identity = %q/%q/%q, want web-1/web-1/aws", wire.ID, wire.Name, wire.Adapter)
	}
	if wire.Declared["key_pointer"] != "keys/web-1.pem" || wire.Declared["login_user"] != "ubuntu" {
		t.Fatalf("declared = %v, want the card's snake_case members", wire.Declared)
	}
	if wire.Observed["provider_id"] != "i-fixture" || wire.Observed["address"] != "10.0.0.8" {
		t.Fatalf("observed = %v, want the card's snake_case members", wire.Observed)
	}
	if wire.Scope == nil || wire.Scope.Account != "dev-profile" || wire.Scope.Region != "us-east-1" {
		t.Fatalf("scope = %+v, want dev-profile/us-east-1 from the card", wire.Scope)
	}
	if len(wire.Incarnations) != 1 || wire.Incarnations[0].N != 1 || wire.Incarnations[0].ProviderID != "i-fixture" {
		t.Fatalf("incarnations = %+v, want the card's one record", wire.Incarnations)
	}
	if len(wire.ChangeLog) != 1 || wire.ChangeLog[0].Field != "state" ||
		wire.ChangeLog[0].Verb != "observe" || wire.ChangeLog[0].How != "aws ec2 describe-instances" ||
		wire.ChangeLog[0].At != "2023-11-14T22:00:00Z" {
		t.Fatalf("change_log = %+v, want the card's one observation", wire.ChangeLog)
	}
	if wire.Watch != nil {
		t.Fatalf("watch = %+v, want null for a card with no watch block", wire.Watch)
	}
}

// TestShowJSONScopeAbsentIsNull is JMS-83 C-7: a card predating scope emits
// `scope: null` and no account or region is invented for it.
func TestShowJSONScopeAbsentIsNull(t *testing.T) {
	stdout, err := runShowCapture(t, watchDeps([]byte(cardPathCardYAML)), "web-1", "--json")
	if err != nil {
		if _, ok := err.(*readExit); !ok {
			t.Fatalf("show --json: %v; stdout=%q", err, stdout)
		}
	}
	card := decodeShowCard(t, stdout)
	scope, ok := card["scope"]
	if !ok {
		t.Fatal("card has no scope member; a scopeless card must carry scope: null")
	}
	if strings.TrimSpace(string(scope)) != "null" {
		t.Fatalf("scope = %s, want null: a scopeless card's location is UNKNOWN", scope)
	}
	for _, forbidden := range []string{`"account"`, `"region"`} {
		if bytes.Contains(scope, []byte(forbidden)) {
			t.Fatalf("scope = %s invents %s", scope, forbidden)
		}
	}

	var wire showCardWire
	if err := json.Unmarshal(card["scope"], &wire.Scope); err != nil {
		t.Fatalf("decode null scope: %v", err)
	}
	if wire.Scope != nil {
		t.Fatalf("scope decoded to %+v, want nil", wire.Scope)
	}
}

// TestShowTextHeadAddressNextLastObserved is JMS-83's text requirement: the
// default detail gains address, next action and last observation, from the
// card's own facts and the store's one advice rule.
func TestShowTextHeadAddressNextLastObserved(t *testing.T) {
	stdout, err := runShowCapture(t, watchDeps([]byte(showScopedCardYAML)), "web-1")
	if err != nil {
		if _, ok := err.(*readExit); !ok {
			t.Fatalf("show detail: %v; stdout=%q", err, stdout)
		}
	}
	for _, want := range []string{
		"id: web-1\nname: web-1\nadapter: aws\nstate: active\naddress: 10.0.0.8\nstorage: unknown\ncost/day: 2.40\n",
		"next: clean: ",
		"last_observed: 2023-11-14T22:00:00Z\n",
		"liveness: live\nfreshness: UNKNOWN\nservices: UNKNOWN\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("show detail missing %q; got %q", want, stdout)
		}
	}

	// A stale observation changes the advice: the line is computed, not a
	// placeholder, and it names the finding it came from.
	stale := strings.Replace(showScopedCardYAML, "at: 2023-11-14T22:00:00Z", "at: 2023-11-01T10:00:00Z", 1)
	staleText, err := runShowCapture(t, watchDeps([]byte(stale)), "web-1")
	if err != nil {
		if _, ok := err.(*readExit); !ok {
			t.Fatalf("show detail: %v; stdout=%q", err, staleText)
		}
	}
	if !strings.Contains(staleText, "next: stale: last observation \"2023-11-01T10:00:00Z\" is older than 24h0m0s\n") {
		t.Fatalf("stale show detail has no next: stale line; got %q", staleText)
	}

	// A card with no address and no named observation prints the UNKNOWN marker
	// rather than a guessed value.
	bare := strings.Replace(cardPathCardYAML, "  address: 10.0.0.8\n", "  address: \"\"\n", 1)
	text, err := runShowCapture(t, watchDeps([]byte(bare)), "web-1")
	if err != nil {
		if _, ok := err.(*readExit); !ok {
			t.Fatalf("show detail: %v; stdout=%q", err, text)
		}
	}
	if !strings.Contains(text, "address: unknown\n") {
		t.Fatalf("show detail missing address: unknown; got %q", text)
	}
	if !strings.Contains(text, "last_observed: unknown\n") {
		t.Fatalf("show detail missing last_observed: unknown; got %q", text)
	}
	if !strings.Contains(text, "next: stale: last observation \"never\" is older than 24h0m0s\n") {
		t.Fatalf("show detail missing next: stale for a never-observed card; got %q", text)
	}
}

// TestShowBodyAndSectionUnchanged is JMS-83's no-change clause: --body prints
// the stored body byte for byte, --section still refuses an unknown name and
// never writes, and the card bytes are identical after every read.
func TestShowBodyAndSectionUnchanged(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "machines"), 0o755); err != nil {
		t.Fatalf("mkdir store: %v", err)
	}
	path := filepath.Join(root, "machines", "web-1.yaml")
	original := []byte(showScopedCardYAML)
	if err := os.WriteFile(path, original, 0o644); err != nil {
		t.Fatalf("write card: %v", err)
	}
	deps := ReadDeps{Store: dirReadStore{root: root}, Now: cardPathDeps().Now}

	body, err := runShowCapture(t, deps, "web-1", "--body")
	if err != nil {
		t.Fatalf("show --body: %v; stdout=%q", err, body)
	}
	if want := "# web-1\n\nthe body is never rewritten.\n"; body != want {
		t.Fatalf("--body = %q, want the stored body %q", body, want)
	}

	_, err = runShowCapture(t, deps, "web-1", "--section", "no-such-section")
	exit, ok := err.(*readExit)
	if !ok || exit.Code != 2 {
		t.Fatalf("unknown --section error = %v, want a readExit with code 2", err)
	}
	if !strings.Contains(exit.Message, "show does not know section no-such-section") {
		t.Fatalf("unknown --section message = %q", exit.Message)
	}

	// The other two surfaces must not have changed the card either.
	if _, err := runShowCapture(t, deps, "web-1", "--json"); err != nil {
		if _, ok := err.(*readExit); !ok {
			t.Fatalf("show --json: %v", err)
		}
	}
	if _, err := runShowCapture(t, deps, "web-1"); err != nil {
		if _, ok := err.(*readExit); !ok {
			t.Fatalf("show detail: %v", err)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read card after show: %v", err)
	}
	if !bytes.Equal(after, original) {
		t.Fatalf("show wrote the card: before %q, after %q", original, after)
	}
}

// showJSONDerived runs show --json over deps with the injected probe seam and
// returns the envelope plus the command's error. A card whose derived values
// carry findings still renders one envelope and exits 1, so a *readExit is
// expected and any other error is a failure.
func showJSONDerived(t *testing.T, deps ReadDeps, fake *watchFakeRunner, ref string) (output.Header, map[string]json.RawMessage) {
	t.Helper()
	cmd := NewShowVerbWithRunner(deps, fake)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{ref, "--json"})
	if err := cmd.Execute(); err != nil {
		if _, ok := err.(*readExit); !ok {
			t.Fatalf("show --json: %v; stdout=%q", err, out.String())
		}
	}
	h, fields, err := output.DecodeEnvelope(out.Bytes())
	if err != nil {
		t.Fatalf("decode show envelope: %v; stdout=%q", err, out.String())
	}
	return h, fields
}

// TestShowJSONDerivedMemberUnknownWithoutWatch is R35.2 on the show surface: a
// card with no watch block reports all three derived values as the literal
// UNKNOWN, and the member is present rather than absent or empty.
func TestShowJSONDerivedMemberUnknownWithoutWatch(t *testing.T) {
	deps, _ := watchReadDeps(t, watchDraftCardYAML)
	h, fields := showJSONDerived(t, deps, &watchFakeRunner{}, "web-1")
	if h.Command != "show" {
		t.Fatalf("command = %q, want show", h.Command)
	}
	raw, ok := fields["derived"]
	if !ok {
		t.Fatal("show envelope carries no derived member")
	}
	if string(raw) == "{}" || string(raw) == "null" {
		t.Fatalf("derived = %s, want the three UNKNOWN members", raw)
	}
	var derived derivedJSON
	if err := json.Unmarshal(raw, &derived); err != nil {
		t.Fatalf("decode derived: %v; raw=%s", err, raw)
	}
	if derived.Liveness != status.UnknownValue || derived.Freshness != status.UnknownValue {
		t.Errorf("derived liveness/freshness = %q/%q, want UNKNOWN/UNKNOWN", derived.Liveness, derived.Freshness)
	}
	if got := strings.Join(derived.ServiceSet, ","); got != status.UnknownValue {
		t.Errorf("derived service_set = %q, want [UNKNOWN]", got)
	}
	if derived.Card != "machines/web-1.yaml" {
		t.Errorf("derived card = %q, want the store path", derived.Card)
	}
}

// TestShowJSONDerivedMatchesTextAfterSet is R35.2 end to end on show: the real
// `set` verb declares the watch block, then show --json and the show text
// detail report the same computed values.
func TestShowJSONDerivedMatchesTextAfterSet(t *testing.T) {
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
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read card: %v", err)
	}

	_, fields := showJSONDerived(t, deps, cannedWatchRunner(), "web-1")
	var derived derivedJSON
	if err := json.Unmarshal(fields["derived"], &derived); err != nil {
		t.Fatalf("decode derived: %v; raw=%s", err, fields["derived"])
	}
	if derived.Liveness != status.Live || derived.Freshness != status.Fresh {
		t.Errorf("derived liveness/freshness = %q/%q, want live/fresh", derived.Liveness, derived.Freshness)
	}
	if got := strings.Join(derived.ServiceSet, ","); got != "nginx" {
		t.Errorf("derived service_set = %q, want [nginx]", got)
	}

	detail := NewShowVerbWithRunner(deps, cannedWatchRunner())
	var text bytes.Buffer
	detail.SetOut(&text)
	detail.SetArgs([]string{"web-1"})
	if err := detail.Execute(); err != nil {
		if _, ok := err.(*readExit); !ok {
			t.Fatalf("show: %v; stdout=%q", err, text.String())
		}
	}
	want := "liveness: live\nfreshness: fresh\nservices: nginx\n"
	if !strings.Contains(text.String(), want) {
		t.Fatalf("text detail does not report the envelope's values (%+v):\n%s", derived, text.String())
	}

	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, before) {
		t.Errorf("show mutated the card: err=%v equal=%v", err, bytes.Equal(after, before))
	}
}

// TestShowRendersDeclaredDisk is R43.1/R43.2 through the real verbs: `set`
// declares the pair, `show` renders "10 GB gp3" instead of an unspecified disk,
// and per_day becomes "?" because no volume price is known — never the
// instance-only figure, which would omit the disk.
func TestShowRendersDeclaredDisk(t *testing.T) {
	deps, path := watchReadDeps(t, showScopedCardYAML)
	for _, assignment := range []string{"storage_gb=10", "volume_type=gp3"} {
		if stdout, stderr, code := runSet(t, path, assignment); code != ExitOK || stderr != "" {
			t.Fatalf("set %s: exit=%d stderr=%q stdout=%q", assignment, code, stderr, stdout)
		}
	}

	text, err := runShowCapture(t, deps, "web-1")
	if err != nil {
		if _, ok := err.(*readExit); !ok {
			t.Fatalf("show detail: %v; stdout=%q", err, text)
		}
	}
	// cost/day is priced since R44: 0.10/h × 24 + 10 GB × 0.08/GB-month ÷ 30 = 2.43.
	// If the seed's gp3 rate moves, this number moves with it — that coupling is the point.
	// R50: the disk rate comes from the shipped seed, so the storage component is
	// fixture-backed and the marker names the exact probe that would replace it.
	for _, want := range []string{
		"storage: 10 GB gp3\n",
		"cost/day: 2.43 (storage: fixture price - run james catalog set-price gp3 --per-gb-month <rate> --region us-east-1)\n",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("show detail missing %q; got %q", want, text)
		}
	}

	stdout, err := runShowCapture(t, deps, "web-1", "--json")
	if err != nil {
		t.Fatalf("show --json: %v; stdout=%q", err, stdout)
	}
	card := decodeShowCard(t, stdout)
	var declared map[string]any
	if err := json.Unmarshal(card["declared"], &declared); err != nil {
		t.Fatalf("decode declared: %v; raw=%s", err, card["declared"])
	}
	if declared["storage_gb"] != float64(10) || declared["volume_type"] != "gp3" {
		t.Errorf("declared disk = %v/%v, want 10/gp3", declared["storage_gb"], declared["volume_type"])
	}

	// R43.4: a card that declares no disk carries neither member, so its
	// envelope keeps the v1.4.0 shape byte for byte.
	plain, err := runShowCapture(t, watchDeps([]byte(showScopedCardYAML)), "web-1", "--json")
	if err != nil {
		t.Fatalf("show --json without a disk: %v; stdout=%q", err, plain)
	}
	var bare map[string]any
	if err := json.Unmarshal(decodeShowCard(t, plain)["declared"], &bare); err != nil {
		t.Fatalf("decode declared: %v", err)
	}
	for _, absent := range []string{"storage_gb", "volume_type"} {
		if _, ok := bare[absent]; ok {
			t.Errorf("a card that declares no disk emitted declared.%s", absent)
		}
	}
}
