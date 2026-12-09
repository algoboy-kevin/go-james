// File preflight_test.go: the R41/S10 permission preflight contract, proven
// against a fake prober. No case starts a process or touches the network.
package gates_test

import (
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/model"
)

// fakeProber answers from a fixed denial table. It records every probe so a
// test can prove check probed exactly the cards that declared a billed intent.
type fakeProber struct {
	denied map[string]bool
	calls  int
	scopes []gates.ProbeScope
	verbs  []string
	err    error
}

func (f *fakeProber) Probe(verb string, scope gates.ProbeScope) (gates.ProbeResult, error) {
	f.calls++
	f.scopes = append(f.scopes, scope)
	f.verbs = append(f.verbs, verb)
	if f.err != nil {
		return gates.ProbeResult{}, f.err
	}
	required, ok := gates.Permissions(verb)
	if !ok {
		return gates.ProbeResult{}, nil
	}
	result := gates.ProbeResult{Verb: verb, Scope: scope}
	for _, permission := range required {
		result.Outcomes = append(result.Outcomes, gates.ProbeOutcome{
			Action:   permission.Action,
			Optional: permission.Optional,
			Denied:   f.denied[permission.Action],
			How:      "aws ec2 probe " + permission.Action,
		})
	}
	return result, nil
}

// TestPreflightCodes pins the three public codes and the apply-time refusal.
func TestPreflightCodes(t *testing.T) {
	if gates.PolicyMissingCode != "POLICY.MISSING" {
		t.Errorf("missing code = %q", gates.PolicyMissingCode)
	}
	if gates.PolicyPartialCode != "POLICY.PARTIAL" {
		t.Errorf("partial code = %q", gates.PolicyPartialCode)
	}
	if gates.CapabilityNotSupportedCode != "CAPABILITY.NOT_SUPPORTED" {
		t.Errorf("capability code = %q", gates.CapabilityNotSupportedCode)
	}
	if gates.PermissionsUnverifiedCode != "permissions_unverified" {
		t.Errorf("unverified code = %q", gates.PermissionsUnverifiedCode)
	}
}

// TestPermissionsTable proves each implemented verb names its action, and
// that only DescribeVolumes is optional (the one that fills the disk).
func TestPermissionsTable(t *testing.T) {
	cases := []struct {
		verb     string
		required string
	}{
		{"start", "ec2:StartInstances"},
		{"stop", "ec2:StopInstances"},
		{"destroy", "ec2:TerminateInstances"},
	}
	for _, tc := range cases {
		t.Run(tc.verb, func(t *testing.T) {
			perms, ok := gates.Permissions(tc.verb)
			if !ok {
				t.Fatalf("verb %q has no permission contract", tc.verb)
			}
			var sawRequired, sawOptional bool
			for _, p := range perms {
				if p.Action == tc.required && !p.Optional {
					sawRequired = true
				}
				if p.Action == "ec2:DescribeVolumes" && p.Optional {
					sawOptional = true
				}
			}
			if !sawRequired {
				t.Errorf("%s does not require %s", tc.verb, tc.required)
			}
			if !sawOptional {
				t.Errorf("%s does not treat ec2:DescribeVolumes as optional", tc.verb)
			}
		})
	}
	if _, ok := gates.Permissions("create"); ok {
		t.Error("create has a permission contract; it is a capability gap, not a policy gap")
	}
	if !gates.IsUnimplementedVerb("create") {
		t.Error("create is not typed as unimplemented")
	}
	if gates.IsUnimplementedVerb("deploy") {
		t.Error("a typo was typed as a capability gap")
	}
}

// TestPolicyMissingFinding proves R41.1 at the finding level: the exact action
// and scope are named, the fix names the action only (never an ARN), and the
// severity is an error.
func TestPolicyMissingFinding(t *testing.T) {
	scope := gates.ProbeScope{Account: "prod-profile", Region: "us-east-1", InstanceID: "i-0123456789abcdef0"}
	f := gates.PolicyMissingFinding("machines/web-1.yaml", scope, "ec2:StartInstances", false)
	if f.Code != gates.PolicyMissingCode {
		t.Errorf("code = %q", f.Code)
	}
	if f.Severity != model.SeverityError {
		t.Errorf("severity = %q, want error", f.Severity)
	}
	for _, want := range []string{"ec2:StartInstances", "prod-profile", "us-east-1"} {
		if !strings.Contains(f.Message, want) {
			t.Errorf("message %q does not name %q", f.Message, want)
		}
	}
	if !strings.Contains(f.Fix, "ec2:StartInstances") {
		t.Errorf("fix %q does not name the action", f.Fix)
	}
	if strings.Contains(f.Message+f.Fix, "arn:") {
		t.Errorf("fix names an ARN: %q", f.Message+" "+f.Fix)
	}
}

// TestPolicyMissingDowngraded proves --best-effort turns POLICY.MISSING into a
// warning that names the unverified stamp; the code is unchanged.
func TestPolicyMissingDowngraded(t *testing.T) {
	scope := gates.ProbeScope{Account: "prod-profile", Region: "us-east-1"}
	f := gates.PolicyMissingFinding("web-1", scope, "ec2:StartInstances", true)
	if f.Code != gates.PolicyMissingCode {
		t.Errorf("code = %q, want the same POLICY.MISSING code", f.Code)
	}
	if f.Severity != model.SeverityWarning {
		t.Errorf("severity = %q, want warning", f.Severity)
	}
	if !strings.Contains(f.Message, gates.PermissionsUnverified) {
		t.Errorf("message %q does not stamp permissions: %s", f.Message, gates.PermissionsUnverified)
	}
}

// TestPolicyPartialFinding proves R41.2's finding: a warning, the disk stays
// unknown, per_day is ?, and the plan is not refused.
func TestPolicyPartialFinding(t *testing.T) {
	scope := gates.ProbeScope{Account: "prod-profile", Region: "us-east-1"}
	f := gates.PolicyPartialFinding("web-1", scope, "ec2:DescribeVolumes")
	if f.Code != gates.PolicyPartialCode {
		t.Errorf("code = %q", f.Code)
	}
	if f.Severity != model.SeverityWarning {
		t.Errorf("severity = %q, want warning", f.Severity)
	}
	if !strings.Contains(f.Message, "unknown") || !strings.Contains(f.Message, "?") {
		t.Errorf("message %q does not leave the disk unknown and per_day ?", f.Message)
	}
	if _, ok := gates.FirstError([]model.Finding{f}); ok {
		t.Error("a POLICY.PARTIAL finding refused a plan")
	}
}

// TestCapabilityFindingHasNoIAMHint proves R41.3: the capability gap names no
// permission, action or ARN anywhere, so an operator is not sent to debug IAM.
func TestCapabilityFindingHasNoIAMHint(t *testing.T) {
	f := gates.CapabilityFinding("web-1", "create")
	if f.Code != gates.CapabilityNotSupportedCode {
		t.Errorf("code = %q", f.Code)
	}
	text := strings.ToLower(f.Message + " " + f.Fix)
	for _, banned := range []string{"iam", "ec2:", "arn:"} {
		if strings.Contains(text, banned) {
			t.Errorf("capability finding carries %q: %q", banned, f.Message+" "+f.Fix)
		}
	}
}

// TestPreflightFindings proves the typing split: a required denial is an
// error (or a warning with bestEffort), an optional denial is always a
// warning, and an allowed probe contributes nothing.
func TestPreflightFindings(t *testing.T) {
	scope := gates.ProbeScope{Account: "prod-profile", Region: "us-east-1"}
	required := []gates.ProbeOutcome{
		{Action: "ec2:StartInstances", Denied: false},
		{Action: "ec2:DescribeVolumes", Optional: true, Denied: true},
	}
	result := gates.ProbeResult{Verb: "start", Scope: scope, Outcomes: required}
	got := gates.PreflightFindings("web-1", result, false)
	if len(got) != 1 || got[0].Code != gates.PolicyPartialCode {
		t.Fatalf("findings = %+v, want one POLICY.PARTIAL", got)
	}
	if !gates.VolumesDenied(result) {
		t.Error("VolumesDenied = false after a denied DescribeVolumes")
	}
	if len(gates.DeniedRequired(result)) != 0 {
		t.Error("an allowed required action was reported denied")
	}

	deniedCritical := gates.ProbeResult{Verb: "start", Scope: scope, Outcomes: []gates.ProbeOutcome{
		{Action: "ec2:StartInstances", Denied: true, How: "aws ec2 start-instances --dry-run"},
	}}
	got = gates.PreflightFindings("web-1", deniedCritical, false)
	if _, ok := gates.FirstError(got); !ok {
		t.Fatalf("a denied required action did not produce an error: %+v", got)
	}
	if got := gates.ProbeCommand(deniedCritical); got != "aws ec2 start-instances --dry-run" {
		t.Errorf("ProbeCommand = %q", got)
	}
	got = gates.PreflightFindings("web-1", deniedCritical, true)
	if _, ok := gates.FirstError(got); ok {
		t.Fatalf("--best-effort left an error finding: %+v", got)
	}
	if len(gates.DeniedRequired(deniedCritical)) != 1 {
		t.Error("a denied required action was not counted")
	}
}

// TestBilledIntentAndPrimaryVerb proves which cards check probes: only one
// that declares a billed intent, and one verb per card.
func TestBilledIntentAndPrimaryVerb(t *testing.T) {
	cases := []struct {
		name     string
		state    string
		provider string
		intent   bool
		primary  string
	}{
		{"active", "active", "", true, "stop"},
		{"stopped", "stopped", "i-0123456789abcdef0", true, "start"},
		{"draft with instance", "draft", "i-0123456789abcdef0", true, "start"},
		{"draft at rest", "draft", "", false, ""},
		{"destroyed", "destroyed", "i-0123456789abcdef0", true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			card := model.Card{Observed: model.ObservedFields{State: tc.state, ProviderID: tc.provider}}
			if got := gates.BilledIntent(card); got != tc.intent {
				t.Errorf("BilledIntent = %v, want %v", got, tc.intent)
			}
			if got := gates.PrimaryVerb(card); got != tc.primary {
				t.Errorf("PrimaryVerb = %q, want %q", got, tc.primary)
			}
		})
	}
}

// TestCheckProbesOnlyBilledIntent is S10 §6 ruling 4 at check: a store with
// one billed card and one draft card at rest probes once, and a nil prober
// probes zero times (R19's no-network-at-rest guarantee).
func TestCheckProbesOnlyBilledIntent(t *testing.T) {
	root := t.TempDir()
	writeCard(t, root, "billed.yaml", preflightCardYAML("billed", "stopped", "i-0123456789abcdef0", true))
	writeCard(t, root, "draft.yaml", preflightCardYAML("draft", "draft", "", false))

	prober := &fakeProber{denied: map[string]bool{"ec2:StartInstances": true}}
	result := gates.Check(gates.Options{Store: tempStore{root: root}, Prober: prober})
	if prober.calls != 1 {
		t.Fatalf("probe calls = %d, want exactly one (the billed card)", prober.calls)
	}
	if prober.verbs[0] != "start" {
		t.Errorf("probed verb = %q, want start for a stopped card", prober.verbs[0])
	}
	if prober.scopes[0].InstanceID != "i-0123456789abcdef0" {
		t.Errorf("probe scope instance = %q", prober.scopes[0].InstanceID)
	}
	found := false
	for _, f := range result.Findings {
		if f.Code == gates.PolicyMissingCode {
			found = true
			if !strings.Contains(f.Message, "ec2:StartInstances") {
				t.Errorf("POLICY.MISSING %q does not name the action", f.Message)
			}
			if !strings.Contains(f.Message, "prod-profile") || !strings.Contains(f.Message, "us-east-1") {
				t.Errorf("POLICY.MISSING %q does not name the scope", f.Message)
			}
		}
	}
	if !found {
		t.Fatalf("check produced no POLICY.MISSING finding: %+v", result.Findings)
	}
	if code := gates.ExitCode(result); code != 1 {
		t.Errorf("exit = %d, want 1 for a POLICY.MISSING error", code)
	}

	// No prober: a store at rest is read without a network call.
	if result := gates.Check(gates.Options{Store: tempStore{root: root}}); len(result.Findings) != 0 {
		t.Errorf("a nil prober produced findings: %+v", result.Findings)
	}
}

// TestCheckSkipsNonAWSCards proves the EC2 contract is not applied to another
// provider's card.
func TestCheckSkipsNonAWSCards(t *testing.T) {
	root := t.TempDir()
	writeCard(t, root, "do.yaml", strings.Replace(
		preflightCardYAML("do", "stopped", "i-0123456789abcdef0", true),
		`adapter: "aws"`, `adapter: "digitalocean"`, 1))
	prober := &fakeProber{}
	if result := gates.Check(gates.Options{Store: tempStore{root: root}, Prober: prober}); len(result.Findings) != 0 {
		t.Errorf("findings = %+v, want none", result.Findings)
	}
	if prober.calls != 0 {
		t.Errorf("prober called %d times for a non-AWS card", prober.calls)
	}
}

// preflightCardYAML renders a strict card with an optional scope and provider
// id, so a check test can declare (or not declare) a billed intent.
func preflightCardYAML(id, state, provider string, scoped bool) string {
	scope := ""
	if scoped {
		scope = "scope:\n  account: \"prod-profile\"\n  region: \"us-east-1\"\n"
	}
	return `---
id: "` + id + `"
name: "` + id + `"
adapter: "aws"
` + scope + `declared:
  purpose: "test"
  notes: ""
  keep: true
  key_pointer: ""
  login_user: "ubuntu"
  port: 22
  route: ""
  hourly_rate: "0.10"
  monthly_rate: ""
  rate_source: "manual"
  desired_build: ""
observed:
  state: "` + state + `"
  address: ""
  size: ""
  specs: ""
  running_build: ""
  provider_id: "` + provider + `"
change_log:
  - field: "state"
    verb: "observe"
    how: "aws ec2 describe-instances"
    at: "2026-12-01T09:00:00Z"
---
test card
`
}

// TestPreflightVerbsPerShape is S17 §1's ruling: which verbs a card is probed
// for is decided by its shape, and a draft is probed for the launch set even
// though it has no instance to name.
func TestPreflightVerbsPerShape(t *testing.T) {
	scope := &model.Scope{Account: "dev-profile", Region: "us-east-1"}
	cases := []struct {
		name string
		card model.Card
		want []string
	}{
		{
			name: "draft probes the launch set",
			card: model.Card{Adapter: "aws", Scope: scope, Observed: model.ObservedFields{State: "draft"}},
			want: []string{"create"},
		},
		{
			name: "stopped bound card probes start",
			card: model.Card{Adapter: "aws", Scope: scope, Observed: model.ObservedFields{
				State: "stopped", ProviderID: "i-0123456789abcdef0",
			}},
			want: []string{"start"},
		},
		{
			name: "active bound card probes stop",
			card: model.Card{Adapter: "aws", Scope: scope, Observed: model.ObservedFields{
				State: "active", ProviderID: "i-0123456789abcdef0",
			}},
			want: []string{"stop"},
		},
		{
			name: "bound card with no state probes start",
			card: model.Card{Adapter: "aws", Scope: scope, Observed: model.ObservedFields{
				ProviderID: "i-0123456789abcdef0",
			}},
			want: []string{"start"},
		},
		{
			name: "destroyed card needs nothing",
			card: model.Card{Adapter: "aws", Scope: scope, Observed: model.ObservedFields{
				State: "destroyed", ProviderID: "i-0123456789abcdef0",
			}},
			want: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := gates.PreflightVerbs(tc.card)
			if len(got) != len(tc.want) {
				t.Fatalf("verbs = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("verbs = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

// TestRequiredActionsIncludesLaunchSet proves the launch permission is probed
// for `create` without create ever becoming a policy gap: Permissions stays
// false for it, so a plan still refuses CAPABILITY.NOT_SUPPORTED rather than
// POLICY.MISSING (R41.3).
func TestRequiredActionsIncludesLaunchSet(t *testing.T) {
	if _, ok := gates.Permissions("create"); ok {
		t.Fatal("create gained a policy contract; a capability gap must not become a policy gap")
	}
	launch, ok := gates.UnimplementedRequirements("create")
	if !ok || len(launch) == 0 {
		t.Fatal("create has no would-require set; preflight cannot probe a draft")
	}
	var sawRunInstances bool
	for _, permission := range launch {
		if permission.Action == "ec2:RunInstances" {
			sawRunInstances = true
		}
	}
	if !sawRunInstances {
		t.Errorf("launch set = %v, want ec2:RunInstances", launch)
	}
	required, ok := gates.RequiredActions("create")
	if !ok || len(required) != len(launch) {
		t.Fatalf("RequiredActions(create) = %v, %v; want the launch set", required, ok)
	}
	if _, ok := gates.RequiredActions("deploy"); ok {
		t.Error("RequiredActions invented a set for a typo")
	}
}

// TestVerdictsFromMapsDenials is R53.1/R53.3 at the rule level: OK, MISSING and
// PARTIAL come straight from the probe outcomes and carry the codes plan
// already produces, never a second vocabulary.
func TestVerdictsFromMapsDenials(t *testing.T) {
	scope := gates.ProbeScope{Account: "dev-profile", Region: "us-east-1"}
	result := gates.ProbeResult{Verb: "start", Scope: scope, Outcomes: []gates.ProbeOutcome{
		{Action: "ec2:StartInstances"},
		{Action: "ec2:DescribeInstances", Denied: true},
		{Action: "ec2:DescribeVolumes", Optional: true, Denied: true},
	}}
	verdicts := gates.VerdictsFrom(result)
	if len(verdicts) != 3 {
		t.Fatalf("verdicts = %v, want one per action", verdicts)
	}
	wantVerdict := []string{gates.VerdictOK, gates.VerdictMissing, gates.VerdictPartial}
	wantCode := []string{"", gates.PolicyMissingCode, gates.PolicyPartialCode}
	for i, verdict := range verdicts {
		if verdict.Verb != "start" || verdict.Action != result.Outcomes[i].Action {
			t.Errorf("verdict %d = %+v, want verb start and action %q", i, verdict, result.Outcomes[i].Action)
		}
		if verdict.Verdict != wantVerdict[i] || verdict.Code != wantCode[i] {
			t.Errorf("verdict %d = (%s, %s), want (%s, %s)",
				i, verdict.Verdict, verdict.Code, wantVerdict[i], wantCode[i])
		}
		if verdict.Scope.Account != "dev-profile" || verdict.Scope.Region != "us-east-1" {
			t.Errorf("verdict %d lost the scope: %+v", i, verdict.Scope)
		}
	}
	if !gates.AnyMissing(verdicts) {
		t.Error("AnyMissing = false with one MISSING verdict")
	}
	clean := gates.VerdictsFrom(gates.ProbeResult{Verb: "start", Scope: scope, Outcomes: []gates.ProbeOutcome{
		{Action: "ec2:StartInstances"},
		{Action: "ec2:DescribeVolumes", Optional: true, Denied: true},
	}})
	if gates.AnyMissing(clean) {
		t.Error("AnyMissing = true when only PARTIAL/OK verdicts exist")
	}
	if len(gates.PreflightLines(clean)) != 2 {
		t.Errorf("PreflightLines = %v, want one line per action", gates.PreflightLines(clean))
	}
}
