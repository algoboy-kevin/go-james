package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

const (
	testAccount    = "dev-profile"
	testRegion     = "us-east-1"
	testHow        = "james sync --adapter aws"
	testProviderID = "i-0123456789abcdef0"
)

// memoryStore is an in-memory store: it holds card bytes and lists them
// sorted, so a test never needs a real directory.
type memoryStore struct{ cards map[string][]byte }

func (s *memoryStore) List() ([]string, error) {
	names := make([]string, 0, len(s.cards))
	for name := range s.cards {
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

func (s *memoryStore) Read(name string) ([]byte, error) {
	data, ok := s.cards[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	return data, nil
}

func newStore(cards map[string]string) *memoryStore {
	store := &memoryStore{cards: make(map[string][]byte, len(cards))}
	for name, body := range cards {
		store.cards[name] = []byte(body)
	}
	return store
}

// observedFields is the order the card template writes the observed block.
var observedFields = []string{"state", "address", "size", "specs", "running_build", "provider_id"}

// card renders one machine card from its provider name, observed values and
// change-log stamp. An absent field is absent from the YAML, which is how a
// card looks before its first observe.
func card(provider string, observed map[string]string, at string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "---\nid: aws-prod-web-1\nname: prod web\nadapter: %s\n", provider)
	b.WriteString("declared:\n  purpose: production web server\n  rate_source: manual\n  hourly_rate: \"0.10\"\n")
	b.WriteString("observed:\n")
	for _, field := range observedFields {
		value, ok := observed[field]
		if !ok {
			continue
		}
		fmt.Fprintf(&b, "  %s: %q\n", field, value)
	}
	fmt.Fprintf(&b, "change_log:\n  - field: state\n    verb: observe\n    how: hermes ops show\n    at: %s\n---\n", at)
	return b.String()
}

// canned is the observed block that matches the adapter's canned instance, so
// a card built from it produces no proposals. It names a provider id because
// sync only reads a card that addresses an instance.
func canned() map[string]string {
	return map[string]string{
		"state":         "running",
		"address":       "203.0.113.10",
		"size":          "t3.micro",
		"specs":         "2 vCPU / 1 GiB",
		"running_build": "james-1.0.0",
		"provider_id":   testProviderID,
	}
}

// drifted is the observed block that differs from the canned instance on
// exactly two fields.
func drifted() map[string]string {
	return map[string]string{
		"state":         "active",
		"address":       "203.0.113.99",
		"size":          "t3.small",
		"specs":         "2 vCPU / 1 GiB",
		"running_build": "james-1.0.0",
		"provider_id":   testProviderID,
	}
}

// runSync executes one sync verb with the given args.
func executeSync(deps SyncDeps, args ...string) (string, string, error) {
	var stdout, stderr bytes.Buffer
	verb := NewSyncVerb(deps)
	verb.SetOut(&stdout)
	verb.SetErr(&stderr)
	verb.SetArgs(args)
	err := verb.Execute()
	return stdout.String(), stderr.String(), err
}

// awsDeps wires the in-process adapter into deps. The caller keeps the adapter
// to set its canned facts or to read its call counters.
func awsDeps(deps SyncDeps, fake adapter.Adapter) SyncDeps {
	deps.NewAdapter = func(name, account string, regions []string) (adapter.Adapter, error) {
		if name != "aws" {
			return nil, fmt.Errorf("adapter %q is not implemented (known: aws)", name)
		}
		return fake, nil
	}
	return deps
}

// TestSyncPrintsProposalsAndWritesNothing is the R7 acceptance: sync prints
// proposals produced by propose.Diff, each naming the --how, and writes zero
// files to the store.
func TestSyncPrintsProposalsAndWritesNothing(t *testing.T) {
	store := newStore(map[string]string{
		"machines/aws-prod-web-1.yaml": card("aws", drifted(), "2026-12-01T00:00:00Z"),
	})
	before := treeBytes(t, store)

	stdout, _, err := executeSync(awsDeps(SyncDeps{Store: store, Now: time.Unix(0, 0).UTC()},
		adapter.NewAWS(testAccount, []string{testRegion})),
		"--adapter", "aws", "--account", testAccount, "--region", testRegion)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if !strings.Contains(stdout, "aws-prod-web-1.yaml: address 203.0.113.99 -> 203.0.113.10 (how: "+testHow+")") {
		t.Errorf("stdout lacks the address proposal:\n%s", stdout)
	}
	if !strings.Contains(stdout, "aws-prod-web-1.yaml: size t3.small -> t3.micro (how: "+testHow+")") {
		t.Errorf("stdout lacks the size proposal:\n%s", stdout)
	}
	if !strings.Contains(stdout, "2 proposal(s)") {
		t.Errorf("stdout does not report the proposal count:\n%s", stdout)
	}
	if !strings.Contains(stdout, "0 files written") {
		t.Errorf("stdout does not report zero writes:\n%s", stdout)
	}

	if !sameTree(before, treeBytes(t, store)) {
		t.Fatalf("sync changed the store: before %v after %v", before, treeBytes(t, store))
	}
}

// TestSyncJSONEnvelope proves the --json surface names the verb and carries
// the proposals with their observing command.
func TestSyncJSONEnvelope(t *testing.T) {
	store := newStore(map[string]string{
		"machines/aws-prod-web-1.yaml": card("aws", drifted(), "2026-12-01T00:00:00Z"),
	})
	before := treeBytes(t, store)

	stdout, _, err := executeSync(awsDeps(SyncDeps{Store: store, Now: time.Unix(0, 0).UTC()},
		adapter.NewAWS(testAccount, []string{testRegion})),
		"--json", "--adapter", "aws", "--account", testAccount, "--region", testRegion)
	if err != nil {
		t.Fatalf("sync --json: %v", err)
	}
	if err := output.CheckEnvelope([]byte(stdout), "sync"); err != nil {
		t.Fatalf("envelope: %v", err)
	}
	var payload struct {
		Proposals []struct {
			Field string `json:"field"`
			From  string `json:"from"`
			To    string `json:"to"`
			How   string `json:"how"`
		} `json:"proposals"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("decode envelope payload: %v", err)
	}
	if len(payload.Proposals) != 2 {
		t.Fatalf("proposals = %d; want 2", len(payload.Proposals))
	}
	for _, proposal := range payload.Proposals {
		if proposal.How != testHow {
			t.Errorf("proposal %s How = %q; want %q", proposal.Field, proposal.How, testHow)
		}
	}
	if !sameTree(before, treeBytes(t, store)) {
		t.Fatal("sync --json changed the store")
	}
}

// TestSyncDeniedReadIsUnknown is the R9 acceptance: a denied read is reported
// UNKNOWN, never absent or stopped, and no card changes.
func TestSyncDeniedReadIsUnknown(t *testing.T) {
	store := newStore(map[string]string{
		"machines/aws-prod-web-1.yaml": card("aws", canned(), "2026-12-01T00:00:00Z"),
	})
	before := treeBytes(t, store)
	fake := adapter.NewAWS(testAccount, []string{testRegion})
	fake.DenyAllReads = true

	stdout, _, err := executeSync(awsDeps(SyncDeps{Store: store, Now: time.Unix(0, 0).UTC()}, fake),
		"--adapter", "aws", "--account", testAccount, "--region", testRegion)
	if err != nil {
		t.Fatalf("sync on a denied read: %v (a warning must not be an error)", err)
	}
	if !strings.Contains(stdout, "[denied_read]") {
		t.Errorf("stdout lacks the denied_read warning:\n%s", stdout)
	}
	if !strings.Contains(stdout, "UNKNOWN") {
		t.Errorf("stdout does not say the machine is UNKNOWN:\n%s", stdout)
	}
	if !strings.Contains(stdout, "DescribeInstances") {
		t.Errorf("stdout does not name the denied call:\n%s", stdout)
	}
	for _, word := range []string{"-> stopped", "stopped ->", "state stopped", "state: stopped", "state: absent", "state: gone"} {
		if strings.Contains(stdout, word) {
			t.Errorf("a denial was rendered as %q, which is forbidden", word)
		}
	}
	if got := fake.ReadCalls.Load(); got != 1 {
		t.Errorf("ReadCalls = %d; want 1 denied read", got)
	}
	if !sameTree(before, treeBytes(t, store)) {
		t.Fatal("a denied read changed a card")
	}

	stdoutJSON, _, err := executeSync(awsDeps(SyncDeps{Store: store, Now: time.Unix(0, 0).UTC()}, fake),
		"--json", "--adapter", "aws", "--account", testAccount, "--region", testRegion)
	if err != nil {
		t.Fatalf("sync --json on a denied read: %v", err)
	}
	if !strings.Contains(stdoutJSON, `"ok":true`) {
		t.Errorf("a warning must not fail the envelope: %s", stdoutJSON)
	}
	if !strings.Contains(stdoutJSON, `"code":"denied_read"`) {
		t.Errorf("--json denial lacks the stable code: %s", stdoutJSON)
	}
}

// TestSyncMaxAgeSkipsFreshRead is the R18 acceptance: a read inside --max-age
// makes zero provider calls, and the boundary is status.Stale's (exactly max
// age is fresh, one nanosecond older is stale).
func TestSyncMaxAgeSkipsFreshRead(t *testing.T) {
	last := "2026-12-01T00:00:00Z"
	at, err := time.Parse(time.RFC3339, last)
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	for _, tc := range []struct {
		name      string
		now       time.Time
		maxAge    string
		wantCalls int64
		wantSkip  bool
	}{
		{"one hour old", at.Add(time.Hour), "24h", 0, true},
		{"exactly max-age", at.Add(24 * time.Hour), "24h", 0, true},
		{"one nanosecond older", at.Add(24*time.Hour + time.Nanosecond), "24h", 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newStore(map[string]string{
				"machines/aws-prod-web-1.yaml": card("aws", canned(), last),
			})
			before := treeBytes(t, store)
			fake := adapter.NewAWS(testAccount, []string{testRegion})

			stdout, _, err := executeSync(awsDeps(SyncDeps{Store: store, Now: tc.now}, fake),
				"--adapter", "aws", "--account", testAccount, "--region", testRegion, "--max-age", tc.maxAge)
			if err != nil {
				t.Fatalf("sync --max-age: %v", err)
			}
			if got := fake.ReadCalls.Load(); got != tc.wantCalls {
				t.Errorf("ReadCalls = %d; want %d", got, tc.wantCalls)
			}
			if tc.wantSkip {
				if !strings.Contains(stdout, "skipped") {
					t.Errorf("stdout does not report the skipped read:\n%s", stdout)
				}
				if strings.Contains(stdout, "->") {
					t.Errorf("a skipped card still produced a proposal:\n%s", stdout)
				}
			}
			if !sameTree(before, treeBytes(t, store)) {
				t.Fatal("a skipped read changed the store")
			}
		})
	}
}

// TestSyncRefusesSecretAccount is the negative half of the secret rule: a
// credential-shaped --account is refused before any read and the refusal never
// echoes the value.
func TestSyncRefusesSecretAccount(t *testing.T) {
	opaque := strings.Repeat("aB3", 10)
	store := newStore(map[string]string{
		"machines/aws-prod-web-1.yaml": card("aws", canned(), "2026-12-01T00:00:00Z"),
	})
	fake := adapter.NewAWS(testAccount, []string{testRegion})

	_, stdout, err := executeSync(awsDeps(SyncDeps{Store: store, Now: time.Unix(0, 0).UTC()}, fake),
		"--adapter", "aws", "--account", opaque, "--region", testRegion)
	if err == nil {
		t.Fatal("a secret-shaped --account was accepted")
	}
	if !strings.Contains(err.Error(), "secret_value_refused") {
		t.Errorf("refusal %q lacks secret_value_refused", err)
	}
	if strings.Contains(stdout, opaque) {
		t.Error("the refusal echoed the refused value")
	}
	if got := fake.ReadCalls.Load(); got != 0 {
		t.Errorf("ReadCalls = %d after a refusal; want 0", got)
	}
}

// TestSyncRefusesUnknownAdapter proves a provider that is not registered is a
// cannot-run refusal, not a silent skip.
func TestSyncRefusesUnknownAdapter(t *testing.T) {
	store := newStore(map[string]string{
		"machines/do-one.yaml": card("aws", canned(), "2026-12-01T00:00:00Z"),
	})
	fake := adapter.NewAWS(testAccount, []string{testRegion})

	stdout, _, err := executeSync(awsDeps(SyncDeps{Store: store, Now: time.Unix(0, 0).UTC()}, fake),
		"--adapter", "not-a-provider", "--account", testAccount, "--region", testRegion)
	if err == nil {
		t.Fatalf("an unknown adapter was accepted; output:\n%s", stdout)
	}
	if !strings.Contains(err.Error(), "unknown_adapter") {
		t.Errorf("refusal %q lacks unknown_adapter", err)
	}
	if got := fake.ReadCalls.Load(); got != 0 {
		t.Errorf("ReadCalls = %d after an unknown adapter; want 0", got)
	}
}

// TestSyncAllSkipsUnregisteredProvider proves a scan over every adapter skips
// a card whose provider is not implemented and says so, rather than
// pretending the card is current.
func TestSyncAllSkipsUnregisteredProvider(t *testing.T) {
	store := newStore(map[string]string{
		"machines/aws-prod-web-1.yaml": card("aws", map[string]string{
			"state": "active", "address": "203.0.113.99", "size": "t3.small",
			"provider_id": testProviderID,
		}, "2026-12-01T00:00:00Z"),
		"machines/do-one.yaml": card("digitalocean", canned(), "2026-12-01T00:00:00Z"),
	})
	fake := adapter.NewAWS(testAccount, []string{testRegion})

	stdout, _, err := executeSync(awsDeps(SyncDeps{Store: store, Now: time.Unix(0, 0).UTC()}, fake),
		"--account", testAccount, "--region", testRegion)
	if err != nil {
		t.Fatalf("sync --adapter all: %v", err)
	}
	if !strings.Contains(stdout, "address 203.0.113.99 -> 203.0.113.10") {
		t.Errorf("the registered card produced no proposal:\n%s", stdout)
	}
	if !strings.Contains(stdout, "do-one.yaml") || !strings.Contains(stdout, "not registered") {
		t.Errorf("the unregistered provider was skipped without saying so:\n%s", stdout)
	}
}

// treeBytes is the before/after snapshot: every card name and its exact bytes.
func treeBytes(t *testing.T, store syncStore) map[string]string {
	t.Helper()
	names, err := store.List()
	if err != nil {
		t.Fatalf("list store: %v", err)
	}
	out := make(map[string]string, len(names))
	for _, name := range names {
		data, err := store.Read(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		out[name] = string(data)
	}
	return out
}

// sameTree proves the store's bytes are unchanged.
func sameTree(before, after map[string]string) bool {
	if len(before) != len(after) {
		return false
	}
	for name, want := range before {
		got, ok := after[name]
		if !ok || got != want {
			return false
		}
	}
	return true
}

// scriptedRunner is the process-seam double for the sync front door: it
// records each invocation and answers from a script, so a test proves the
// exact AWS CLI call the verb issued without starting a process.
type scriptedRunner struct {
	calls   []runner.Invocation
	results []runner.Result
	errs    []error
}

func (s *scriptedRunner) Run(_ context.Context, inv runner.Invocation) (runner.Result, error) {
	s.calls = append(s.calls, inv)
	i := len(s.calls) - 1
	var res runner.Result
	if i < len(s.results) {
		res = s.results[i]
	}
	if i < len(s.errs) {
		return res, s.errs[i]
	}
	return res, nil
}

// cliDescribePayload is the AWS CLI describe-instances JSON for the card's
// instance: running, t3.micro and the canned address.
const cliDescribePayload = `{
  "Reservations": [
    {"Instances": [
      {
        "InstanceId": "i-0123456789abcdef0",
        "InstanceType": "t3.micro",
        "PublicIpAddress": "203.0.113.10",
        "State": {"Name": "running"},
        "Tags": [{"Key": "Name", "Value": "prod web"}]
      }
    ]}
  ]
}`

// cliHow is the argv the read issues for the test card; sync records it as
// the observation's --how.
const cliHow = "aws --profile default --region us-east-1 ec2 describe-instances " +
	"--instance-ids i-0123456789abcdef0 --output json"

// TestSyncReadsAWSThroughTheCLIWiring is the T3 front-door acceptance: with no
// NewAdapter injected, sync builds the real adapter and reads the card's
// instance through the injected runner, then proposes the parsed facts with
// the exact argv as --how.
func TestSyncReadsAWSThroughTheCLIWiring(t *testing.T) {
	store := newStore(map[string]string{
		"machines/aws-prod-web-1.yaml": card("aws", drifted(), "2026-12-01T00:00:00Z"),
	})
	before := treeBytes(t, store)
	fake := &scriptedRunner{results: []runner.Result{{Stdout: []byte(cliDescribePayload)}}}

	stdout, _, err := executeSync(SyncDeps{Store: store, Now: time.Unix(0, 0).UTC(), Runner: fake},
		"--adapter", "aws", "--account", "default", "--region", testRegion)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if !strings.Contains(stdout, "address 203.0.113.99 -> 203.0.113.10 (how: "+cliHow+")") {
		t.Errorf("stdout lacks the address proposal from the CLI read:\n%s", stdout)
	}
	if !strings.Contains(stdout, "size t3.small -> t3.micro") {
		t.Errorf("stdout lacks the size proposal from the CLI read:\n%s", stdout)
	}
	if !strings.Contains(stdout, "2 proposal(s)") || !strings.Contains(stdout, "0 files written") {
		t.Errorf("stdout does not report the proposal count and zero writes:\n%s", stdout)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("runner calls = %d; want exactly one read", len(fake.calls))
	}
	if fake.calls[0].Program != "aws" {
		t.Errorf("program = %q; want aws", fake.calls[0].Program)
	}
	wantArgs := []string{"--profile", "default", "--region", testRegion,
		"ec2", "describe-instances", "--instance-ids", testProviderID, "--output", "json"}
	if !sameStrings(fake.calls[0].Args, wantArgs) {
		t.Errorf("args = %v; want %v", fake.calls[0].Args, wantArgs)
	}
	if !sameTree(before, treeBytes(t, store)) {
		t.Fatal("sync changed the store")
	}
}

// TestSyncNeverObservesADraftCard is the T3 draft mapping: a card without a
// provider id addresses no instance, so sync skips it before the provider,
// makes zero CLI calls and writes nothing. A read must never promote a draft.
func TestSyncNeverObservesADraftCard(t *testing.T) {
	store := newStore(map[string]string{
		"machines/aws-draft.yaml": card("aws", map[string]string{}, "2026-12-01T00:00:00Z"),
	})
	before := treeBytes(t, store)
	fake := &scriptedRunner{}

	stdout, _, err := executeSync(SyncDeps{Store: store, Now: time.Unix(0, 0).UTC(), Runner: fake},
		"--adapter", "aws", "--account", "default", "--region", testRegion)
	if err != nil {
		t.Fatalf("sync on a draft card: %v", err)
	}
	if len(fake.calls) != 0 {
		t.Fatalf("runner calls = %d; a draft card must not reach a provider", len(fake.calls))
	}
	if !strings.Contains(stdout, "no provider_id") {
		t.Errorf("stdout does not explain the skip:\n%s", stdout)
	}
	if strings.Contains(stdout, "->") {
		t.Errorf("a draft card produced a proposal:\n%s", stdout)
	}
	if !sameTree(before, treeBytes(t, store)) {
		t.Fatal("a draft card was changed")
	}
}

// TestSyncPermissionDeniedLeavesCardByteIdentical is the permission-denied
// acceptance: the CLI refusal becomes an UNKNOWN warning naming the call, sync
// exits successfully and the card's bytes are untouched.
func TestSyncPermissionDeniedLeavesCardByteIdentical(t *testing.T) {
	store := newStore(map[string]string{
		"machines/aws-prod-web-1.yaml": card("aws", canned(), "2026-12-01T00:00:00Z"),
	})
	before := treeBytes(t, store)
	denied := runner.Result{
		RC:     255,
		Stderr: []byte("An error occurred (UnauthorizedOperation) when calling the DescribeInstances operation"),
	}
	fake := &scriptedRunner{results: []runner.Result{denied, denied}}

	stdout, _, err := executeSync(SyncDeps{Store: store, Now: time.Unix(0, 0).UTC(), Runner: fake},
		"--adapter", "aws", "--account", "default", "--region", testRegion)
	if err != nil {
		t.Fatalf("sync on a denied read: %v (a warning must not be an error)", err)
	}
	if !strings.Contains(stdout, "[denied_read]") || !strings.Contains(stdout, "UNKNOWN") {
		t.Errorf("stdout does not report the denial as UNKNOWN:\n%s", stdout)
	}
	if !strings.Contains(stdout, "DescribeInstances") {
		t.Errorf("stdout does not name the denied call:\n%s", stdout)
	}
	for _, word := range []string{"-> stopped", "stopped ->", "state stopped", "state: destroyed"} {
		if strings.Contains(stdout, word) {
			t.Errorf("a denial was rendered as %q, which is forbidden", word)
		}
	}
	if !sameTree(before, treeBytes(t, store)) {
		t.Fatal("a denied read changed a card")
	}

	stdoutJSON, _, err := executeSync(SyncDeps{Store: store, Now: time.Unix(0, 0).UTC(), Runner: fake},
		"--json", "--adapter", "aws", "--account", "default", "--region", testRegion)
	if err != nil {
		t.Fatalf("sync --json on a denied read: %v", err)
	}
	if !strings.Contains(stdoutJSON, `"ok":true`) || !strings.Contains(stdoutJSON, `"code":"denied_read"`) {
		t.Errorf("--json denial is not a warning with the stable code: %s", stdoutJSON)
	}
	if !sameTree(before, treeBytes(t, store)) {
		t.Fatal("a denied --json read changed a card")
	}
}

// TestSyncUnlistedInstanceFailsWithoutWriting proves a card whose instance the
// account does not list is a clear failure, not an empty observation and not a
// destroyed state written onto the card.
func TestSyncUnlistedInstanceFailsWithoutWriting(t *testing.T) {
	store := newStore(map[string]string{
		"machines/aws-prod-web-1.yaml": card("aws", canned(), "2026-12-01T00:00:00Z"),
	})
	before := treeBytes(t, store)
	fake := &scriptedRunner{results: []runner.Result{{Stdout: []byte(`{"Reservations":[]}`)}}}

	_, _, err := executeSync(SyncDeps{Store: store, Now: time.Unix(0, 0).UTC(), Runner: fake},
		"--adapter", "aws", "--account", "default", "--region", testRegion)
	if err == nil {
		t.Fatal("an unlisted instance was accepted as an observation")
	}
	if !strings.Contains(err.Error(), "instance not found") {
		t.Errorf("error %q does not name the instance miss", err)
	}
	if !sameTree(before, treeBytes(t, store)) {
		t.Fatal("an unlisted-instance read changed a card")
	}
}

// sameStrings compares two argv lists.
func sameStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
