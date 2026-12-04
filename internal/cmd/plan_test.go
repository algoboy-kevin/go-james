// File plan_test.go: the A9 two-step safety proofs (PRD §13 reqs 8 and 16;
// docs/requirements/R8.yaml, R16.yaml; ARCHITECTURE A11 test names).
//
// Every case drives a real cobra command object with injected store, sink,
// adapter and clock. No case touches ~/.james, a cloud SDK, a credential, the
// wall clock or a generated id.

package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/propose"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// testAdapter is the recording fake provider. It counts validated reads and
// writes and returns fixture facts; it never opens a socket or reads a key.
type testAdapter struct {
	facts  map[string]string
	deny   bool
	reads  int
	writes int
}

var _ adapter.Adapter = (*testAdapter)(nil)

func (a *testAdapter) Contract() adapter.Contract { return adapter.Shared() }

func (a *testAdapter) Observe(opt adapter.Options) (adapter.Observation, error) {
	if err := adapter.Validate(adapter.ObserveOp, opt); err != nil {
		return adapter.Observation{}, err
	}
	a.reads++
	if a.deny {
		return adapter.Observation{}, adapter.ErrDeniedRead
	}
	facts := make(map[string]string, len(a.facts))
	for field, value := range a.facts {
		facts[field] = value
	}
	return adapter.Observation{Facts: facts, How: opt.How}, nil
}

func (a *testAdapter) Propose(opt adapter.Options) ([]adapter.Proposal, error) {
	if err := adapter.Validate(adapter.ProposeOp, opt); err != nil {
		return nil, err
	}
	obs, err := a.Observe(opt)
	if err != nil {
		return nil, err
	}
	changes := propose.Diff(nil, obs.Facts, obs.How)
	out := make([]adapter.Proposal, 0, len(changes))
	for _, change := range changes {
		out = append(out, adapter.Proposal{Change: change})
	}
	return out, nil
}

func (a *testAdapter) Start(opt adapter.Options) (adapter.Plan, error) {
	return a.plan(adapter.StartOp, opt)
}

func (a *testAdapter) Stop(opt adapter.Options) (adapter.Plan, error) {
	return a.plan(adapter.StopOp, opt)
}

func (a *testAdapter) plan(op string, opt adapter.Options) (adapter.Plan, error) {
	if err := adapter.Validate(op, opt); err != nil {
		return adapter.Plan{}, err
	}
	a.writes++
	return adapter.Plan{ID: opt.PlanID, Operation: op}, nil
}

func testFacts() map[string]string {
	return map[string]string{
		"state":         "active",
		"address":       "203.0.113.10",
		"size":          "t3.micro",
		"specs":         "2 vCPU / 1 GiB",
		"running_build": "james-1.0.0",
	}
}

type writeCall struct {
	Name string
	Data []byte
}

type recordingSink struct{ Calls []writeCall }

func (s *recordingSink) Write(name string, data []byte) error {
	s.Calls = append(s.Calls, writeCall{Name: name, Data: append([]byte(nil), data...)})
	return nil
}

type fileSink struct {
	root  string
	Calls []string
}

func (s *fileSink) Write(name string, data []byte) error {
	path := filepath.Join(s.root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return err
	}
	s.Calls = append(s.Calls, name)
	return nil
}

type dirStore struct{ root string }

func (s dirStore) Read(name string) ([]byte, error) {
	return os.ReadFile(filepath.Join(s.root, filepath.FromSlash(name)))
}

// List is the second half of the widened cardReader the billed verbs use: a
// store that can only be read must still say which names exist, so a verb can
// refuse a reference no card owns without reading the reference itself.
func (s dirStore) List() ([]string, error) { return dirReadStore(s).List() }

type fixture struct {
	store dirStore
	root  string
	name  string
	card  model.Card
}

// scopedAccount and scopedRegion are the account and region every billed
// fixture card records in its creation-time scope. baseArgs passes the same
// pair, so a fixture card is billed exactly where it says it lives (v1.3.0
// W-1, JMS-79); a case that wants a contradiction passes something else.
const (
	scopedAccount = "dev-profile"
	scopedRegion  = "test-region-1"
)

func newActionFixture(t *testing.T, state string) fixture {
	t.Helper()
	root := t.TempDir()
	name := "machines/jms-1.yaml"
	if err := os.MkdirAll(filepath.Join(root, "machines"), 0o755); err != nil {
		t.Fatal(err)
	}
	card := model.Card{
		ID: "jms-1", Name: "test-card", Adapter: "fake",
		// The scope is what a billed verb resolves its account and region
		// from; without it the verb refuses provider_scope_missing.
		Scope: &model.Scope{Account: scopedAccount, Region: scopedRegion},
		Observed: model.ObservedFields{
			State: state, Address: "198.51.100.10", Size: "t2.micro",
			Specs: "1 vCPU / 1 GiB", RunningBuild: "james-0.9.0", ProviderID: "i-test-1",
		},
		ChangeLog: []model.Change{{
			Field: "observed.state", Verb: "observe", How: "fake list", At: "2026-12-01T09:00:00Z",
		}},
	}
	writeCardFile(t, filepath.Join(root, filepath.FromSlash(name)), card, "owner note\n")
	return fixture{store: dirStore{root: root}, root: root, name: name, card: card}
}

// setFixtureScope rewrites the fixture card's creation-time scope in the test
// store. A scope is immutable through the verbs, but a store can still hold a
// card written earlier, and the plan id must follow what the card now says.
func setFixtureScope(t *testing.T, fx fixture, account, region string) {
	t.Helper()
	data, err := fx.store.Read(fx.name)
	if err != nil {
		t.Fatal(err)
	}
	var card model.Card
	body, findings := yamlio.Decode(fx.name, data, &card)
	if len(findings) != 0 {
		t.Fatalf("fixture does not decode: %v", findings)
	}
	card.Scope = &model.Scope{Account: account, Region: region}
	writeCardFile(t, filepath.Join(fx.root, filepath.FromSlash(fx.name)), card, string(body))
}

// clearFixtureScope rewrites the fixture card so it carries no scope block,
// the shape a v1.2.1 card has: a billed verb must refuse it (D-4).
func clearFixtureScope(t *testing.T, fx fixture) {
	t.Helper()
	data, err := fx.store.Read(fx.name)
	if err != nil {
		t.Fatal(err)
	}
	var card model.Card
	body, findings := yamlio.Decode(fx.name, data, &card)
	if len(findings) != 0 {
		t.Fatalf("fixture does not decode: %v", findings)
	}
	card.Scope = nil
	writeCardFile(t, filepath.Join(fx.root, filepath.FromSlash(fx.name)), card, string(body))
}

// noFactoryDeps wires a store and sink with a factory that fails the test if
// it is ever called: a refusal that promises "before any provider call" can
// only prove it if the seam itself is armed.
func noFactoryDeps(t *testing.T, fx fixture, sink writeSink) ActionDeps {
	t.Helper()
	return ActionDeps{
		Store: fx.store, Sink: sink,
		NewAdapter: func(name, account string, regions []string) (adapter.Adapter, error) {
			t.Fatalf("adapter factory called for %q (account %q, regions %q); a scope refusal must precede it", name, account, regions)
			return nil, errors.New("unreachable")
		},
		At: "2026-12-01T12:00:00Z",
	}
}

func writeCardFile(t *testing.T, path string, card model.Card, body string) {
	t.Helper()
	front, err := yaml.Marshal(&card)
	if err != nil {
		t.Fatal(err)
	}
	data := append([]byte("---\n"), front...)
	data = append(data, []byte("---\n")...)
	data = append(data, body...)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func depsFor(fx fixture, sink writeSink, a *testAdapter) ActionDeps {
	return ActionDeps{
		Store: fx.store, Sink: sink,
		NewAdapter: func(name, account string, regions []string) (adapter.Adapter, error) { return a, nil },
		At:         "2026-12-01T12:00:00Z",
	}
}

func runCommand(c *cobra.Command, args ...string) (string, error) {
	var out bytes.Buffer
	c.SetOut(&out)
	c.SetErr(&out)
	c.SetArgs(args)
	err := c.Execute()
	return out.String(), err
}

func baseArgs(name string) []string {
	return []string{name, "--account", "dev-profile", "--region", "test-region-1", "--how", "fake list instances"}
}

var planIDPattern = regexp.MustCompile(`plan ([0-9a-f]{64})`)

func planIDFrom(t *testing.T, out string) string {
	t.Helper()
	match := planIDPattern.FindStringSubmatch(out)
	if match == nil {
		t.Fatalf("no 64-hex plan id in output %q", out)
	}
	return match[1]
}

func countFiles(t *testing.T, root string) int {
	t.Helper()
	n := 0
	err := filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			n++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func assertRefused(t *testing.T, err error, code string, sink *recordingSink, a *testAdapter) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected refusal %q", code)
	}
	var refusal *actionRefusal
	if !errors.As(err, &refusal) {
		t.Fatalf("error %T is not the shared refusal shape: %v", err, err)
	}
	if refusal.refusal.Code != code {
		t.Fatalf("refusal code = %q, want %q", refusal.refusal.Code, code)
	}
	if got := exitCode(err); got != ExitFindings {
		t.Fatalf("exit code = %d, want %d", got, ExitFindings)
	}
	if len(sink.Calls) != 0 {
		t.Fatalf("refusal wrote %d time(s), want 0", len(sink.Calls))
	}
	if a.writes != 0 {
		t.Fatalf("refusal called the billed adapter %d time(s), want 0", a.writes)
	}
}

func assertPlanIsNameOnly(t *testing.T, out string) {
	t.Helper()
	for _, value := range []string{"203.0.113.10", "t3.micro", "james-1.0.0", "AKIA", "ghp_", "sk-", "-----BEGIN"} {
		if strings.Contains(out, value) {
			t.Fatalf("plan output leaked value %q: %s", value, out)
		}
	}
}

// TestPlanRequiresYesAndId is the R8 acceptance: a billed action writes zero
// bytes and zero files without both --yes and the exact printed id; the
// matching pair performs exactly one recorded write.
func TestPlanRequiresYesAndId(t *testing.T) {
	cases := []struct {
		name string
		verb func(ActionDeps) *cobra.Command
		from string
	}{
		{"start", NewStartVerb, "stopped"},
		{"stop", NewStopVerb, "active"},
		{"sync apply", NewSyncApplyVerb, "stopped"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newActionFixture(t, tc.from)
			a := &testAdapter{facts: testFacts()}
			sink := &recordingSink{}
			deps := depsFor(fx, sink, a)

			filesBefore := countFiles(t, fx.root)
			out, err := runCommand(tc.verb(deps), baseArgs(fx.name)...)
			if err != nil {
				t.Fatalf("plan step: %v", err)
			}
			id := planIDFrom(t, out)
			assertPlanIsNameOnly(t, out)
			if !strings.Contains(out, "0 files written") {
				t.Fatalf("plan step did not report zero writes: %q", out)
			}
			if len(sink.Calls) != 0 || a.writes != 0 || a.reads != 1 {
				t.Fatalf("plan step: writes=%d adapter writes=%d reads=%d; want 0,0,1",
					len(sink.Calls), a.writes, a.reads)
			}
			if got := countFiles(t, fx.root); got != filesBefore {
				t.Fatalf("plan step changed file count %d -> %d", filesBefore, got)
			}

			_, err = runCommand(tc.verb(deps), append(baseArgs(fx.name), "--plan", id)...)
			assertRefused(t, err, adapter.ConfirmationRequiredCode, sink, a)

			_, err = runCommand(tc.verb(deps), append(baseArgs(fx.name), "--yes")...)
			assertRefused(t, err, "plan_required", sink, a)

			_, err = runCommand(tc.verb(deps), append(baseArgs(fx.name), "--yes", "--plan", strings.Repeat("0", 64))...)
			assertRefused(t, err, "stale_plan", sink, a)

			out, err = runCommand(tc.verb(deps), append(baseArgs(fx.name), "--yes", "--plan", id)...)
			if err != nil {
				t.Fatalf("apply with exact plan: %v", err)
			}
			if len(sink.Calls) != 1 || a.writes != 1 {
				t.Fatalf("apply: sink writes=%d adapter writes=%d; want 1,1", len(sink.Calls), a.writes)
			}
			if sink.Calls[0].Name != fx.name {
				t.Fatalf("wrote %q, want %q", sink.Calls[0].Name, fx.name)
			}
			if !strings.Contains(out, "1 write") {
				t.Fatalf("apply output does not report one write: %q", out)
			}
			if !bytes.Contains(sink.Calls[0].Data, []byte("---\n")) {
				t.Fatal("applied bytes are not a front-matter card")
			}
		})
	}
}

// TestStalePlanRefused is the second half of R8: every cloud input is part
// of adapter.PlanID, so a change after printing invalidates the id. The apply
// is refused with a fresh-plan instruction and no write, partial or whole.
func TestStalePlanRefused(t *testing.T) {
	type variant struct {
		name   string
		mutate func(*testing.T, fixture, *testAdapter)
		apply  func(fixture, string) []string
		verb   func(ActionDeps) *cobra.Command
		fresh  func(fixture) []string
	}
	variants := []variant{
		{
			name: "observed fact changed",
			mutate: func(t *testing.T, fx fixture, a *testAdapter) {
				a.facts["state"] = "stopped"
			},
			apply: func(fx fixture, id string) []string {
				return append(baseArgs(fx.name), "--yes", "--plan", id)
			},
			verb:  NewStartVerb,
			fresh: func(fx fixture) []string { return baseArgs(fx.name) },
		},
		{
			name: "proposal changed",
			mutate: func(t *testing.T, fx fixture, a *testAdapter) {
				a.facts["address"] = "198.51.100.77"
			},
			apply: func(fx fixture, id string) []string {
				return append(baseArgs(fx.name), "--yes", "--plan", id)
			},
			verb:  NewStartVerb,
			fresh: func(fx fixture) []string { return baseArgs(fx.name) },
		},
		{
			name: "account changed",
			mutate: func(t *testing.T, fx fixture, a *testAdapter) {
				// The account reaches the plan id through the card's scope
				// (D-5), so the store is rewritten to a card that lives in
				// another account rather than passing a contradicting flag,
				// which is now a scope_mismatch refusal.
				setFixtureScope(t, fx, "other-profile", scopedRegion)
			},
			apply: func(fx fixture, id string) []string {
				return []string{fx.name, "--how", "fake list instances", "--yes", "--plan", id}
			},
			verb: NewStartVerb,
			fresh: func(fx fixture) []string {
				return []string{fx.name, "--how", "fake list instances"}
			},
		},
		{
			name: "regions changed",
			mutate: func(t *testing.T, fx fixture, a *testAdapter) {
				setFixtureScope(t, fx, scopedAccount, "test-region-2")
			},
			apply: func(fx fixture, id string) []string {
				return []string{fx.name, "--how", "fake list instances", "--yes", "--plan", id}
			},
			verb: NewStartVerb,
			fresh: func(fx fixture) []string {
				return []string{fx.name, "--how", "fake list instances"}
			},
		},
		{
			name: "operation changed",
			apply: func(fx fixture, id string) []string {
				return append(baseArgs(fx.name), "--yes", "--plan", id)
			},
			verb:  NewStopVerb,
			fresh: func(fx fixture) []string { return baseArgs(fx.name) },
		},
		{
			name: "card id changed",
			mutate: func(t *testing.T, fx fixture, a *testAdapter) {
				data, err := fx.store.Read(fx.name)
				if err != nil {
					t.Fatal(err)
				}
				var card model.Card
				if _, findings := yamlio.Decode(fx.name, data, &card); len(findings) != 0 {
					t.Fatalf("fixture does not decode: %v", findings)
				}
				card.ID = "jms-2"
				writeCardFile(t, filepath.Join(fx.root, filepath.FromSlash(fx.name)), card, "owner note\n")
			},
			apply: func(fx fixture, id string) []string {
				return append(baseArgs(fx.name), "--yes", "--plan", id)
			},
			verb:  NewStartVerb,
			fresh: func(fx fixture) []string { return baseArgs(fx.name) },
		},
	}

	for _, tc := range variants {
		t.Run(tc.name, func(t *testing.T) {
			fx := newActionFixture(t, "stopped")
			a := &testAdapter{facts: testFacts()}
			sink := &recordingSink{}
			deps := depsFor(fx, sink, a)

			out, err := runCommand(NewStartVerb(deps), baseArgs(fx.name)...)
			if err != nil {
				t.Fatalf("original plan: %v", err)
			}
			oldID := planIDFrom(t, out)

			if tc.mutate != nil {
				tc.mutate(t, fx, a)
			}
			out, err = runCommand(tc.verb(deps), tc.fresh(fx)...)
			if err != nil {
				t.Fatalf("recomputed plan: %v", err)
			}
			newID := planIDFrom(t, out)
			if newID == oldID {
				t.Fatalf("recomputed plan id did not change: %s", oldID)
			}

			_, err = runCommand(tc.verb(deps), tc.apply(fx, oldID)...)
			assertRefused(t, err, "stale_plan", sink, a)
			var refusal *actionRefusal
			if errors.As(err, &refusal) && !strings.Contains(refusal.refusal.Fix, "fresh plan") {
				t.Fatalf("stale refusal has no fresh-plan instruction: %+v", refusal.refusal)
			}
			if got := countFiles(t, fx.root); got != 1 {
				t.Fatalf("stale apply left %d files, want only the original card", got)
			}
		})
	}
}

// TestNoDeleteDestroyedWithReason is the R16 acceptance: a retired machine
// reaches terminal destroyed with a reason in its body, its log is kept, its
// file remains, and no delete/destroy verb exists.
func TestNoDeleteDestroyedWithReason(t *testing.T) {
	fx := newActionFixture(t, "active")
	a := &testAdapter{facts: testFacts()}
	sink := &fileSink{root: fx.root}
	deps := depsFor(fx, sink, a)
	verb := func() *cobra.Command { return NewStopVerb(deps) }

	out, err := runCommand(verb(), baseArgs(fx.name)...)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	id := planIDFrom(t, out)
	args := append(baseArgs(fx.name), "--reason", "owner retired the machine", "--yes", "--plan", id)
	if _, err := runCommand(verb(), args...); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if len(sink.Calls) != 1 {
		t.Fatalf("sink writes = %d, want 1", len(sink.Calls))
	}
	path := filepath.Join(fx.root, filepath.FromSlash(fx.name))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("original card file is gone: %v", err)
	}
	var card model.Card
	body, findings := yamlio.Decode(fx.name, data, &card)
	if len(findings) != 0 {
		t.Fatalf("applied card does not decode: %v", findings)
	}
	if card.Observed.State != "destroyed" {
		t.Fatalf("state = %q, want destroyed", card.Observed.State)
	}
	if !strings.Contains(string(body), reasonBodyPrefix+" owner retired the machine") {
		t.Fatalf("reason not in body: %q", body)
	}
	if len(card.ChangeLog) != len(fx.card.ChangeLog)+1 {
		t.Fatalf("change log has %d entries, want %d", len(card.ChangeLog), len(fx.card.ChangeLog)+1)
	}
	if card.ChangeLog[0] != fx.card.ChangeLog[0] {
		t.Fatal("original change log entry was rewritten")
	}
	if finding := mustNoDeleteGate(fx.name, card, body); finding != "" {
		t.Fatal(finding)
	}

	// R16 forbids a delete that removes the card. `destroy` is now a real
	// terminate behind the plan gate (JMS-50), so the rule is: no delete/rm
	// at all, and exactly one destroy whose apply keeps the card. This case
	// deliberately reverses its original text-only expectation (JMS-80): a
	// billed verb now carries --json, paired with a contract entry and
	// goldens, instead of refusing the flag.
	root := NewRootCmd(io.Discard, io.Discard)
	seen := map[string]int{}
	for _, command := range root.Commands() {
		name := strings.ToLower(command.Name())
		seen[name]++
		switch name {
		case "delete", "rm":
			t.Fatalf("a delete verb is registered: %s", command.Name())
		}
	}
	if seen["destroy"] != 1 {
		t.Fatalf("destroy appears %d time(s) on the root; want exactly 1", seen["destroy"])
	}
	found, _, err := root.Find([]string{"destroy"})
	if err != nil || found == nil || found.Name() != "destroy" {
		t.Fatalf("destroy is not reachable on the root: %v", err)
	}
	if found.Flags().Lookup("json") == nil {
		t.Fatal("destroy has no --json flag; JMS-80 opened the billed plan surface, so the old text-only gate no longer holds")
	}
}

func mustNoDeleteGate(name string, card model.Card, body []byte) string {
	// This mirrors gates.reasonFromBody without duplicating its rule in code
	// under test: the reason must be readable from the first Reason: line.
	reason := ""
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, reasonBodyPrefix) {
			reason = strings.TrimSpace(strings.TrimPrefix(line, reasonBodyPrefix))
			break
		}
	}
	if reason == "" {
		return "the A6 destroyed-state gate could not read a reason from the body"
	}
	if len(card.ChangeLog) == 0 {
		return "the A6 destroyed-state gate requires a kept change log"
	}
	return ""
}

// TestDeniedReadIsUnknown proves a denied cloud read is a warning about an
// UNKNOWN machine, never a stop or a disappearance, and writes nothing.
func TestDeniedReadIsUnknown(t *testing.T) {
	fx := newActionFixture(t, "active")
	a := &testAdapter{facts: testFacts(), deny: true}
	sink := &recordingSink{}
	deps := depsFor(fx, sink, a)

	out, err := runCommand(NewStopVerb(deps), append(baseArgs(fx.name), "--yes", "--plan", strings.Repeat("1", 64))...)
	if err == nil {
		t.Fatal("a denied read was accepted")
	}
	var refusal *actionRefusal
	if !errors.As(err, &refusal) || refusal.refusal.Code != "denied_read" {
		t.Fatalf("error = %v (%T), want denied_read refusal", err, err)
	}
	if !strings.Contains(out, "UNKNOWN") {
		t.Fatalf("denial output does not name UNKNOWN: %q", out)
	}
	if len(sink.Calls) != 0 || a.writes != 0 {
		t.Fatalf("denied read wrote %d file(s) and called the billed adapter %d time(s)", len(sink.Calls), a.writes)
	}
	data, err := fx.store.Read(fx.name)
	if err != nil {
		t.Fatal(err)
	}
	var card model.Card
	if _, findings := yamlio.Decode(fx.name, data, &card); len(findings) != 0 {
		t.Fatalf("fixture does not decode: %v", findings)
	}
	if card.Observed.State != "active" {
		t.Fatalf("denied read changed state to %q, want unchanged active", card.Observed.State)
	}
}

// TestPlanIDMatchesDerivation pins the printed id to adapter.PlanID itself,
// so a verb cannot invent a second id scheme beside the merged A11 model.
func TestPlanIDMatchesDerivation(t *testing.T) {
	fx := newActionFixture(t, "stopped")
	a := &testAdapter{facts: testFacts()}
	sink := &recordingSink{}
	deps := depsFor(fx, sink, a)

	out, err := runCommand(NewStartVerb(deps), baseArgs(fx.name)...)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	printed := planIDFrom(t, out)

	obs := adapter.Observation{Facts: testFacts(), How: "fake list instances"}
	changes := propose.Diff(observedValues(fx.card), obs.Facts, obs.How)
	proposals := make([]adapter.Proposal, 0, len(changes))
	for _, change := range changes {
		proposals = append(proposals, adapter.Proposal{Change: change})
	}
	expected, err := adapter.PlanID(adapter.PlanInputs{
		Operation: adapter.StartOp, CardID: fx.card.ID, Adapter: "fake",
		Account: "dev-profile", Regions: []string{"test-region-1"},
		Proposals: proposals, Observation: obs,
	})
	if err != nil {
		t.Fatalf("adapter.PlanID: %v", err)
	}
	if printed != expected {
		t.Fatalf("printed id %s != adapter.PlanID %s", printed, expected)
	}
	if len(sink.Calls) != 0 || a.writes != 0 {
		t.Fatal("deriving an id wrote to the sink or billed the adapter")
	}
}

// TestExportRegisteredOnRootTextOnly keeps JMS-58's verb inside the root-surface
// guard this file already applies to destroy: exactly one registration, no
// delete-shaped neighbour, no --json. It lives at the end of the file on
// purpose — inserted above, it would shift the line numbers the R8/R16 evidence
// citations point at.
func TestExportRegisteredOnRootTextOnly(t *testing.T) {
	root := NewRootCmd(io.Discard, io.Discard)
	seen := 0
	for _, command := range root.Commands() {
		if command.Name() == "export" {
			seen++
		}
	}
	if seen != 1 {
		t.Fatalf("export appears %d time(s) on the root; want exactly 1", seen)
	}
	exportCmd, _, err := root.Find([]string{"export"})
	if err != nil || exportCmd == nil || exportCmd.Name() != "export" {
		t.Fatalf("export is not reachable on the root: %v", err)
	}
	if exportCmd.Flags().Lookup("json") != nil {
		t.Fatal("export carries --json; a verb that writes a file is text-only")
	}
	for _, flag := range []string{"out", "dry-run", "force"} {
		if exportCmd.Flags().Lookup(flag) == nil {
			t.Errorf("export on the root has no --%s flag", flag)
		}
	}
}

// TestAdoptRegisteredOnRootTextOnly keeps JMS-54's verb inside the same
// root-surface guard this file applies to destroy and export: exactly one
// registration, the three flags the brief names, no --json, and help reachable
// through NewRootCmd (the front door a user actually runs). It lives at the
// end of the file on purpose — inserted above, it would shift the line numbers
// the R8/R16 evidence citations point at.
func TestAdoptRegisteredOnRootTextOnly(t *testing.T) {
	var out bytes.Buffer
	root := NewRootCmd(&out, &out)

	seen := 0
	for _, command := range root.Commands() {
		if command.Name() == "adopt" {
			seen++
		}
	}
	if seen != 1 {
		t.Fatalf("adopt appears %d time(s) on the root; want exactly 1", seen)
	}
	adoptCmd, _, err := root.Find([]string{"adopt"})
	if err != nil || adoptCmd == nil || adoptCmd.Name() != "adopt" {
		t.Fatalf("adopt is not reachable on the root: %v", err)
	}
	if adoptCmd.Flags().Lookup("json") != nil {
		t.Fatal("adopt carries --json; the verb is text-only and has no contract entry")
	}
	for _, flag := range []string{"account", "region", "name"} {
		if adoptCmd.Flags().Lookup(flag) == nil {
			t.Errorf("adopt on the root has no --%s flag", flag)
		}
	}

	// The brief's front-door gate: help for the verb works through the root
	// command, so the verb is not merely a tested function.
	out.Reset()
	root.SetArgs([]string{"adopt", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatalf("james adopt --help through NewRootCmd: %v", err)
	}
	help := out.String()
	if !strings.Contains(help, "adopt <provider-id>") || !strings.Contains(help, "--region") {
		t.Errorf("adopt help = %q; want the usage line and its flags", help)
	}
}

// TestImportOpsRegisteredOnRootTextOnly keeps JMS-57's verb inside the same
// root-surface guard this file applies to destroy, export and adopt: exactly
// one registration, the --dry-run flag, no --json, and help reachable through
// NewRootCmd (the front door a user actually runs). It lives at the end of the
// file on purpose — inserted above, it would shift the line numbers the
// R8/R16 evidence citations point at.
func TestImportOpsRegisteredOnRootTextOnly(t *testing.T) {
	var out bytes.Buffer
	root := NewRootCmd(&out, &out)

	seen := 0
	for _, command := range root.Commands() {
		if command.Name() == "import-ops" {
			seen++
		}
	}
	if seen != 1 {
		t.Fatalf("import-ops appears %d time(s) on the root; want exactly 1", seen)
	}
	importCmd, _, err := root.Find([]string{"import-ops"})
	if err != nil || importCmd == nil || importCmd.Name() != "import-ops" {
		t.Fatalf("import-ops is not reachable on the root: %v", err)
	}
	if importCmd.Flags().Lookup("json") != nil {
		t.Fatal("import-ops carries --json; the verb is text-only and has no contract entry")
	}
	if importCmd.Flags().Lookup("dry-run") == nil {
		t.Error("import-ops on the root has no --dry-run flag")
	}

	out.Reset()
	root.SetArgs([]string{"import-ops", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatalf("james import-ops --help through NewRootCmd: %v", err)
	}
	help := out.String()
	if !strings.Contains(help, "import-ops <path>") || !strings.Contains(help, "--dry-run") {
		t.Errorf("import-ops help = %q; want the usage line and its flag", help)
	}
}

// TestCatalogRegisteredOnRoot keeps JMS-60's group inside the same root-surface
// guard this file applies to destroy, export, adopt and import-ops. It is
// appended at the end so the R8/R16/R24 evidence citations above do not move.
func TestCatalogRegisteredOnRoot(t *testing.T) {
	var out bytes.Buffer
	root := NewRootCmd(&out, &out)
	seen := 0
	for _, command := range root.Commands() {
		if command.Name() == "catalog" {
			seen++
		}
	}
	if seen != 1 {
		t.Fatalf("catalog appears %d time(s) on the root; want exactly 1", seen)
	}
	group, _, err := root.Find([]string{"catalog"})
	if err != nil || group == nil || group.Name() != "catalog" {
		t.Fatalf("catalog is not reachable on the root: %v", err)
	}
	if group.Flags().Lookup("json") != nil {
		t.Fatal("the catalog group carries --json; only list/show/refresh do")
	}
	jsonVerbs := map[string]bool{"list": true, "show": true, "refresh": true}
	for _, name := range []string{"list", "show", "set-price", "refresh", "apply"} {
		verb, _, findErr := root.Find([]string{"catalog", name})
		if findErr != nil || verb == nil || verb.Name() != name {
			t.Fatalf("catalog %s is not reachable: %v", name, findErr)
		}
		if hasJSON := verb.Flags().Lookup("json") != nil; hasJSON != jsonVerbs[name] {
			t.Errorf("catalog %s --json = %v, want %v", name, hasJSON, jsonVerbs[name])
		}
	}
	setPrice, _, _ := root.Find([]string{"catalog", "set-price"})
	for _, flag := range []string{"region", "hourly", "monthly"} {
		if setPrice.Flags().Lookup(flag) == nil {
			t.Errorf("catalog set-price has no --%s flag", flag)
		}
	}
	refresh, _, _ := root.Find([]string{"catalog", "refresh"})
	if refresh.Flags().Lookup("from") == nil {
		t.Error("catalog refresh has no --from flag")
	}
	out.Reset()
	root.SetArgs([]string{"catalog", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatalf("james catalog --help through NewRootCmd: %v", err)
	}
	if !strings.Contains(out.String(), "set-price") || !strings.Contains(out.String(), "refresh") {
		t.Errorf("catalog help = %q; want the subcommand list", out.String())
	}
}

// --- JMS-79: a billed verb bills the card's creation-time scope. ---

// TestScopedCardBillsFromItsScope is W-1/D-4's happy path: a card that records
// its scope is planned and applied with no --account and no --region at all,
// the printed plan names the scope's account and region plus the card's
// instance, and applying that exact id writes exactly one change-log entry
// through the single file write.
func TestScopedCardBillsFromItsScope(t *testing.T) {
	fx := newActionFixture(t, "stopped")
	a := &testAdapter{facts: testFacts()}
	sink := &fileSink{root: fx.root}
	deps := depsFor(fx, sink, a)
	// No --account and no --region: the card's scope is the only source.
	args := []string{fx.name, "--how", "fake list instances"}

	out, err := runCommand(NewStartVerb(deps), args...)
	if err != nil {
		t.Fatalf("plan step from the card's scope alone: %v", err)
	}
	for _, want := range []string{"account " + scopedAccount, "regions " + scopedRegion, "instance i-test-1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("plan output %q does not name %q", out, want)
		}
	}
	id := planIDFrom(t, out)
	if len(sink.Calls) != 0 || a.writes != 0 {
		t.Fatalf("plan step wrote %d file(s) and billed %d time(s); want 0,0", len(sink.Calls), a.writes)
	}

	if _, err := runCommand(NewStartVerb(deps), append(args, "--yes", "--plan", id)...); err != nil {
		t.Fatalf("apply the exact scoped plan: %v", err)
	}
	if len(sink.Calls) != 1 || a.writes != 1 {
		t.Fatalf("apply: file writes=%d adapter writes=%d; want 1,1", len(sink.Calls), a.writes)
	}
	applied, err := fx.store.Read(fx.name)
	if err != nil {
		t.Fatal(err)
	}
	var card model.Card
	if _, findings := yamlio.Decode(fx.name, applied, &card); len(findings) != 0 {
		t.Fatalf("applied card does not decode: %v", findings)
	}
	if len(card.ChangeLog) != len(fx.card.ChangeLog)+1 {
		t.Fatalf("change log has %d entries; want exactly one more than %d", len(card.ChangeLog), len(fx.card.ChangeLog))
	}
	if got := card.ChangeLog[len(card.ChangeLog)-1]; got.Field != "observed.state" || got.How != "fake list instances" {
		t.Fatalf("appended change entry = %+v; want observed.state with the plan's --how", got)
	}
	// The scope is creation-time only: a billed verb never rewrites it.
	if card.Scope == nil || card.Scope.Account != scopedAccount || card.Scope.Region != scopedRegion {
		t.Fatalf("applied card scope = %+v; want the unchanged (%q, %q)", card.Scope, scopedAccount, scopedRegion)
	}
}

// TestScopeMismatchRefused pins the contradiction gate: an --account or
// --region that differs from the card's scope refuses with scope_mismatch,
// which names the card and the conflicting flag, never the caller's typed
// value. The adapter factory is armed to fail the test, so the refusal is
// proved to happen before any provider call, and the card bytes are unchanged.
func TestScopeMismatchRefused(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		field string
		typed string
	}{
		{"account", []string{"--account", "other-profile"}, adapter.AccountFlag, "other-profile"},
		{"region", []string{"--region", "test-region-2"}, adapter.RegionFlag, "test-region-2"},
		{"one of two regions", []string{"--region", scopedRegion, "--region", "test-region-2"}, adapter.RegionFlag, "test-region-2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newActionFixture(t, "stopped")
			before, err := fx.store.Read(fx.name)
			if err != nil {
				t.Fatal(err)
			}
			sink := &recordingSink{}
			deps := noFactoryDeps(t, fx, sink)

			args := append([]string{fx.name, "--how", "fake list instances"}, tc.args...)
			out, err := runCommand(NewStartVerb(deps), args...)
			if err == nil {
				t.Fatalf("a contradicting %s was accepted: %q", tc.field, out)
			}
			var refusal *actionRefusal
			if !errors.As(err, &refusal) {
				t.Fatalf("error %T = %v; want the shared refusal shape", err, err)
			}
			if refusal.refusal.Code != "scope_mismatch" {
				t.Fatalf("refusal code = %q; want scope_mismatch", refusal.refusal.Code)
			}
			if refusal.refusal.Field != tc.field {
				t.Fatalf("refusal field = %q; want the conflicting flag %q", refusal.refusal.Field, tc.field)
			}
			if !strings.Contains(refusal.refusal.Message, "jms-1") {
				t.Fatalf("refusal message %q does not name the card", refusal.refusal.Message)
			}
			if strings.Contains(err.Error(), tc.typed) {
				t.Fatalf("refusal %q echoed the caller's typed value %q", err.Error(), tc.typed)
			}
			if planIDPattern.MatchString(out) {
				t.Fatalf("a refused plan printed an id: %q", out)
			}
			if len(sink.Calls) != 0 {
				t.Fatalf("refusal wrote %d time(s); want 0", len(sink.Calls))
			}
			after, err := fx.store.Read(fx.name)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Fatal("refusal changed the card bytes")
			}
		})
	}
}

// --- JMS-80: the machine-readable plan surface. ---

// planEnvelope is the wire shape `plan --json` and `destroy --json` print. It
// is decoded field by field so a renamed member fails here, not in a viewer.
type planEnvelope struct {
	Schema     int             `json:"schema"`
	Command    string          `json:"command"`
	OK         bool            `json:"ok"`
	PlanID     string          `json:"plan_id"`
	Verb       string          `json:"verb"`
	Card       string          `json:"card"`
	Adapter    string          `json:"adapter"`
	Account    string          `json:"account"`
	Regions    []string        `json:"regions"`
	InstanceID string          `json:"instance_id"`
	Changes    []planChangeRow `json:"changes"`
	Summary    string          `json:"summary"`
}

// decodePlanEnvelope asserts out is exactly one envelope line and decodes it.
func decodePlanEnvelope(t *testing.T, out string) planEnvelope {
	t.Helper()
	trimmed := strings.TrimSuffix(out, "\n")
	if strings.Contains(trimmed, "\n") {
		t.Fatalf("output is not exactly one line: %q", out)
	}
	var env planEnvelope
	if err := json.Unmarshal([]byte(trimmed), &env); err != nil {
		t.Fatalf("decode plan envelope %q: %v", trimmed, err)
	}
	if env.Schema != 1 || env.Command == "" || !env.OK {
		t.Fatalf("header = (schema %d, command %q, ok %v); want (1, non-empty, true)", env.Schema, env.Command, env.OK)
	}
	return env
}

// TestPlanVerbPrintsEnvelope is W-2's core acceptance: `plan <verb> <card>
// --json` prints one versioned envelope whose plan id is byte-identical to the
// id the existing human plan step prints, with one provider read and zero
// writes on each surface.
func TestPlanVerbPrintsEnvelope(t *testing.T) {
	cases := []struct {
		name string
		op   string
		from string
		verb func(ActionDeps) *cobra.Command
	}{
		{"start", adapter.StartOp, "stopped", NewStartVerb},
		{"stop", adapter.StopOp, "active", NewStopVerb},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newActionFixture(t, tc.from)
			a := &testAdapter{facts: testFacts()}
			sink := &recordingSink{}
			deps := depsFor(fx, sink, a)
			filesBefore := countFiles(t, fx.root)

			// The existing human plan step: its printed id is the reference.
			humanOut, err := runCommand(tc.verb(deps), baseArgs(fx.name)...)
			if err != nil {
				t.Fatalf("human %s plan: %v", tc.op, err)
			}
			humanID := planIDFrom(t, humanOut)

			args := append([]string{tc.op}, append(baseArgs(fx.name), "--json")...)
			out, err := runCommand(newPlanVerbWith(deps), args...)
			if err != nil {
				t.Fatalf("plan %s --json: %v", tc.op, err)
			}
			env := decodePlanEnvelope(t, out)
			if env.Command != "plan" {
				t.Fatalf("command = %q; want plan", env.Command)
			}
			if env.PlanID != humanID {
				t.Fatalf("plan_id = %s; want the human step's %s", env.PlanID, humanID)
			}
			if !planIDPattern.MatchString("plan " + env.PlanID) {
				t.Fatalf("plan_id %q is not a 64-hex id", env.PlanID)
			}
			if env.Verb != tc.op {
				t.Fatalf("verb = %q; want %q", env.Verb, tc.op)
			}
			if env.Card != "jms-1" || env.Adapter != "fake" {
				t.Fatalf("card/adapter = %q/%q; want jms-1/fake", env.Card, env.Adapter)
			}
			if env.Account != scopedAccount {
				t.Fatalf("account = %q; want the card's scope %q", env.Account, scopedAccount)
			}
			if len(env.Regions) != 1 || env.Regions[0] != scopedRegion {
				t.Fatalf("regions = %v; want [%s]", env.Regions, scopedRegion)
			}
			if env.InstanceID != "i-test-1" {
				t.Fatalf("instance_id = %q; want i-test-1", env.InstanceID)
			}
			if len(env.Changes) == 0 {
				t.Fatal("changes is empty; the observed facts differ from the card")
			}
			for _, change := range env.Changes {
				if change.Field == "" || change.How == "" {
					t.Fatalf("change %+v has no field or no how", change)
				}
			}
			if !strings.HasPrefix(env.Summary, tc.op+" plan for card jms-1") {
				t.Fatalf("summary = %q; want the plan's own summary", env.Summary)
			}

			// The printed plan is exactly the text step's plan id, and the
			// plan verb can print it as text too.
			planTextOut, err := runCommand(newPlanVerbWith(deps), append([]string{tc.op}, baseArgs(fx.name)...)...)
			if err != nil {
				t.Fatalf("plan %s (text): %v", tc.op, err)
			}
			if textID := planIDFrom(t, planTextOut); textID != humanID {
				t.Fatalf("plan text id = %s; want %s", textID, humanID)
			}
			if !strings.Contains(planTextOut, "0 files written") {
				t.Fatalf("plan text does not report zero writes: %q", planTextOut)
			}

			if len(sink.Calls) != 0 || a.writes != 0 {
				t.Fatalf("plan surfaces wrote %d file(s) and billed %d time(s); want 0,0", len(sink.Calls), a.writes)
			}
			if a.reads != 3 {
				t.Fatalf("provider reads = %d; want exactly one per plan step (3)", a.reads)
			}
			if got := countFiles(t, fx.root); got != filesBefore {
				t.Fatalf("plan surfaces changed file count %d -> %d", filesBefore, got)
			}
		})
	}
}

// TestPlanVerbUnknownRefused proves an unknown verb is refused with a stable
// code before any card read or provider call, and prints no id.
func TestPlanVerbUnknownRefused(t *testing.T) {
	fx := newActionFixture(t, "active")
	before, err := fx.store.Read(fx.name)
	if err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	deps := noFactoryDeps(t, fx, sink)

	out, err := runCommand(newPlanVerbWith(deps), "deploy", fx.name, "--json")
	if err == nil {
		t.Fatalf("an unknown plan verb was accepted: %q", out)
	}
	var refusal *actionRefusal
	if !errors.As(err, &refusal) {
		t.Fatalf("error %T = %v; want the shared refusal shape", err, err)
	}
	if refusal.refusal.Code != adapter.UnknownOperationCode {
		t.Fatalf("refusal code = %q; want %q", refusal.refusal.Code, adapter.UnknownOperationCode)
	}
	if planIDPattern.MatchString(out) || strings.Contains(out, `"plan_id"`) {
		t.Fatalf("a refused plan printed an id: %q", out)
	}
	if len(sink.Calls) != 0 {
		t.Fatalf("refusal wrote %d time(s); want 0", len(sink.Calls))
	}
	after, err := fx.store.Read(fx.name)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("refusal changed the card bytes")
	}
}

// TestProviderScopeMissingRefused is D-4: a card that was never initialized
// has no account and no region, and every billed verb refuses it with
// provider_scope_missing before a provider exists, before a plan is printed
// and before a byte is written. The fix names the one-time JMS-87 adopt path.
// start, stop and sync --apply are all driven because they share prepareAction.
func TestProviderScopeMissingRefused(t *testing.T) {
	verbs := []struct {
		name string
		verb func(ActionDeps) *cobra.Command
	}{
		{"start", NewStartVerb},
		{"stop", NewStopVerb},
		{"sync apply", NewSyncApplyVerb},
	}
	for _, tc := range verbs {
		t.Run(tc.name, func(t *testing.T) {
			fx := newActionFixture(t, "stopped")
			clearFixtureScope(t, fx)
			before, err := fx.store.Read(fx.name)
			if err != nil {
				t.Fatal(err)
			}
			sink := &recordingSink{}
			deps := noFactoryDeps(t, fx, sink)

			out, err := runCommand(tc.verb(deps), fx.name, "--how", "fake list instances")
			if err == nil {
				t.Fatalf("a scopeless card was billed: %q", out)
			}
			var refusal *actionRefusal
			if !errors.As(err, &refusal) {
				t.Fatalf("error %T = %v; want the shared refusal shape", err, err)
			}
			if refusal.refusal.Code != "provider_scope_missing" {
				t.Fatalf("refusal code = %q; want provider_scope_missing", refusal.refusal.Code)
			}
			for _, want := range []string{"james adopt", "--existing jms-1", "--account", "--region"} {
				if !strings.Contains(refusal.refusal.Fix, want) {
					t.Fatalf("fix %q does not name %q", refusal.refusal.Fix, want)
				}
			}
			if planIDPattern.MatchString(out) {
				t.Fatalf("a refused plan printed an id: %q", out)
			}
			if len(sink.Calls) != 0 {
				t.Fatalf("refusal wrote %d time(s); want 0", len(sink.Calls))
			}
			after, err := fx.store.Read(fx.name)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Fatal("refusal changed the card bytes")
			}
		})
	}
}

// --- JMS-90: the plan envelope's scope, cost delta, expiry and named read. ---

// planFactEnvelope decodes every member R33.3 names, beside the identity
// members the frozen surface already carried. It is spelled here, not taken
// from the command's own types, so a renamed or dropped wire member fails.
type planFactEnvelope struct {
	Schema  int    `json:"schema"`
	Command string `json:"command"`
	OK      bool   `json:"ok"`
	PlanID  string `json:"plan_id"`
	Verb    string `json:"verb"`
	Card    string `json:"card"`
	Scope   struct {
		Account string   `json:"account"`
		Regions []string `json:"regions"`
	} `json:"scope"`
	Account          string   `json:"account"`
	Regions          []string `json:"regions"`
	CostDelta        string   `json:"cost_delta"`
	ExpiresAt        string   `json:"expires_at"`
	RequiresApproval bool     `json:"requires_approval"`
	Source           string   `json:"source"`
	Summary          string   `json:"summary"`
}

// decodePlanFactEnvelope asserts out is exactly one envelope line with the
// expected command header and decodes it.
func decodePlanFactEnvelope(t *testing.T, out, command string) planFactEnvelope {
	t.Helper()
	trimmed := strings.TrimSuffix(out, "\n")
	if strings.Contains(trimmed, "\n") {
		t.Fatalf("output is not exactly one line: %q", out)
	}
	var env planFactEnvelope
	if err := json.Unmarshal([]byte(trimmed), &env); err != nil {
		t.Fatalf("decode plan envelope %q: %v", trimmed, err)
	}
	if env.Schema != 1 || env.Command != command || !env.OK {
		t.Fatalf("header = (schema %d, command %q, ok %v); want (1, %q, true)", env.Schema, env.Command, env.OK, command)
	}
	return env
}

// setFixtureRate rewrites the fixture card's declared rate so its cost/day is
// priced from a named source, exactly the inputs list, show and status derive
// the same figure from.
func setFixtureRate(t *testing.T, fx fixture, source, hourly string) {
	t.Helper()
	data, err := fx.store.Read(fx.name)
	if err != nil {
		t.Fatal(err)
	}
	var card model.Card
	body, findings := yamlio.Decode(fx.name, data, &card)
	if len(findings) != 0 {
		t.Fatalf("fixture does not decode: %v", findings)
	}
	card.Declared.RateSource = source
	card.Declared.HourlyRate = hourly
	writeCardFile(t, filepath.Join(fx.root, filepath.FromSlash(fx.name)), card, string(body))
}

// treeSnapshot renders every entry under root as one deterministic string
// (relative path, mode, bytes). A plan that writes a byte or creates a file
// changes it, which is what "writes zero bytes" has to mean.
func treeSnapshot(t *testing.T, root string) string {
	t.Helper()
	var buf bytes.Buffer
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		buf.WriteString(rel + " " + info.Mode().String())
		if d.IsDir() {
			buf.WriteString(" dir\n")
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		buf.WriteString(" " + string(data) + "\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// planFactVerbs is the three billed operations the plan verb serves, each with
// the billed verb that prints the same plan as text.
type planFactVerb struct {
	op   string
	from string
	verb func(ActionDeps) *cobra.Command
}

func planFactVerbs() []planFactVerb {
	return []planFactVerb{
		{adapter.StartOp, "stopped", NewStartVerb},
		{adapter.StopOp, "active", NewStopVerb},
		{adapter.DestroyOp, "active", newDestroyVerbWith},
	}
}

// TestPlanEnvelopeCarriesR333Facts is R33.3's acceptance: `plan --json` carries
// the card's scope, a cost delta, expires_at and requires_approval, and names
// the one read it performed — each equal to the value its named source yields
// (the card's creation-time scope, the derived cost rule, the injected plan
// stamp, the A9 gate, and the observation's --how).
func TestPlanEnvelopeCarriesR333Facts(t *testing.T) {
	for _, tc := range planFactVerbs() {
		t.Run(tc.op, func(t *testing.T) {
			fx := newActionFixture(t, tc.from)
			// $1.00/h is $24.00/day from the named source, so the card is
			// priced and the delta is a real figure rather than UNKNOWN.
			setFixtureRate(t, fx, "manual", "1.00")
			a := &testAdapter{facts: testFacts()}
			sink := &recordingSink{}
			deps := depsFor(fx, sink, a)

			out, err := runCommand(newPlanVerbWith(deps), append([]string{tc.op}, append(baseArgs(fx.name), "--json")...)...)
			if err != nil {
				t.Fatalf("plan %s --json: %v", tc.op, err)
			}
			env := decodePlanFactEnvelope(t, out, planCommand)

			// scope: the account and region the card was created in (W-1),
			// repeated by the account/regions members that stay as they were.
			if env.Scope.Account != scopedAccount {
				t.Fatalf("scope.account = %q; want the card's scope %q", env.Scope.Account, scopedAccount)
			}
			if len(env.Scope.Regions) != 1 || env.Scope.Regions[0] != scopedRegion {
				t.Fatalf("scope.regions = %v; want [%s]", env.Scope.Regions, scopedRegion)
			}
			if env.Account != env.Scope.Account || len(env.Regions) != 1 || env.Regions[0] != env.Scope.Regions[0] {
				t.Fatalf("account/regions = %q/%v; want the scope's %q/%v", env.Account, env.Regions, env.Scope.Account, env.Scope.Regions)
			}

			// cost_delta: both sides are the card's named rate, and a billed
			// start, stop or destroy changes no declared field, so the plan
			// re-prices nothing. A priced card says 0.00, not UNKNOWN.
			if env.CostDelta != "0.00" {
				t.Fatalf("cost_delta = %q; want 0.00 for a card priced from its named source", env.CostDelta)
			}

			// expires_at: the injected plan stamp plus the 15-minute TTL.
			if env.ExpiresAt != "2026-12-01T12:15:00Z" {
				t.Fatalf("expires_at = %q; want the plan stamp 2026-12-01T12:00:00Z + 15m", env.ExpiresAt)
			}

			// requires_approval: the A9 gate demands --yes for an apply.
			if !env.RequiresApproval {
				t.Fatal("requires_approval = false; the apply gate requires --yes")
			}

			// source: the read the plan performed, exactly the --how it used.
			if env.Source != "fake list instances" {
				t.Fatalf("source = %q; want the observation's --how", env.Source)
			}
		})
	}
}

// TestPlanCostDeltaUnknownWithoutNamedCost pins the second half of the cost
// rule: a card the named sources cannot price reports the literal UNKNOWN and
// no number is invented. The value carries no digit at all, so a 0 or a
// plausible-looking figure fails here.
func TestPlanCostDeltaUnknownWithoutNamedCost(t *testing.T) {
	cases := []struct {
		name    string
		source  string
		hourly  string
		wantWhy string
	}{
		{"no rate at all", "", "", "a card with no named source is unpriced"},
		{"source but no rate", "manual", "", "a named source with no rate is unpriced"},
		{"unusable rate", "manual", "not-a-number", "a rate that is not a number is refused, not rounded"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newActionFixture(t, "active")
			setFixtureRate(t, fx, tc.source, tc.hourly)
			a := &testAdapter{facts: testFacts()}
			deps := depsFor(fx, &recordingSink{}, a)

			out, err := runCommand(newPlanVerbWith(deps), append([]string{adapter.StopOp}, append(baseArgs(fx.name), "--json")...)...)
			if err != nil {
				t.Fatalf("plan stop --json: %v", err)
			}
			env := decodePlanFactEnvelope(t, out, planCommand)
			if env.CostDelta != "UNKNOWN" {
				t.Fatalf("cost_delta = %q; want UNKNOWN (%s)", env.CostDelta, tc.wantWhy)
			}
			if strings.ContainsAny(env.CostDelta, "0123456789") {
				t.Fatalf("cost_delta = %q carries a digit; an unknown cost must never become a number", env.CostDelta)
			}
		})
	}
}

// TestPlanVerbWritesNoBytes proves the no-writes guarantee on the fixture tree
// itself: the same bytes, the same modes and the same set of files before and
// after both the JSON and the text plan step.
func TestPlanVerbWritesNoBytes(t *testing.T) {
	for _, tc := range planFactVerbs() {
		t.Run(tc.op, func(t *testing.T) {
			fx := newActionFixture(t, tc.from)
			a := &testAdapter{facts: testFacts()}
			sink := &recordingSink{}
			deps := depsFor(fx, sink, a)
			before := treeSnapshot(t, fx.root)

			if _, err := runCommand(newPlanVerbWith(deps), append([]string{tc.op}, append(baseArgs(fx.name), "--json")...)...); err != nil {
				t.Fatalf("plan %s --json: %v", tc.op, err)
			}
			if _, err := runCommand(newPlanVerbWith(deps), append([]string{tc.op}, baseArgs(fx.name)...)...); err != nil {
				t.Fatalf("plan %s (text): %v", tc.op, err)
			}

			if after := treeSnapshot(t, fx.root); after != before {
				t.Fatalf("the plan verb changed the fixture tree:\nbefore:\n%s\nafter:\n%s", before, after)
			}
			if len(sink.Calls) != 0 || a.writes != 0 {
				t.Fatalf("plan wrote %d file(s) and billed %d time(s); want 0,0", len(sink.Calls), a.writes)
			}
		})
	}
}

// TestPlanVerbPerformsExactlyOneRead makes "the envelope names the one read it
// performs" a measured fact: one `plan --json` invocation is exactly one
// adapter observation, no more and no fewer.
func TestPlanVerbPerformsExactlyOneRead(t *testing.T) {
	for _, tc := range planFactVerbs() {
		t.Run(tc.op, func(t *testing.T) {
			fx := newActionFixture(t, tc.from)
			a := &testAdapter{facts: testFacts()}
			deps := depsFor(fx, &recordingSink{}, a)

			out, err := runCommand(newPlanVerbWith(deps), append([]string{tc.op}, append(baseArgs(fx.name), "--json")...)...)
			if err != nil {
				t.Fatalf("plan %s --json: %v", tc.op, err)
			}
			if a.reads != 1 {
				t.Fatalf("plan %s performed %d adapter read(s); want exactly 1", tc.op, a.reads)
			}
			if out == "" {
				t.Fatal("plan printed no envelope")
			}
		})
	}
}

// TestPlanVerbIDMatchesBilledVerbID is the one-id contract: the id the plan
// envelope prints is the id the billed verb's own plan step prints for the same
// card and the same observation, so `--plan <id>` can never be refused as
// stale for a plan the owner was just shown.
func TestPlanVerbIDMatchesBilledVerbID(t *testing.T) {
	for _, tc := range planFactVerbs() {
		t.Run(tc.op, func(t *testing.T) {
			fx := newActionFixture(t, tc.from)
			a := &testAdapter{facts: testFacts()}
			sink := &recordingSink{}
			deps := depsFor(fx, sink, a)

			billedOut, err := runCommand(tc.verb(deps), baseArgs(fx.name)...)
			if err != nil {
				t.Fatalf("billed %s plan step: %v", tc.op, err)
			}
			billedID := planIDFrom(t, billedOut)

			out, err := runCommand(newPlanVerbWith(deps), append([]string{tc.op}, append(baseArgs(fx.name), "--json")...)...)
			if err != nil {
				t.Fatalf("plan %s --json: %v", tc.op, err)
			}
			env := decodePlanFactEnvelope(t, out, planCommand)
			if env.PlanID != billedID {
				t.Fatalf("plan_id = %s; want the billed verb's %s", env.PlanID, billedID)
			}
			if len(sink.Calls) != 0 || a.writes != 0 {
				t.Fatalf("planning billed %d time(s) and wrote %d file(s); want 0,0", a.writes, len(sink.Calls))
			}
		})
	}
}
