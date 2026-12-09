// File preflight_test.go: R41/S10 end to end through the real cobra commands.
//
// Every case injects a fake prober and the existing recording fake adapter, so
// no case starts aws, reads ~/.james or touches a credential (R41.6).
package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// preflightProber is the fake probe seam. It answers from a denial table and
// records every call, so a test can prove the exact verb and scope probed.
type preflightProber struct {
	denied map[string]bool
	calls  int
	verbs  []string
	scopes []gates.ProbeScope
}

func (p *preflightProber) Probe(verb string, scope gates.ProbeScope) (gates.ProbeResult, error) {
	p.calls++
	p.verbs = append(p.verbs, verb)
	p.scopes = append(p.scopes, scope)
	// RequiredActions mirrors the production prober: a billed verb's policy set
	// or the launch set for `create`, so preflight on a draft is exercised with
	// the same table the real probe reads.
	required, ok := gates.RequiredActions(verb)
	if !ok {
		return gates.ProbeResult{}, nil
	}
	result := gates.ProbeResult{Verb: verb, Scope: scope}
	for _, permission := range required {
		result.Outcomes = append(result.Outcomes, gates.ProbeOutcome{
			Action:   permission.Action,
			Optional: permission.Optional,
			Denied:   p.denied[permission.Action],
			How:      "aws ec2 probe " + permission.Action,
		})
	}
	return result, nil
}

// newPreflightFixture is a card on the AWS adapter with a creation-time scope
// and an observed instance: the shape a billed plan is allowed to probe.
func newPreflightFixture(t *testing.T, state string) fixture {
	t.Helper()
	root := t.TempDir()
	name := "machines/jms-41.yaml"
	if err := os.MkdirAll(filepath.Join(root, "machines"), 0o755); err != nil {
		t.Fatal(err)
	}
	card := model.Card{
		ID: "jms-41", Name: "preflight-card", Adapter: "aws",
		Scope: &model.Scope{Account: scopedAccount, Region: scopedRegion},
		Declared: model.DeclaredFields{
			Purpose: "preflight", LoginUser: "ubuntu", Port: 22,
			HourlyRate: "0.10", RateSource: "manual",
		},
		Observed: model.ObservedFields{
			State: state, Address: "203.0.113.10", Size: "t3.micro",
			ProviderID: "i-0123456789abcdef0",
		},
		ChangeLog: []model.Change{{
			Field: "observed.state", Verb: "observe", How: "aws ec2 describe-instances", At: "2026-12-01T09:00:00Z",
		}},
	}
	writeCardFile(t, filepath.Join(root, filepath.FromSlash(name)), card, "owner note\n")
	return fixture{store: dirStore{root: root}, root: root, name: name, card: card}
}

// preflightDeps wires the fake adapter, a file sink at the fixture root and
// the fake prober. It is the one injection point every case shares.
func preflightDeps(fx fixture, sink writeSink, a *testAdapter, prober gates.Prober) ActionDeps {
	return ActionDeps{
		Store: fx.store, Sink: sink,
		NewAdapter: func(name, account string, regions []string) (adapter.Adapter, error) { return a, nil },
		At:         "2026-12-01T12:00:00Z",
		Prober:     prober,
	}
}

func preflightRefusalCode(t *testing.T, err error) string {
	t.Helper()
	var refusal *actionRefusal
	if !errors.As(err, &refusal) {
		t.Fatalf("error %T = %v; want the shared refusal shape", err, err)
	}
	return refusal.refusal.Code
}

// TestPreflightMissingRefusesPlan is R41.1: a verb-critical permission is
// POLICY.MISSING at check and at plan, exits non-zero, prints no plan id and
// names the exact action and scope.
func TestPreflightMissingRefusesPlan(t *testing.T) {
	fx := newPreflightFixture(t, "stopped")
	prober := &preflightProber{denied: map[string]bool{"ec2:StartInstances": true}}
	deps := preflightDeps(fx, &recordingSink{}, &testAdapter{facts: testFacts()}, prober)

	for _, tc := range []struct {
		name string
		run  func() (string, error)
	}{
		{"plan verb", func() (string, error) { return runCommand(newPlanVerbWith(deps), "start", fx.name) }},
		{"start verb", func() (string, error) { return runCommand(NewStartVerb(deps), fx.name) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := tc.run()
			if err == nil {
				t.Fatalf("a missing StartInstances permission was accepted: %q", out)
			}
			if code := preflightRefusalCode(t, err); code != gates.PolicyMissingCode {
				t.Errorf("code = %q, want %q", code, gates.PolicyMissingCode)
			}
			if planIDPattern.MatchString(out) || strings.Contains(out, `"plan_id"`) {
				t.Errorf("a refused plan printed an id: %q", out)
			}
			for _, want := range []string{"ec2:StartInstances", scopedAccount, scopedRegion} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("refusal %q does not name %q", err.Error(), want)
				}
			}
		})
	}
	if prober.calls == 0 {
		t.Error("no probe ran; the gate proved nothing")
	}
	if prober.scopes[0].InstanceID != "i-0123456789abcdef0" {
		t.Errorf("probe scope instance = %q", prober.scopes[0].InstanceID)
	}
}

// TestPreflightMissingAtCheck is R41.1's check half, through the check verb:
// a billed card with a missing permission produces the typed finding.
func TestPreflightMissingAtCheck(t *testing.T) {
	fx := newPreflightFixture(t, "stopped")
	prober := &preflightProber{denied: map[string]bool{"ec2:StartInstances": true}}
	out, err := runCommand(NewCheckVerb(CheckDeps{Store: fx.store, Prober: prober}), "--json")
	if code := ExitCode(err); code != ExitFindings {
		t.Fatalf("check exit = %d, want %d; output %q", code, ExitFindings, out)
	}
	if !strings.Contains(out, gates.PolicyMissingCode) {
		t.Fatalf("check output does not carry %s: %q", gates.PolicyMissingCode, out)
	}
	if !strings.Contains(out, "ec2:StartInstances") || !strings.Contains(out, scopedRegion) {
		t.Fatalf("check finding does not name the action and scope: %q", out)
	}
}

// TestPreflightPartialStillIssuesPlan is R41.2: a card that can start but not
// DescribeVolumes warns, leaves storage unknown, shows per_day ?, and still
// gets a start plan.
func TestPreflightPartialStillIssuesPlan(t *testing.T) {
	fx := newPreflightFixture(t, "stopped")
	prober := &preflightProber{denied: map[string]bool{"ec2:DescribeVolumes": true}}
	sink := &recordingSink{}
	deps := preflightDeps(fx, sink, &testAdapter{facts: testFacts()}, prober)

	out, err := runCommand(newPlanVerbWith(deps), "start", fx.name)
	if err != nil {
		t.Fatalf("a missing optional permission refused the plan: %v\noutput: %q", err, out)
	}
	if !planIDPattern.MatchString(out) {
		t.Fatalf("no plan id was issued: %q", out)
	}
	if !strings.Contains(out, gates.PolicyPartialCode) {
		t.Errorf("plan output does not carry %s: %q", gates.PolicyPartialCode, out)
	}
	if !strings.Contains(out, "storage: unknown") {
		t.Errorf("storage was not left unknown: %q", out)
	}
	if !strings.Contains(out, "per_day: ?") {
		t.Errorf("per_day was not left ?: %q", out)
	}
	if len(sink.Calls) != 0 {
		t.Errorf("printing the plan wrote %d file(s)", len(sink.Calls))
	}

	id := planIDFrom(t, out)
	if _, err := runCommand(NewStartVerb(deps), fx.name, "--yes", "--plan", id); err != nil {
		t.Fatalf("applying the partial plan: %v", err)
	}
	if len(sink.Calls) != 1 {
		t.Fatalf("apply wrote %d time(s), want 1", len(sink.Calls))
	}
}

// TestPreflightCapabilityNotSupported is R41.3: an unimplemented verb is a
// capability gap with no IAM hint, and --best-effort cannot downgrade it.
func TestPreflightCapabilityNotSupported(t *testing.T) {
	fx := newPreflightFixture(t, "stopped")
	prober := &preflightProber{denied: map[string]bool{"ec2:StartInstances": true}}
	deps := preflightDeps(fx, &recordingSink{}, &testAdapter{facts: testFacts()}, prober)

	for _, args := range [][]string{
		{"create", fx.name},
		{"create", fx.name, "--best-effort"},
	} {
		out, err := runCommand(newPlanVerbWith(deps), args...)
		if err == nil {
			t.Fatalf("plan %v was accepted: %q", args, out)
		}
		if code := preflightRefusalCode(t, err); code != gates.CapabilityNotSupportedCode {
			t.Errorf("plan %v code = %q, want %q", args, code, gates.CapabilityNotSupportedCode)
		}
		lower := strings.ToLower(err.Error())
		for _, banned := range []string{"iam", "ec2:", "arn:"} {
			if strings.Contains(lower, banned) {
				t.Errorf("capability refusal %q carries %q", err.Error(), banned)
			}
		}
	}
	if prober.calls != 0 {
		t.Errorf("a capability gap probed the network %d time(s)", prober.calls)
	}
}

// TestPreflightBestEffort is R41.4: --best-effort downgrades POLICY.MISSING to
// a warning, stamps permissions: unverified, still requires an explicit --yes,
// and never downgrades CAPABILITY.NOT_SUPPORTED.
func TestPreflightBestEffort(t *testing.T) {
	fx := newPreflightFixture(t, "stopped")
	prober := &preflightProber{denied: map[string]bool{"ec2:StartInstances": true}}
	sink := &fileSink{root: fx.root}
	deps := preflightDeps(fx, sink, &testAdapter{facts: testFacts()}, prober)

	out, err := runCommand(newPlanVerbWith(deps), "start", fx.name, "--best-effort")
	if err != nil {
		t.Fatalf("--best-effort did not issue a plan: %v\noutput: %q", err, out)
	}
	if !strings.Contains(out, "permissions: unverified") {
		t.Fatalf("plan was not stamped permissions: unverified: %q", out)
	}
	if !strings.Contains(out, gates.PolicyMissingCode) {
		t.Errorf("plan does not carry the downgraded %s warning: %q", gates.PolicyMissingCode, out)
	}
	id := planIDFrom(t, out)

	// An id alone is not consent: the unverified plan needs --yes.
	_, err = runCommand(NewStartVerb(deps), fx.name, "--best-effort", "--plan", id)
	if err == nil {
		t.Fatal("an unverified plan was applied with --plan alone")
	}
	if code := preflightRefusalCode(t, err); code != gates.PermissionsUnverifiedCode {
		t.Errorf("code = %q, want %q", code, gates.PermissionsUnverifiedCode)
	}
	if len(sink.Calls) != 0 {
		t.Fatalf("a refused unverified apply wrote %d file(s)", len(sink.Calls))
	}

	if _, err := runCommand(NewStartVerb(deps), fx.name, "--best-effort", "--yes", "--plan", id); err != nil {
		t.Fatalf("applying an unverified plan with --yes: %v", err)
	}
	if len(sink.Calls) != 1 {
		t.Fatalf("apply wrote %d time(s), want 1", len(sink.Calls))
	}
	data, err := fx.store.Read(fx.name)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "permissions: unverified") {
		t.Errorf("applied card does not carry permissions: unverified:\n%s", data)
	}

	// CAPABILITY.NOT_SUPPORTED stays an error under --best-effort.
	if _, err := runCommand(newPlanVerbWith(deps), "create", fx.name, "--best-effort"); err == nil {
		t.Fatal("--best-effort downgraded CAPABILITY.NOT_SUPPORTED")
	} else if code := preflightRefusalCode(t, err); code != gates.CapabilityNotSupportedCode {
		t.Errorf("code = %q, want %q", code, gates.CapabilityNotSupportedCode)
	}
}

// TestPreflightObservationRecorded is R41.5: the probe is a change_log
// observation (verb preflight, how the command) whose TTL is the plan's
// expires_at, and it is appended by the apply, never by the plan.
func TestPreflightObservationRecorded(t *testing.T) {
	fx := newPreflightFixture(t, "stopped")
	prober := &preflightProber{}
	sink := &fileSink{root: fx.root}
	deps := preflightDeps(fx, sink, &testAdapter{facts: testFacts()}, prober)

	before, err := fx.store.Read(fx.name)
	if err != nil {
		t.Fatal(err)
	}
	jsonOut, err := runCommand(newPlanVerbWith(deps), "start", fx.name, "--json")
	if err != nil {
		t.Fatalf("plan --json: %v", err)
	}
	env := decodePlanFactEnvelope(t, jsonOut, "plan")
	during, err := fx.store.Read(fx.name)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(during) {
		t.Fatal("the plan changed the card; a plan must write zero bytes")
	}

	if _, err := runCommand(NewStartVerb(deps), fx.name, "--yes", "--plan", env.PlanID); err != nil {
		t.Fatalf("apply: %v", err)
	}
	data, err := fx.store.Read(fx.name)
	if err != nil {
		t.Fatal(err)
	}
	var card model.Card
	if _, findings := yamlio.Decode(fx.name, data, &card); len(findings) != 0 {
		t.Fatalf("applied card does not decode: %+v", findings)
	}
	var entry *model.Change
	for i := range card.ChangeLog {
		if card.ChangeLog[i].Verb == model.PreflightVerb {
			entry = &card.ChangeLog[i]
			break
		}
	}
	if entry == nil {
		t.Fatalf("no preflight observation in the change log: %+v", card.ChangeLog)
	}
	if entry.Field != "permissions" {
		t.Errorf("preflight field = %q, want permissions", entry.Field)
	}
	if !strings.HasPrefix(entry.How, "aws ec2 probe ") {
		t.Errorf("preflight how = %q, want the exact probe command", entry.How)
	}
	if entry.At != deps.At {
		t.Errorf("preflight at = %q, want the plan stamp %q", entry.At, deps.At)
	}
	expires, err := time.Parse(time.RFC3339, env.ExpiresAt)
	if err != nil {
		t.Fatalf("expires_at %q: %v", env.ExpiresAt, err)
	}
	at, err := time.Parse(time.RFC3339, entry.At)
	if err != nil {
		t.Fatalf("preflight at %q: %v", entry.At, err)
	}
	if got := at.Add(planTTL); !got.Equal(expires) {
		t.Errorf("preflight TTL ends at %s, plan expires_at is %s", got.Format(time.RFC3339), env.ExpiresAt)
	}
}

// TestPreflightVerifiedPlanHasNoUnverifiedStamp proves the pass case is not
// over-broad: a permitted probe issues a normal plan with no unverified stamp
// and applies through the ordinary two-step gate.
func TestPreflightVerifiedPlanHasNoUnverifiedStamp(t *testing.T) {
	fx := newPreflightFixture(t, "stopped")
	prober := &preflightProber{}
	sink := &fileSink{root: fx.root}
	deps := preflightDeps(fx, sink, &testAdapter{facts: testFacts()}, prober)

	out, err := runCommand(newPlanVerbWith(deps), "start", fx.name)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if strings.Contains(out, gates.PermissionsUnverified) {
		t.Errorf("a verified plan carries the unverified stamp: %q", out)
	}
	id := planIDFrom(t, out)
	if _, err := runCommand(NewStartVerb(deps), fx.name, "--yes", "--plan", id); err != nil {
		t.Fatalf("a verified plan applied with --yes --plan: %v", err)
	}
	data, err := fx.store.Read(fx.name)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "permissions: unverified") {
		t.Error("a verified apply stamped permissions: unverified")
	}
}
