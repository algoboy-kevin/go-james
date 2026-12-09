package adapter_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/awscli"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

// This file is the JMS-43 acceptance suite. Every lifecycle test injects the
// fakeRunner declared in aws_test.go: no test starts a process or reaches AWS.
// The production wiring of the process seam lives in internal/cmd/action_io.go.

// confirmedOptions is a plan that has passed the two-step gate. Start/Stop
// refuse it without a plan id or --yes, so no argv is built before this point.
func confirmedOptions() adapter.Options {
	o := cliOptions()
	o.PlanID = "plan-abc123"
	o.Yes = true
	return o
}

// wantInvocation checks one recorded call against its exact argv. Program is
// the fixed literal "aws" and Args is an argv list, never a shell string.
func wantInvocation(t *testing.T, got runner.Invocation, want []string) {
	t.Helper()
	if got.Program != "aws" {
		t.Errorf("Program = %q, want the fixed literal %q", got.Program, "aws")
	}
	if !reflect.DeepEqual(got.Args, want[1:]) {
		t.Errorf("argv = %q, want %q", append([]string{got.Program}, got.Args...), want)
	}
	if got.Timeout != 0 {
		t.Errorf("Timeout = %v, want 0 (the runner applies its 60s default)", got.Timeout)
	}
}

func describeInvocation() []string {
	return awscli.ListArgv("us-east-1")
}

// TestLifecycleStartBillsThroughRunner is the T5 front-door acceptance for
// start: with the gate confirmed, the adapter describes the one instance and
// then issues the exact start-instances argv through the process seam. The
// fake runner proves no real process was started.
func TestLifecycleStartBillsThroughRunner(t *testing.T) {
	fake := &fakeRunner{results: []runner.Result{
		{Stdout: []byte(describePayload)},
		{Stdout: []byte(`{"StartInstances":[]}`)},
	}}
	a := adapter.NewAWSWithRunner(awscli.Profile, []string{"us-east-1"}, fake)

	plan, err := a.Start(confirmedOptions())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if plan.ID != "plan-abc123" || plan.Operation != adapter.StartOp {
		t.Errorf("plan = %+v; want id plan-abc123 and operation %q", plan, adapter.StartOp)
	}
	if len(fake.calls) != 2 {
		t.Fatalf("runner calls = %d, want 2 (describe then start)", len(fake.calls))
	}
	wantInvocation(t, fake.calls[0], describeInvocation())
	wantStart, err := awscli.StartArgv("us-east-1", cliInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	wantInvocation(t, fake.calls[1], wantStart)
}

// TestLifecycleStopBillsThroughRunner mirrors the start acceptance for the
// stop verb and pins the exact stop-instances argv.
func TestLifecycleStopBillsThroughRunner(t *testing.T) {
	fake := &fakeRunner{results: []runner.Result{
		{Stdout: []byte(describePayload)},
		{Stdout: []byte(`{"StopInstances":[]}`)},
	}}
	a := adapter.NewAWSWithRunner(awscli.Profile, []string{"us-east-1"}, fake)

	plan, err := a.Stop(confirmedOptions())
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if plan.ID != "plan-abc123" || plan.Operation != adapter.StopOp {
		t.Errorf("plan = %+v; want id plan-abc123 and operation %q", plan, adapter.StopOp)
	}
	if len(fake.calls) != 2 {
		t.Fatalf("runner calls = %d, want 2 (describe then stop)", len(fake.calls))
	}
	wantInvocation(t, fake.calls[0], describeInvocation())
	wantStop, err := awscli.StopArgv("us-east-1", cliInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	wantInvocation(t, fake.calls[1], wantStop)
}

// TestLifecyclePlanGateIntact proves the two-step gate runs before any argv is
// built: a missing plan id or a missing --yes is refused with the shared
// stable code and the injected runner records zero calls. Removing the gate
// makes this test go RED.
func TestLifecyclePlanGateIntact(t *testing.T) {
	cases := []struct {
		name string
		opt  adapter.Options
		code string
	}{
		{"no plan id", cliOptions(), adapter.PlanIDRequiredCode},
		{"no confirmation", func() adapter.Options { o := cliOptions(); o.PlanID = "plan-abc123"; return o }(), adapter.ConfirmationRequiredCode},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeRunner{results: []runner.Result{{Stdout: []byte(describePayload)}}}
			a := adapter.NewAWSWithRunner(awscli.Profile, []string{"us-east-1"}, fake)
			for _, op := range []struct {
				name string
				call func(adapter.Options) (adapter.Plan, error)
			}{
				{"start", a.Start}, {"stop", a.Stop},
			} {
				plan, err := op.call(tc.opt)
				if err == nil {
					t.Fatalf("%s without the gate was accepted: %+v", op.name, plan)
				}
				var refusal adapter.Refusal
				if !errors.As(err, &refusal) || refusal.Code != tc.code {
					t.Errorf("%s error = %v, want stable refusal %q", op.name, err, tc.code)
				}
			}
			if len(fake.calls) != 0 {
				t.Errorf("runner calls = %d, want 0 before the gate; argv %v", len(fake.calls), fake.calls)
			}
		})
	}
}

// TestLifecyclePermissionDeniedIsStableAndWritesNothing proves a provider
// policy refusal becomes the stable provider_permission_denied code, carries
// the provider's own code and message (JMS-118, R64.1 -- before that change
// this refusal carried neither), and returns no successful plan. applyPlan writes the card
// only after a.Start/a.Stop succeed (internal/cmd/start.go:278-308), so this
// refusal leaves the card byte-identical. Removing the classification makes
// this test go RED.
func TestLifecyclePermissionDeniedIsStableAndWritesNothing(t *testing.T) {
	denied := runner.Result{RC: 255, Stderr: []byte(
		"An error occurred (UnauthorizedOperation) when calling the StartInstances operation: secret-account-text")}
	fake := &fakeRunner{results: []runner.Result{{Stdout: []byte(describePayload)}, denied}}
	a := adapter.NewAWSWithRunner(awscli.Profile, []string{"us-east-1"}, fake)

	plan, err := a.Start(confirmedOptions())
	if err == nil {
		t.Fatal("a denied start was accepted")
	}
	if awscli.CodePermission != "provider_permission_denied" {
		t.Fatalf("awscli.CodePermission = %q; the stable contract string changed", awscli.CodePermission)
	}
	var refusal adapter.Refusal
	if !errors.As(err, &refusal) {
		t.Fatalf("error = %v (%T), want an adapter.Refusal", err, err)
	}
	if refusal.Code != awscli.CodePermission {
		t.Errorf("refusal code = %q, want the stable %q", refusal.Code, awscli.CodePermission)
	}
	// R64.1: the provider's cause is carried. A credential-shaped message is
	// still dropped (TestRefusalDropsASecretShapedProviderMessage).
	if refusal.ProviderCode != "UnauthorizedOperation" {
		t.Errorf("ProviderCode = %q, want the provider's own code", refusal.ProviderCode)
	}
	if refusal.ProviderMessage != "secret-account-text" {
		t.Errorf("ProviderMessage = %q, want the provider's own sentence", refusal.ProviderMessage)
	}
	if !strings.Contains(refusal.Message, "UnauthorizedOperation") {
		t.Errorf("Message = %q, want the provider's code in the sentence", refusal.Message)
	}
	if plan.ID != "" || plan.Operation != "" {
		t.Errorf("a refusal returned a usable plan: %+v", plan)
	}
	if len(fake.calls) != 2 {
		t.Fatalf("runner calls = %d, want 2 with no retry after denial", len(fake.calls))
	}
}

// TestLifecycleDenialsCarryStableCodes table-proves the additive refusal codes
// for every classified failure. Each one returns no plan, so the caller never
// reaches its single write.
func TestLifecycleDenialsCarryStableCodes(t *testing.T) {
	cases := []struct {
		name    string
		results []runner.Result
		errs    []error
		want    string
	}{
		{"generic rc", []runner.Result{{Stdout: []byte(describePayload)}, {RC: 255, Stderr: []byte("boom")}}, nil, awscli.CodeGeneric},
		{"not found", []runner.Result{{Stdout: []byte(describePayload)}, {RC: 255, Stderr: []byte("InvalidInstanceID.NotFound")}}, nil, awscli.CodeNotFound},
		{"timeout", []runner.Result{{Stdout: []byte(describePayload)}}, []error{nil, context.DeadlineExceeded}, awscli.CodeTimeout},
		{"spawn failed", []runner.Result{{Stdout: []byte(describePayload)}}, []error{nil, errors.New(`exec: "aws": executable file not found in $PATH`)}, awscli.CodeSpawnFailed},
		{"bad describe json", []runner.Result{{Stdout: []byte("not json")}}, nil, awscli.CodeBadJSON},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeRunner{results: tc.results, errs: tc.errs}
			a := adapter.NewAWSWithRunner(awscli.Profile, []string{"us-east-1"}, fake)
			plan, err := a.Start(confirmedOptions())
			if err == nil {
				t.Fatal("a classified denial was accepted")
			}
			var refusal adapter.Refusal
			if !errors.As(err, &refusal) || refusal.Code != tc.want {
				t.Errorf("error = %v, want stable refusal %q", err, tc.want)
			}
			if plan.ID != "" {
				t.Errorf("denial returned plan id %q", plan.ID)
			}
		})
	}
}

// TestLifecycleRefusesUnsafeTargets covers the guards that run before a billed
// argv exists: an invalid profile name, no region, and a describe that lists
// more than one instance. Each is a stable refusal with no billed call.
func TestLifecycleRefusesUnsafeTargets(t *testing.T) {
	cases := []struct {
		name    string
		account string
		regions []string
		results []runner.Result
		want    string
	}{
		{"invalid profile name", "other profile", []string{"us-east-1"}, nil, adapter.ProfileNameInvalidCode},
		{"no region", awscli.Profile, nil, nil, adapter.RegionRequiredCode},
		{"ambiguous", awscli.Profile, []string{"us-east-1"}, []runner.Result{{Stdout: []byte(twoInstancesPayload)}}, adapter.LifecycleAmbiguousCode},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeRunner{results: tc.results}
			a := adapter.NewAWSWithRunner(tc.account, tc.regions, fake)
			opt := confirmedOptions()
			opt.Regions = tc.regions
			_, err := a.Start(opt)
			var refusal adapter.Refusal
			if !errors.As(err, &refusal) || refusal.Code != tc.want {
				t.Errorf("error = %v, want stable refusal %q", err, tc.want)
			}
			if len(fake.calls) > 1 {
				t.Errorf("runner calls = %d; a refused target must not reach the billed call", len(fake.calls))
			}
		})
	}
}

// twoInstancesPayload is describe output for two running instances; a billed
// action must refuse rather than guess which one to start.
const twoInstancesPayload = `{
  "Reservations": [{"Instances": [
    {"InstanceId": "i-0123456789abcdef0", "State": {"Name": "running"}},
    {"InstanceId": "i-fedcba9876543210f", "State": {"Name": "running"}}
  ]}]
}`

// TestLifecycleLiveSmokeGateMarker pins the owner-authorized live-smoke gate.
// The gate is deliberately not run by any automated test: every test above
// injects a fake runner and no live permission result is claimed.
func TestLifecycleLiveSmokeGateMarker(t *testing.T) {
	gate := adapter.LiveSmokeGate
	if !strings.Contains(gate, "LIVE-SMOKE") || !strings.Contains(gate, "OWNER") {
		t.Errorf("LiveSmokeGate = %q; want a named, owner-authorized gate marker", gate)
	}
}

// TestLifecycleUsesConfiguredProfile is the JMS-68 acceptance for the billed
// path: a store that configures `kevin` describes and bills `--profile kevin`,
// not the old fixed `default`. Both calls go through the shared awscli builder,
// so the profile in the describe argv and in the billed argv is the same one.
func TestLifecycleUsesConfiguredProfile(t *testing.T) {
	fake := &fakeRunner{results: []runner.Result{
		{Stdout: []byte(describePayload)},
		{Stdout: []byte(`{"StartInstances":[]}`)},
	}}
	a := adapter.NewAWSWithRunner("kevin", []string{"us-east-1"}, fake)

	if _, err := a.Start(confirmedOptions()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if len(fake.calls) != 2 {
		t.Fatalf("runner calls = %d, want 2 (describe then start)", len(fake.calls))
	}
	wantInvocation(t, fake.calls[0], awscli.ListArgvWithProfile("kevin", "us-east-1"))
	wantStart, err := awscli.StartArgvWithProfile("kevin", "us-east-1", cliInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fake.calls[1].Args, wantStart[1:]) {
		t.Errorf("billed argv = %q; want %q", fake.calls[1].Args, wantStart)
	}
	if fake.calls[1].Args[1] != "kevin" {
		t.Errorf("billed --profile = %q; want the configured profile %q", fake.calls[1].Args[1], "kevin")
	}
}

// --- JMS-75: a billed start/stop targets the card's own observed.provider_id. ---

const (
	// cardInstanceID is a valid EC2-shaped id standing in for the card's
	// observed.provider_id. regionOnlyInstanceID is the different instance a
	// cardless list would find in the same region.
	cardInstanceID       = "i-aaaabbbbccccdddd"
	regionOnlyInstanceID = "i-1111222233334444"
)

// describePayloadFor renders a one-instance describe-instances response for
// id. The state is running: a describe names the instance, it does not decide
// which machine a billed call acts on.
func describePayloadFor(id string) []byte {
	return []byte(`{"Reservations":[{"Instances":[{"InstanceId":"` + id +
		`","InstanceType":"t3.micro","State":{"Name":"running"}}]}]}`)
}

// cardTargetRunner is the JMS-75 trap: a cardless list describe answers with
// the region's only (wrong) instance, while a describe of the card's id
// answers with that id. Building the old list argv therefore targets the
// wrong machine and fails the argv assertions below.
type cardTargetRunner struct {
	calls []runner.Invocation
}

func (r *cardTargetRunner) Run(_ context.Context, inv runner.Invocation) (runner.Result, error) {
	r.calls = append(r.calls, inv)
	joined := strings.Join(inv.Args, " ")
	switch {
	case strings.Contains(joined, "start-instances"), strings.Contains(joined, "stop-instances"):
		return runner.Result{Stdout: []byte(`{"StartInstances":[]}`)}, nil
	case strings.Contains(joined, "--instance-ids"):
		return runner.Result{Stdout: describePayloadFor(cardInstanceID)}, nil
	default:
		return runner.Result{Stdout: describePayloadFor(regionOnlyInstanceID)}, nil
	}
}

// assertNoListArgv fails if any call built the cardless describe-instances
// list — the shortcut JMS-75 removes from the billed path.
func assertNoListArgv(t *testing.T, calls []runner.Invocation) {
	t.Helper()
	for _, inv := range calls {
		joined := strings.Join(inv.Args, " ")
		if strings.Contains(joined, "describe-instances") && !strings.Contains(joined, "--instance-ids") {
			t.Fatalf("a cardless list argv was built: %q", joined)
		}
	}
}

func isBilledArgv(inv runner.Invocation) bool {
	for _, arg := range inv.Args {
		if arg == "start-instances" || arg == "stop-instances" {
			return true
		}
	}
	return false
}

// TestLifecycleTargetsCardInstance is case A at the adapter seam: with the
// card's id in Options, both the describe and the billed argv name it even
// though a list would have found a different instance in the same region.
func TestLifecycleTargetsCardInstance(t *testing.T) {
	for _, tc := range []struct {
		name   string
		call   func(*adapter.AWS, adapter.Options) (adapter.Plan, error)
		billed func(string, string, string) ([]string, error)
	}{
		{"start", func(a *adapter.AWS, o adapter.Options) (adapter.Plan, error) { return a.Start(o) }, awscli.StartArgvWithProfile},
		{"stop", func(a *adapter.AWS, o adapter.Options) (adapter.Plan, error) { return a.Stop(o) }, awscli.StopArgvWithProfile},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &cardTargetRunner{}
			a := adapter.NewAWSWithRunner(awscli.Profile, []string{"us-east-1"}, fake)
			opt := confirmedOptions()
			opt.InstanceID = cardInstanceID

			plan, err := tc.call(a, opt)
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if plan.ID != "plan-abc123" {
				t.Fatalf("plan id = %q; want the gated id", plan.ID)
			}
			if len(fake.calls) != 2 {
				t.Fatalf("runner calls = %d, want 2 (describe then %s)", len(fake.calls), tc.name)
			}
			wantDescribe, err := awscli.DescribeArgvWithProfile(awscli.Profile, "us-east-1", cardInstanceID)
			if err != nil {
				t.Fatal(err)
			}
			wantInvocation(t, fake.calls[0], wantDescribe)
			assertNoListArgv(t, fake.calls)
			wantBilled, err := tc.billed(awscli.Profile, "us-east-1", cardInstanceID)
			if err != nil {
				t.Fatal(err)
			}
			wantInvocation(t, fake.calls[1], wantBilled)
			for _, inv := range fake.calls {
				for _, arg := range inv.Args {
					if arg == regionOnlyInstanceID {
						t.Fatalf("the region's only instance reached an argv: %q", inv.Args)
					}
				}
				if isBilledArgv(inv) && !strings.Contains(strings.Join(inv.Args, " "), cardInstanceID) {
					t.Fatalf("billed argv did not name the card's instance: %q", inv.Args)
				}
			}
		})
	}
}

// TestLifecycleRefusesBadCardInstanceBeforeBilling is cases C and D: a
// malformed id and a describe miss both refuse with a stable code before any
// billed argv exists. An empty id is the documented legacy read, covered by
// TestLifecycleRefusesUnsafeTargets, and is not refused here.
func TestLifecycleRefusesBadCardInstanceBeforeBilling(t *testing.T) {
	cases := []struct {
		name    string
		id      string
		results []runner.Result
		want    string
		calls   int
	}{
		{"malformed id", "web-1", nil, adapter.InvalidInstanceIDCode, 0},
		{"not found", cardInstanceID, []runner.Result{{Stdout: []byte(`{"Reservations":[]}`)}}, awscli.CodeNotFound, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeRunner{results: tc.results}
			a := adapter.NewAWSWithRunner(awscli.Profile, []string{"us-east-1"}, fake)
			opt := confirmedOptions()
			opt.InstanceID = tc.id
			plan, err := a.Start(opt)
			var refusal adapter.Refusal
			if !errors.As(err, &refusal) || refusal.Code != tc.want {
				t.Fatalf("error = %v (%T), want stable refusal %q", err, err, tc.want)
			}
			if plan.ID != "" || plan.Operation != "" {
				t.Fatalf("a refusal returned a usable plan: %+v", plan)
			}
			if len(fake.calls) != tc.calls {
				t.Fatalf("runner calls = %d, want %d and no billed call", len(fake.calls), tc.calls)
			}
			for _, inv := range fake.calls {
				if isBilledArgv(inv) {
					t.Fatalf("a refusal reached the billed call: %q", inv.Args)
				}
			}
		})
	}
}

// TestLifecycleLegacyAmbiguousStillRefused pins the cardless fallback: with
// no id in Options, a region listing several instances is still refused
// instead of being narrowed to the first one. JMS-75.
func TestLifecycleLegacyAmbiguousStillRefused(t *testing.T) {
	fake := &fakeRunner{results: []runner.Result{{Stdout: []byte(twoInstancesPayload)}}}
	a := adapter.NewAWSWithRunner(awscli.Profile, []string{"us-east-1"}, fake)
	_, err := a.Start(confirmedOptions()) // no InstanceID: the legacy call
	var refusal adapter.Refusal
	if !errors.As(err, &refusal) || refusal.Code != adapter.LifecycleAmbiguousCode {
		t.Fatalf("error = %v, want the stable %q", err, adapter.LifecycleAmbiguousCode)
	}
	if len(fake.calls) != 1 || isBilledArgv(fake.calls[0]) {
		t.Fatalf("runner calls = %v; want one describe and no billed call", fake.calls)
	}
}
