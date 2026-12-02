// File aws_destroy_test.go: the exact-argv and refusal proofs for the real
// terminate-instances path. Every case injects a fake runner: no case starts
// a process, reaches AWS or writes a card.
package adapter_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

// fakeDestroyRunner records every invocation and returns a canned outcome.
type fakeDestroyRunner struct {
	calls []runner.Invocation
	res   runner.Result
	err   error
}

func (r *fakeDestroyRunner) Run(_ context.Context, inv runner.Invocation) (runner.Result, error) {
	r.calls = append(r.calls, inv)
	return r.res, r.err
}

func destroyOptions(id, reason string) adapter.Options {
	return adapter.Options{
		Account: "default", Regions: []string{"us-east-1"},
		How: "aws ec2 describe-instances", PlanID: "plan-1", Yes: true,
		InstanceID: id, Reason: reason,
	}
}

func successDestroyRunner() *fakeDestroyRunner {
	return &fakeDestroyRunner{res: runner.Result{
		RC:     0,
		Stdout: []byte(`{"TerminatingInstances":[{"InstanceId":"i-0123456789abcdef0","CurrentState":{"Code":32,"Name":"shutting-down"}}]}`),
	}}
}

func destroyRefusalCode(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		t.Fatal("expected a refusal, got nil")
	}
	refusal, ok := err.(adapter.Refusal)
	if !ok {
		t.Fatalf("error %T = %v; want adapter.Refusal", err, err)
	}
	return refusal.Code
}

// TestDestroyArgvAndDryRun pins the exact argv, the fixed timeout and the one
// success proposal. The nil-Runner half proves a plan is returned without a
// billed call.
func TestDestroyArgvAndDryRun(t *testing.T) {
	dry := adapter.NewAWS("default", []string{"us-east-1"})
	plan, err := dry.Destroy(destroyOptions("i-0123456789abcdef0", "retired"))
	if err != nil {
		t.Fatalf("dry-run Destroy: %v", err)
	}
	if plan.ID != "plan-1" || plan.Operation != adapter.DestroyOp {
		t.Fatalf("dry-run plan = %+v; want id plan-1 and operation destroy", plan)
	}
	if len(plan.Proposals) != 0 {
		t.Fatalf("dry-run plan proposed %d changes; want none", len(plan.Proposals))
	}

	r := successDestroyRunner()
	a := adapter.NewAWSWithRunner("default", []string{"us-east-1"}, r)
	plan, err = a.Destroy(destroyOptions("i-0123456789abcdef0", "owner retired the machine"))
	if err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	if len(r.calls) != 1 {
		t.Fatalf("runner calls = %d; want exactly 1", len(r.calls))
	}
	inv := r.calls[0]
	if inv.Program != "aws" {
		t.Errorf("Program = %q; want the fixed literal aws", inv.Program)
	}
	wantArgs := []string{"--profile", "default", "--region", "us-east-1", "ec2", "terminate-instances", "--instance-ids", "i-0123456789abcdef0", "--output", "json"}
	if !reflect.DeepEqual(inv.Args, wantArgs) {
		t.Errorf("Args = %q; want %q", inv.Args, wantArgs)
	}
	if inv.Timeout != 60*time.Second {
		t.Errorf("Timeout = %s; want 60s", inv.Timeout)
	}
	if inv.Stdin != nil {
		t.Errorf("Stdin = %T; want nil (no stdin)", inv.Stdin)
	}
	if plan.ID != "plan-1" || plan.Operation != adapter.DestroyOp {
		t.Errorf("applied plan = %+v; want id plan-1 and operation destroy", plan)
	}
	if len(plan.Proposals) != 1 {
		t.Fatalf("applied proposals = %d; want exactly 1", len(plan.Proposals))
	}
	change := plan.Proposals[0].Change
	if change.Field != "observed.state" || change.To != "destroyed" || change.How != "owner retired the machine" {
		t.Errorf("proposal = %+v; want observed.state -> destroyed with the reason", change)
	}
}

// TestDestroyDefaultReason proves the adapter supplies a fixed reason when
// the caller leaves it empty; the plan id does not depend on the reason.
func TestDestroyDefaultReason(t *testing.T) {
	r := successDestroyRunner()
	a := adapter.NewAWSWithRunner("default", []string{"us-east-1"}, r)
	plan, err := a.Destroy(destroyOptions("i-0123456789abcdef0", ""))
	if err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	if len(plan.Proposals) != 1 || plan.Proposals[0].How != "destroyed" {
		t.Fatalf("default proposal = %+v; want How=destroyed", plan.Proposals)
	}
}

// TestDestroyRefusalsAreStable pins every classified provider outcome to a
// stable refusal and proves the adapter returns a zero plan (no write).
func TestDestroyRefusalsAreStable(t *testing.T) {
	cases := []struct {
		name string
		r    *fakeDestroyRunner
		want string
	}{
		{"permission", &fakeDestroyRunner{res: runner.Result{RC: 1, Stderr: []byte("UnauthorizedOperation: not allowed")}}, "provider_permission_denied"},
		{"timeout", &fakeDestroyRunner{err: context.DeadlineExceeded}, "aws_timeout"},
		{"spawn failed", &fakeDestroyRunner{err: errors.New("aws: executable file not found")}, "aws_spawn_failed"},
		{"bad json", &fakeDestroyRunner{res: runner.Result{RC: 0, Stdout: []byte("not json")}}, "bad_json"},
		{"generic", &fakeDestroyRunner{res: runner.Result{RC: 1, Stderr: []byte("boom")}}, "aws_failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := adapter.NewAWSWithRunner("default", []string{"us-east-1"}, tc.r)
			plan, err := a.Destroy(destroyOptions("i-0123456789abcdef0", "retired"))
			if got := destroyRefusalCode(t, err); got != tc.want {
				t.Errorf("refusal code = %q; want %q", got, tc.want)
			}
			if plan.ID != "" || plan.Operation != "" || len(plan.Proposals) != 0 {
				t.Errorf("refused plan = %+v; want a zero plan", plan)
			}
			if len(tc.r.calls) != 1 {
				t.Errorf("runner calls = %d; want 1 (the refused attempt)", len(tc.r.calls))
			}
		})
	}
}

// TestDestroyGateAndProviderID prove that no argv is built and no process is
// run when the two-step gate or the exact provider id is missing.
func TestDestroyGateAndProviderID(t *testing.T) {
	cases := []struct {
		name string
		opt  adapter.Options
		want string
	}{
		{"missing provider id", func() adapter.Options { o := destroyOptions("", "retired"); return o }(), adapter.ProviderIDRequiredCode},
		{"missing plan id", func() adapter.Options { o := destroyOptions("i-0123456789abcdef0", "retired"); o.PlanID = ""; return o }(), adapter.PlanIDRequiredCode},
		{"missing confirmation", func() adapter.Options { o := destroyOptions("i-0123456789abcdef0", "retired"); o.Yes = false; return o }(), adapter.ConfirmationRequiredCode},
		{"no region", func() adapter.Options {
			o := destroyOptions("i-0123456789abcdef0", "retired")
			o.Regions = nil
			return o
		}(), adapter.RegionRequiredCode},
		{"two regions", func() adapter.Options {
			o := destroyOptions("i-0123456789abcdef0", "retired")
			o.Regions = []string{"us-east-1", "us-west-2"}
			return o
		}(), adapter.RegionAmbiguousCode},
		{"provider id is not an EC2 id", func() adapter.Options { o := destroyOptions("web-1", "retired"); return o }(), adapter.InvalidInstanceIDCode},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := successDestroyRunner()
			a := adapter.NewAWSWithRunner("default", []string{"us-east-1"}, r)
			plan, err := a.Destroy(tc.opt)
			if got := destroyRefusalCode(t, err); got != tc.want {
				t.Errorf("refusal code = %q; want %q", got, tc.want)
			}
			if plan.ID != "" {
				t.Errorf("refused plan id = %q; want empty", plan.ID)
			}
			if len(r.calls) != 0 {
				t.Errorf("runner calls = %d; want 0 (no process spawned)", len(r.calls))
			}
		})
	}
}

// TestDestroyStableCodes pins the two additive code strings so a future
// rename fails here rather than silently breaking an owner or viewer.
func TestDestroyStableCodes(t *testing.T) {
	if adapter.ProviderIDRequiredCode != "provider_id_required" {
		t.Errorf("ProviderIDRequiredCode = %q", adapter.ProviderIDRequiredCode)
	}
	if adapter.ReasonRequiredCode != "reason_required" {
		t.Errorf("ReasonRequiredCode = %q", adapter.ReasonRequiredCode)
	}
	if adapter.RegionAmbiguousCode != "aws_region_ambiguous" {
		t.Errorf("RegionAmbiguousCode = %q", adapter.RegionAmbiguousCode)
	}
}

// TestDigitalOceanDestroyNotImplemented proves the widened interface is
// satisfied without a second, silent terminate path on another provider.
func TestDigitalOceanDestroyNotImplemented(t *testing.T) {
	do := adapter.NewDigitalOcean("dev-context", []string{"ams3"})
	plan, err := do.Destroy(destroyOptions("i-0123456789abcdef0", "retired"))
	if got := destroyRefusalCode(t, err); got != "not_implemented" {
		t.Errorf("refusal code = %q; want not_implemented", got)
	}
	if plan.ID != "" || len(plan.Proposals) != 0 {
		t.Errorf("digitalocean destroy returned a plan: %+v", plan)
	}
}

// TestDestroyUsesConfiguredProfile is the JMS-68 destroy acceptance: the
// terminate argv names the profile the adapter was built with, so a store
// that configures `kevin` terminates under `kevin`, not the old fixed
// `default`.
func TestDestroyUsesConfiguredProfile(t *testing.T) {
	r := successDestroyRunner()
	a := adapter.NewAWSWithRunner("kevin", []string{"us-east-1"}, r)
	opt := destroyOptions("i-0123456789abcdef0", "retired")

	if _, err := a.Destroy(opt); err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	if len(r.calls) != 1 {
		t.Fatalf("runner calls = %d; want exactly one terminate", len(r.calls))
	}
	wantArgs := []string{"--profile", "kevin", "--region", "us-east-1",
		"ec2", "terminate-instances", "--instance-ids", "i-0123456789abcdef0", "--output", "json"}
	if !reflect.DeepEqual(r.calls[0].Args, wantArgs) {
		t.Errorf("args = %q; want the configured profile %q", r.calls[0].Args, wantArgs)
	}
}
