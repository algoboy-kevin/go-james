// File destroy_test.go: the A9 gate, exact argv, refusal/no-write and single
// write proofs for the destroy verb. Every case injects a fake runner and
// fake store/sink: no process, no AWS, no ~/.james.
package cmd

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/propose"
	"github.com/algoboy-kevin/go-james/internal/runner"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// Destroy satisfies the widened Adapter interface for the recording fake in
// plan_test.go. That file is not a write root of this card, so the helper
// method lives here instead of editing it.
func (a *testAdapter) Destroy(opt adapter.Options) (adapter.Plan, error) {
	return a.plan(adapter.DestroyOp, opt)
}

// destroyCmdAdapter routes Observe/Propose to canned facts and routes the
// billed Destroy to a real *AWS with an injected fake runner, so the exact
// terminate argv can be asserted through the command front door.
type destroyCmdAdapter struct {
	*adapter.AWS
	facts        map[string]string
	destroyCalls int
	lastOpt      adapter.Options
}

var _ adapter.Adapter = (*destroyCmdAdapter)(nil)

func (a *destroyCmdAdapter) Observe(opt adapter.Options) (adapter.Observation, error) {
	if err := adapter.Validate(adapter.ObserveOp, opt); err != nil {
		return adapter.Observation{}, err
	}
	facts := make(map[string]string, len(a.facts))
	for field, value := range a.facts {
		facts[field] = value
	}
	return adapter.Observation{Facts: facts, How: opt.How}, nil
}

func (a *destroyCmdAdapter) Propose(opt adapter.Options) ([]adapter.Proposal, error) {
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

func (a *destroyCmdAdapter) Destroy(opt adapter.Options) (adapter.Plan, error) {
	a.destroyCalls++
	a.lastOpt = opt
	return a.AWS.Destroy(opt)
}

type destroyRunner struct {
	calls []runner.Invocation
	res   runner.Result
	err   error
}

func (r *destroyRunner) Run(_ context.Context, inv runner.Invocation) (runner.Result, error) {
	r.calls = append(r.calls, inv)
	if r.err != nil {
		return r.res, r.err
	}
	return r.res, nil
}

func okDestroyRunner() *destroyRunner {
	return &destroyRunner{res: runner.Result{
		RC:     0,
		Stdout: []byte(`{"TerminatingInstances":[{"InstanceId":"i-0123456789abcdef0"}]}`),
	}}
}

func destroyDepsFor(fx fixture, sink writeSink, a *destroyCmdAdapter) ActionDeps {
	return ActionDeps{
		Store: fx.store, Sink: sink,
		NewAdapter: func(name, account string, regions []string) (adapter.Adapter, error) { return a, nil },
		At:         "2026-12-02T12:00:00Z",
	}
}

func assertDestroyRefused(t *testing.T, err error, code string, sink *recordingSink, fx fixture, before []byte) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected refusal %q, got nil", code)
	}
	var refusal *actionRefusal
	if !errors.As(err, &refusal) {
		t.Fatalf("error %T = %v; want the shared refusal shape", err, err)
	}
	if refusal.refusal.Code != code {
		t.Fatalf("refusal code = %q; want %q", refusal.refusal.Code, code)
	}
	if len(sink.Calls) != 0 {
		t.Fatalf("refusal wrote %d time(s); want 0", len(sink.Calls))
	}
	after, readErr := fx.store.Read(fx.name)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("refusal changed the card bytes")
	}
}

// TestDestroyPlanGateAndSingleWrite mirrors TestPlanRequiresYesAndId for the
// destructive verb: no write without both gates, one write with the exact id
// and a reason, and a terminal card with a kept change log.
func TestDestroyPlanGateAndSingleWrite(t *testing.T) {
	fx := destroyFixture(t)
	before, err := fx.store.Read(fx.name)
	if err != nil {
		t.Fatal(err)
	}
	r := okDestroyRunner()
	a := &destroyCmdAdapter{AWS: adapter.NewAWSWithRunner("default", []string{"us-east-1"}, r), facts: testFacts()}
	sink := &recordingSink{}
	deps := destroyDepsFor(fx, sink, a)
	args := baseArgs(fx.name)

	out, err := runCommand(newDestroyVerbWith(deps), args...)
	if err != nil {
		t.Fatalf("plan step: %v", err)
	}
	id := planIDFrom(t, out)
	if !strings.Contains(out, "0 files written") {
		t.Fatalf("plan step did not report zero writes: %q", out)
	}
	if len(sink.Calls) != 0 || a.destroyCalls != 0 || len(r.calls) != 0 {
		t.Fatalf("plan step: writes=%d destroyCalls=%d runnerCalls=%d; want 0,0,0", len(sink.Calls), a.destroyCalls, len(r.calls))
	}

	_, err = runCommand(newDestroyVerbWith(deps), append(args, "--plan", id)...)
	assertDestroyRefused(t, err, adapter.ConfirmationRequiredCode, sink, fx, before)
	_, err = runCommand(newDestroyVerbWith(deps), append(args, "--yes")...)
	assertDestroyRefused(t, err, "plan_required", sink, fx, before)
	_, err = runCommand(newDestroyVerbWith(deps), append(args, "--yes", "--plan", strings.Repeat("0", 64))...)
	assertDestroyRefused(t, err, "stale_plan", sink, fx, before)
	_, err = runCommand(newDestroyVerbWith(deps), append(args, "--yes", "--plan", id)...)
	assertDestroyRefused(t, err, adapter.ReasonRequiredCode, sink, fx, before)
	if a.destroyCalls != 0 || len(r.calls) != 0 {
		t.Fatalf("refusals billed destroy %d time(s) and ran %d process(es); want 0,0", a.destroyCalls, len(r.calls))
	}

	out, err = runCommand(newDestroyVerbWith(deps), append(args, "--yes", "--plan", id, "--reason", "owner retired the machine")...)
	if err != nil {
		t.Fatalf("apply with exact plan: %v", err)
	}
	if len(sink.Calls) != 1 || a.destroyCalls != 1 || len(r.calls) != 1 {
		t.Fatalf("apply: writes=%d destroyCalls=%d runnerCalls=%d; want 1,1,1", len(sink.Calls), a.destroyCalls, len(r.calls))
	}
	if sink.Calls[0].Name != fx.name {
		t.Errorf("wrote %q; want %q", sink.Calls[0].Name, fx.name)
	}
	if !strings.Contains(out, "1 write") {
		t.Errorf("apply output does not report one write: %q", out)
	}

	var card model.Card
	body, findings := yamlio.Decode(fx.name, sink.Calls[0].Data, &card)
	if len(findings) != 0 {
		t.Fatalf("applied card does not decode: %v", findings)
	}
	if card.Observed.State != "destroyed" {
		t.Errorf("state = %q; want destroyed", card.Observed.State)
	}
	bodyText := string(body)
	for _, want := range []string{
		"Reason: owner retired the machine",
		"DestroyedAt: 2026-12-02T12:00:00Z",
		"DestroyedBy: owner retired the machine",
	} {
		if !strings.Contains(bodyText, want) {
			t.Errorf("card body lacks %q: %q", want, bodyText)
		}
	}
	if len(card.ChangeLog) != len(fx.card.ChangeLog)+1 {
		t.Fatalf("change log has %d entries; want %d", len(card.ChangeLog), len(fx.card.ChangeLog)+1)
	}
	if card.ChangeLog[0] != fx.card.ChangeLog[0] {
		t.Error("the original change-log entry was rewritten")
	}
	last := card.ChangeLog[len(card.ChangeLog)-1]
	if last.At != "2026-12-02T12:00:00Z" || last.Field != "observed.state" {
		t.Errorf("new change entry = %+v; want observed.state at the injected stamp", last)
	}
}

// TestDestroyPlanDefaultsHowAndApplyRecordsIt is JMS-74's destroy half: an
// aws card planned with no --how takes the describe the plan performs, and the
// applied change-log entry carries that source instead of an empty one (an
// observe entry with no how would make the written card invalid).
func TestDestroyPlanDefaultsHowAndApplyRecordsIt(t *testing.T) {
	fx := destroyFixture(t)
	fx.card.Adapter = "aws"
	writeCardFile(t, filepath.Join(fx.root, filepath.FromSlash(fx.name)), fx.card, "owner note\n")

	r := okDestroyRunner()
	a := &destroyCmdAdapter{AWS: adapter.NewAWSWithRunner("default", []string{"us-east-1"}, r), facts: testFacts()}
	sink := &recordingSink{}
	deps := destroyDepsFor(fx, sink, a)
	args := []string{fx.name, "--account", "dev-profile", "--region", "test-region-1"} // no --how

	out, err := runCommand(newDestroyVerbWith(deps), args...)
	if err != nil {
		t.Fatalf("plan step without --how: %v", err)
	}
	id := planIDFrom(t, out)

	if _, err := runCommand(newDestroyVerbWith(deps), append(args, "--yes", "--plan", id, "--reason", "owner retired the machine")...); err != nil {
		t.Fatalf("apply with the exact plan: %v", err)
	}
	if len(sink.Calls) != 1 {
		t.Fatalf("writes = %d; want 1", len(sink.Calls))
	}
	var card model.Card
	if _, findings := yamlio.Decode(fx.name, sink.Calls[0].Data, &card); len(findings) != 0 {
		t.Fatalf("applied card does not decode: %v", findings)
	}
	last := card.ChangeLog[len(card.ChangeLog)-1]
	if !strings.HasPrefix(last.How, "ec2:DescribeInstances") {
		t.Fatalf("change-log how = %q; want the describe the plan performed", last.How)
	}
}

// TestDestroyExactArgvAndProviderID proves the card's provider id, and only
// that id, reaches the one terminate-instances argv through the seam.
func TestDestroyExactArgvAndProviderID(t *testing.T) {
	fx := destroyFixture(t)
	r := okDestroyRunner()
	a := &destroyCmdAdapter{AWS: adapter.NewAWSWithRunner("default", []string{"us-east-1"}, r), facts: testFacts()}
	sink := &recordingSink{}
	deps := destroyDepsFor(fx, sink, a)
	args := baseArgs(fx.name)

	out, err := runCommand(newDestroyVerbWith(deps), args...)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	id := planIDFrom(t, out)
	if _, err := runCommand(newDestroyVerbWith(deps), append(args, "--yes", "--plan", id, "--reason", "retired")...); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if len(r.calls) != 1 {
		t.Fatalf("runner calls = %d; want 1", len(r.calls))
	}
	inv := r.calls[0]
	if inv.Program != "aws" {
		t.Errorf("Program = %q; want aws", inv.Program)
	}
	wantArgs := []string{"--profile", "default", "--region", "test-region-1", "ec2", "terminate-instances", "--instance-ids", "i-0123456789abcdef0", "--output", "json"}
	if !reflect.DeepEqual(inv.Args, wantArgs) {
		t.Errorf("Args = %q; want %q", inv.Args, wantArgs)
	}
	if inv.Timeout != 60*time.Second || inv.Stdin != nil {
		t.Errorf("Invocation = timeout %s, stdin %T; want 60s and nil", inv.Timeout, inv.Stdin)
	}
	if a.lastOpt.InstanceID != "i-0123456789abcdef0" {
		t.Errorf("InstanceID = %q; want the card's provider id", a.lastOpt.InstanceID)
	}
	if a.lastOpt.Reason != "retired" || a.lastOpt.PlanID != id || !a.lastOpt.Yes {
		t.Errorf("confirmed options = %+v; want the exact plan id, reason and --yes", a.lastOpt)
	}
}

// TestDestroyProviderRefusalsNoWrite pins every classified provider outcome
// to a stable refusal with an unchanged card.
func TestDestroyProviderRefusalsNoWrite(t *testing.T) {
	cases := []struct {
		name string
		r    *destroyRunner
		want string
	}{
		{"permission", &destroyRunner{res: runner.Result{RC: 1, Stderr: []byte("AccessDenied")}}, "provider_permission_denied"},
		{"timeout", &destroyRunner{err: context.DeadlineExceeded}, "aws_timeout"},
		{"spawn failed", &destroyRunner{err: errors.New("aws: executable file not found")}, "aws_spawn_failed"},
		{"bad json", &destroyRunner{res: runner.Result{RC: 0, Stdout: []byte("not json")}}, "bad_json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := destroyFixture(t)
			before, err := fx.store.Read(fx.name)
			if err != nil {
				t.Fatal(err)
			}
			a := &destroyCmdAdapter{AWS: adapter.NewAWSWithRunner("default", []string{"us-east-1"}, tc.r), facts: testFacts()}
			sink := &recordingSink{}
			deps := destroyDepsFor(fx, sink, a)
			args := baseArgs(fx.name)

			out, err := runCommand(newDestroyVerbWith(deps), args...)
			if err != nil {
				t.Fatalf("plan: %v", err)
			}
			id := planIDFrom(t, out)
			_, err = runCommand(newDestroyVerbWith(deps), append(args, "--yes", "--plan", id, "--reason", "retired")...)
			assertDestroyRefused(t, err, tc.want, sink, fx, before)
			if a.destroyCalls != 1 || len(tc.r.calls) != 1 {
				t.Errorf("destroyCalls=%d runnerCalls=%d; want 1,1 (the refused attempt)", a.destroyCalls, len(tc.r.calls))
			}
		})
	}
}

// TestDestroyMissingProviderIDNoCall proves an unobserved card cannot bill a
// termination: since JMS-94 the refusal lands one step earlier, on the plan
// itself (PLAN.NO_PROVIDER_ID), so no plan id is minted either, no argv is
// built and no process runs. Before JMS-94 this same card printed a plan and
// only the apply step refused with provider_id_required (GH #115).
func TestDestroyMissingProviderIDNoCall(t *testing.T) {
	fx := destroyFixture(t)
	var card model.Card
	body, findings := yamlio.Decode(fx.name, readDestroyFixtureCard(t, fx), &card)
	if len(findings) != 0 {
		t.Fatalf("fixture does not decode: %v", findings)
	}
	card.Observed.ProviderID = ""
	writeCardFile(t, filepath.Join(fx.root, filepath.FromSlash(fx.name)), card, string(body))
	before, err := fx.store.Read(fx.name)
	if err != nil {
		t.Fatal(err)
	}

	r := okDestroyRunner()
	a := &destroyCmdAdapter{AWS: adapter.NewAWSWithRunner("default", []string{"us-east-1"}, r), facts: testFacts()}
	sink := &recordingSink{}
	deps := destroyDepsFor(fx, sink, a)
	args := baseArgs(fx.name)

	out, err := runCommand(newDestroyVerbWith(deps), args...)
	assertDestroyRefused(t, err, NoProviderIDCode, sink, fx, before)
	if planIDPattern.MatchString(out) {
		t.Errorf("a refused destroy printed a plan id: %q", out)
	}
	if a.destroyCalls != 0 || len(r.calls) != 0 {
		t.Errorf("destroyCalls=%d runnerCalls=%d; want 0,0 (no plan, no argv)", a.destroyCalls, len(r.calls))
	}
}

func readDestroyFixtureCard(t *testing.T, fx fixture) []byte {
	t.Helper()
	data, err := fx.store.Read(fx.name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// destroyFixture is newActionFixture with a real-shaped provider id. The
// destroy path shares awscli's instance-id guard with the read and the
// start/stop lifecycle, and the shared plan fixture's placeholder id is not an
// EC2 instance id. The rewrite stays in this file: plan_test.go is not a write
// root of this card.
func destroyFixture(t *testing.T) fixture {
	t.Helper()
	fx := newActionFixture(t, "active")
	var card model.Card
	body, findings := yamlio.Decode(fx.name, readDestroyFixtureCard(t, fx), &card)
	if len(findings) != 0 {
		t.Fatalf("fixture does not decode: %v", findings)
	}
	card.Observed.ProviderID = "i-0123456789abcdef0"
	writeCardFile(t, filepath.Join(fx.root, filepath.FromSlash(fx.name)), card, string(body))
	fx.card.Observed.ProviderID = "i-0123456789abcdef0"
	return fx
}

// --- JMS-80: the billed plan envelope. ---

// TestDestroyPlanJSONEnvelope is the destroy half of W-2: --json on the plan
// step prints one versioned envelope with the byte-identical plan id the text
// step prints, writes nothing and never reaches the billed adapter. A --json
// apply is refused before any card read or provider call, because the wire
// surface covers the printed plan, not the applied write.
func TestDestroyPlanJSONEnvelope(t *testing.T) {
	fx := destroyFixture(t)
	before, err := fx.store.Read(fx.name)
	if err != nil {
		t.Fatal(err)
	}
	a := &testAdapter{facts: testFacts()}
	sink := &recordingSink{}
	deps := depsFor(fx, sink, a)
	filesBefore := countFiles(t, fx.root)

	textOut, err := runCommand(newDestroyVerbWith(deps), baseArgs(fx.name)...)
	if err != nil {
		t.Fatalf("text destroy plan: %v", err)
	}
	textID := planIDFrom(t, textOut)

	out, err := runCommand(newDestroyVerbWith(deps), append(baseArgs(fx.name), "--json")...)
	if err != nil {
		t.Fatalf("destroy --json: %v", err)
	}
	env := decodePlanEnvelope(t, out)
	if env.Command != adapter.DestroyOp {
		t.Fatalf("command = %q; want %q", env.Command, adapter.DestroyOp)
	}
	if env.PlanID != textID {
		t.Fatalf("plan_id = %s; want the text step's %s", env.PlanID, textID)
	}
	if env.Verb != adapter.DestroyOp {
		t.Fatalf("verb = %q; want %q", env.Verb, adapter.DestroyOp)
	}
	if env.Card != "jms-1" || env.Adapter != "fake" || env.Account != scopedAccount {
		t.Fatalf("card/adapter/account = %q/%q/%q; want jms-1/fake/%s", env.Card, env.Adapter, env.Account, scopedAccount)
	}
	if len(env.Regions) != 1 || env.Regions[0] != scopedRegion {
		t.Fatalf("regions = %v; want [%s]", env.Regions, scopedRegion)
	}
	if env.InstanceID != "i-0123456789abcdef0" {
		t.Fatalf("instance_id = %q; want i-0123456789abcdef0", env.InstanceID)
	}
	if len(env.Changes) == 0 {
		t.Fatal("changes is empty; the observed facts differ from the card")
	}
	if !strings.HasPrefix(env.Summary, "destroy plan for card jms-1") {
		t.Fatalf("summary = %q; want the plan's own summary", env.Summary)
	}
	if len(sink.Calls) != 0 || a.writes != 0 {
		t.Fatalf("plan envelope wrote %d file(s) and billed %d time(s); want 0,0", len(sink.Calls), a.writes)
	}
	if got := countFiles(t, fx.root); got != filesBefore {
		t.Fatalf("plan envelope changed file count %d -> %d", filesBefore, got)
	}

	_, err = runCommand(newDestroyVerbWith(deps), append(baseArgs(fx.name), "--json", "--yes", "--plan", textID)...)
	assertDestroyRefused(t, err, destroyJSONApplyCode, sink, fx, before)
	if a.writes != 0 {
		t.Fatalf("a refused --json apply billed destroy %d time(s); want 0", a.writes)
	}
}

// TestDestroyRegionGuardNoPlan proves a destroy never prints a plan for a
// target it could not apply: terminate-instances names exactly one region, and
// the plan id commits to that region set.
func TestDestroyRegionGuardNoPlan(t *testing.T) {
	cases := []struct {
		name string
		args []string
		code string
	}{
		{"two regions", []string{"CARD", "--account", "dev-profile", "--region", "test-region-1", "--region", "test-region-2", "--how", "fake list instances"}, adapter.RegionAmbiguousCode},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := destroyFixture(t)
			before, err := fx.store.Read(fx.name)
			if err != nil {
				t.Fatal(err)
			}
			r := okDestroyRunner()
			a := &destroyCmdAdapter{AWS: adapter.NewAWSWithRunner("default", []string{"us-east-1"}, r), facts: testFacts()}
			sink := &recordingSink{}
			deps := destroyDepsFor(fx, sink, a)
			args := append([]string{fx.name}, tc.args[1:]...)

			out, err := runCommand(newDestroyVerbWith(deps), args...)
			assertDestroyRefused(t, err, tc.code, sink, fx, before)
			if planIDPattern.MatchString(out) {
				t.Errorf("a refused destroy printed a plan id: %q", out)
			}
			if a.destroyCalls != 0 || len(r.calls) != 0 {
				t.Errorf("refused destroy: destroyCalls=%d runnerCalls=%d; want 0,0", a.destroyCalls, len(r.calls))
			}
		})
	}
}

// TestDestroyInvalidProviderIDNoBilling proves a card whose observed provider
// id is not an EC2 instance id cannot bill a termination: the apply step
// refuses with the stable invalid_provider_id code, builds no argv and writes
// nothing.
func TestDestroyInvalidProviderIDNoBilling(t *testing.T) {
	fx := destroyFixture(t)
	var card model.Card
	body, findings := yamlio.Decode(fx.name, readDestroyFixtureCard(t, fx), &card)
	if len(findings) != 0 {
		t.Fatalf("fixture does not decode: %v", findings)
	}
	card.Observed.ProviderID = "web-1"
	writeCardFile(t, filepath.Join(fx.root, filepath.FromSlash(fx.name)), card, string(body))
	before, err := fx.store.Read(fx.name)
	if err != nil {
		t.Fatal(err)
	}

	r := okDestroyRunner()
	a := &destroyCmdAdapter{AWS: adapter.NewAWSWithRunner("default", []string{"us-east-1"}, r), facts: testFacts()}
	sink := &recordingSink{}
	deps := destroyDepsFor(fx, sink, a)
	args := baseArgs(fx.name)

	out, err := runCommand(newDestroyVerbWith(deps), args...)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	id := planIDFrom(t, out)
	_, err = runCommand(newDestroyVerbWith(deps), append(args, "--yes", "--plan", id, "--reason", "retired")...)
	assertDestroyRefused(t, err, adapter.InvalidInstanceIDCode, sink, fx, before)
	if a.destroyCalls != 1 || len(r.calls) != 0 {
		t.Errorf("destroyCalls=%d runnerCalls=%d; want 1,0 (no argv built)", a.destroyCalls, len(r.calls))
	}
}

// TestDestroyRegisteredOnRoot proves the front door JMS-50 opens: destroy is
// registered exactly once, is the production constructor, and still carries
// the A9 billed-action flags.
func TestDestroyRegisteredOnRoot(t *testing.T) {
	var stdout, stderr bytes.Buffer
	root := NewRootCmd(&stdout, &stderr)
	var destroy *cobra.Command
	for _, command := range root.Commands() {
		if command.Name() == "destroy" {
			if destroy != nil {
				t.Fatal("destroy is registered twice on the root command")
			}
			destroy = command
		}
	}
	if destroy == nil {
		t.Fatal("destroy is not registered on the root command")
	}
	if destroy.Use != "destroy <card>" {
		t.Errorf("Use = %q; want %q", destroy.Use, "destroy <card>")
	}
	for _, flag := range []string{"plan", "yes", "reason", "region"} {
		if destroy.Flags().Lookup(flag) == nil {
			t.Errorf("destroy on root has no --%s flag", flag)
		}
	}
}

// TestDestroyScopeGateNoCall is JMS-79's destroy half: destroy shares
// prepareAction, so a scopeless card is refused provider_scope_missing and a
// flag contradicting the card's scope is refused scope_mismatch — both before
// the adapter exists, before a plan is printed and before any byte is written.
// The region flag stays mandatory for destroy at the caller level
// (destroy.go:41-50), which is why the scopeless case passes one: that guard
// fires before prepareAction can see the card.
func TestDestroyScopeGateNoCall(t *testing.T) {
	cases := []struct {
		name   string
		args   []string
		code   string
		scoped bool
	}{
		{
			name: "scopeless card",
			args: []string{"--account", "dev-profile", "--region", "test-region-1", "--how", "fake list instances"},
			code: "provider_scope_missing",
		},
		{
			name:   "region contradicts the scope",
			args:   []string{"--account", "dev-profile", "--region", "test-region-2", "--how", "fake list instances"},
			code:   "scope_mismatch",
			scoped: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := destroyFixture(t)
			if !tc.scoped {
				clearFixtureScope(t, fx)
			}
			before, err := fx.store.Read(fx.name)
			if err != nil {
				t.Fatal(err)
			}
			sink := &recordingSink{}
			deps := ActionDeps{
				Store: fx.store, Sink: sink,
				NewAdapter: func(name, account string, regions []string) (adapter.Adapter, error) {
					t.Fatalf("adapter factory called for %q (account %q, regions %q); the scope refusal must precede it", name, account, regions)
					return nil, err
				},
				At: "2026-12-02T12:00:00Z",
			}

			out, err := runCommand(newDestroyVerbWith(deps), append([]string{fx.name}, tc.args...)...)
			assertDestroyRefused(t, err, tc.code, sink, fx, before)
			if planIDPattern.MatchString(out) {
				t.Fatalf("a refused destroy printed a plan id: %q", out)
			}
		})
	}
}

// TestDestroyUsesScopeRegionWithoutFlag is a parent review fix: a scoped card
// must not retype --region just to destroy itself.
func TestDestroyUsesScopeRegionWithoutFlag(t *testing.T) {
	fx := destroyFixture(t)
	before, err := fx.store.Read(fx.name)
	if err != nil {
		t.Fatal(err)
	}
	r := okDestroyRunner()
	a := &destroyCmdAdapter{AWS: adapter.NewAWSWithRunner("default", []string{"us-east-1"}, r), facts: testFacts()}
	sink := &recordingSink{}
	deps := destroyDepsFor(fx, sink, a)
	out, err := runCommand(newDestroyVerbWith(deps), fx.name, "--how", "fake list instances")
	if err != nil {
		t.Fatalf("destroy from the card's scope alone: %v", err)
	}
	if !strings.Contains(out, "regions "+scopedRegion) {
		t.Errorf("plan %q does not name the scoped region %q", out, scopedRegion)
	}
	if a.destroyCalls != 0 {
		t.Fatalf("plan-only destroy made %d billed calls; want zero", a.destroyCalls)
	}
	after, err := fx.store.Read(fx.name)
	if err != nil || !bytes.Equal(before, after) {
		t.Errorf("a plan-only destroy changed the card: err=%v", err)
	}
}
