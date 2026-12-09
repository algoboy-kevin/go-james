// File start_test.go: the R27.4 acceptance, the second half of R27's promise
// that a refused billed action "shall not mutate the card". TestDestroyProviderRefusalsNoWrite
// proves it for the destructive verb; this file proves it for the two billed
// lifecycle verbs against a denying provider. Every case injects a fake runner
// and the existing fake store/sink: no process, no AWS, no ~/.james.
package cmd

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/awscli"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/runner"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// deniedLifecycleRunner is the process-seam double for a denied billed
// start/stop. Every describe-instances answers with the one-instance payload
// the plan step and the target resolution need, so the command really reaches
// the billed call; exactly that call returns the case's classified denial.
// Nothing here starts a process or reaches AWS.
type deniedLifecycleRunner struct {
	result runner.Result
	err    error
	calls  []runner.Invocation
}

func (r *deniedLifecycleRunner) Run(_ context.Context, inv runner.Invocation) (runner.Result, error) {
	r.calls = append(r.calls, inv)
	if billedInvocation(inv) {
		return r.result, r.err
	}
	return runner.Result{Stdout: []byte(cliDescribePayload)}, nil
}

// billedInvocation reports whether one recorded call is a provider-billed
// lifecycle action rather than a read.
func billedInvocation(inv runner.Invocation) bool {
	for _, arg := range inv.Args {
		if arg == "start-instances" || arg == "stop-instances" {
			return true
		}
	}
	return false
}

// billedCalls returns only the recorded invocations that bill the provider, so
// a case can prove the refusal came from the billed call and not from an
// earlier gate that never reached the provider.
func (r *deniedLifecycleRunner) billedCalls() []runner.Invocation {
	var out []runner.Invocation
	for _, inv := range r.calls {
		if billedInvocation(inv) {
			out = append(out, inv)
		}
	}
	return out
}

// TestStartStopProviderRefusalsNoWrite is R27.4: applying a confirmed start or
// stop against a provider that refuses the billed call surfaces the stable
// refusal code, records zero writes in the sink, and leaves the card bytes
// exactly as the plan step left them. Table-driven over both verbs and the
// classified denials the lifecycle can return (permission, timeout, spawn).
func TestStartStopProviderRefusalsNoWrite(t *testing.T) {
	cases := []struct {
		name   string
		verb   func(ActionDeps) *cobra.Command
		from   string
		call   string
		result runner.Result
		err    error
		want   string
	}{
		{
			name: "start permission denied", verb: NewStartVerb, from: "stopped", call: "start-instances",
			result: runner.Result{RC: 254, Stderr: []byte(
				"An error occurred (AccessDenied) when calling the StartInstances operation")},
			want: awscli.CodePermission,
		},
		{
			name: "start timeout", verb: NewStartVerb, from: "stopped", call: "start-instances",
			err: context.DeadlineExceeded, want: awscli.CodeTimeout,
		},
		{
			name: "stop permission denied", verb: NewStopVerb, from: "active", call: "stop-instances",
			result: runner.Result{RC: 254, Stderr: []byte(
				"An error occurred (UnauthorizedOperation) when calling the StopInstances operation")},
			want: awscli.CodePermission,
		},
		{
			name: "stop spawn failed", verb: NewStopVerb, from: "active", call: "stop-instances",
			err:  errors.New(`exec: "aws": executable file not found in $PATH`),
			want: awscli.CodeSpawnFailed,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := lifecycleFixture(t, tc.from)
			r := &deniedLifecycleRunner{result: tc.result, err: tc.err}
			a := adapter.NewAWSWithRunner("default", []string{"us-east-1"}, r)
			// The sink is the file sink over the fixture's own root, so a
			// stray write mutates the very bytes store.Read returns: the
			// byte-identity assertion below is load-bearing, not vacuous.
			sink := &fileSink{root: fx.root}
			deps := ActionDeps{
				Store: fx.store, Sink: sink,
				NewAdapter: func(name, account string, regions []string) (adapter.Adapter, error) { return a, nil },
				At:         "2026-12-02T12:00:00Z",
			}

			// Plan step: a plan id and zero writes. The bytes captured here are
			// the ones a refused apply must leave untouched.
			out, err := runCommand(tc.verb(deps), baseArgs(fx.name)...)
			if err != nil {
				t.Fatalf("plan step: %v", err)
			}
			id := planIDFrom(t, out)
			if len(sink.Calls) != 0 {
				t.Fatalf("plan step wrote %d time(s); want 0", len(sink.Calls))
			}
			before, err := fx.store.Read(fx.name)
			if err != nil {
				t.Fatal(err)
			}

			// Apply the exact printed id with --yes against a denying provider.
			_, err = runCommand(tc.verb(deps), append(baseArgs(fx.name), "--yes", "--plan", id)...)
			var refusal *actionRefusal
			if !errors.As(err, &refusal) {
				t.Fatalf("apply error = %v (%T); want the shared refusal shape", err, err)
			}
			if refusal.refusal.Code != tc.want {
				t.Fatalf("refusal code = %q; want the stable %q", refusal.refusal.Code, tc.want)
			}
			if got := exitCode(err); got != ExitFindings {
				t.Fatalf("exit code = %d; want %d for a stable refusal", got, ExitFindings)
			}
			if len(sink.Calls) != 0 {
				t.Fatalf("a denied billed call wrote %d time(s); want 0", len(sink.Calls))
			}
			after, err := fx.store.Read(fx.name)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Fatalf("a denied billed call changed the card bytes:\nbefore:\n%s\nafter:\n%s", before, after)
			}

			// The refusal must be the billed call's, not an earlier gate's:
			// otherwise this case would pass without ever reaching a provider.
			billed := r.billedCalls()
			if len(billed) != 1 {
				t.Fatalf("billed calls = %d; want exactly 1 (the refused attempt)", len(billed))
			}
			wantArgv, buildErr := lifecycleArgvForTest(tc.call)
			if buildErr != nil {
				t.Fatal(buildErr)
			}
			if billed[0].Program != "aws" {
				t.Errorf("Program = %q; want the fixed literal aws", billed[0].Program)
			}
			if !reflect.DeepEqual(billed[0].Args, wantArgv[1:]) {
				t.Errorf("billed argv = %q; want %q", billed[0].Args, wantArgv[1:])
			}
		})
	}
}

// lifecycleArgvForTest builds the exact billed argv the case must have issued,
// through the same builder the production lifecycle uses. The instance id and
// region are the ones the fixture's describe payload and --region name.
func lifecycleArgvForTest(call string) ([]string, error) {
	const region = "test-region-1"
	const id = "i-0123456789abcdef0"
	if call == "start-instances" {
		return awscli.StartArgv(region, id)
	}
	return awscli.StopArgv(region, id)
}

// recordingCardStore records every Read argument, so a case can prove the
// billed path only ever reads a name the store itself listed. JMS-74.
type recordingCardStore struct {
	inner dirStore
	reads []string
}

func (s *recordingCardStore) Read(name string) ([]byte, error) {
	s.reads = append(s.reads, name)
	return s.inner.Read(name)
}

func (s *recordingCardStore) List() ([]string, error) { return s.inner.List() }

// fixtureWithAdapter rewrites the standard fixture's card to another adapter,
// so the aws-only --how default and the non-aws refusal can both be driven
// through the same store layout. JMS-74.
func fixtureWithAdapter(t *testing.T, adapterName string) fixture {
	t.Helper()
	fx := newActionFixture(t, "active")
	fx.card.Adapter = adapterName
	writeCardFile(t, filepath.Join(fx.root, filepath.FromSlash(fx.name)), fx.card, "owner note\n")
	return fx
}

// howRecordingAdapter delegates to the recording fake but keeps the exact
// Options the observation was made with. JMS-74.
type howRecordingAdapter struct {
	*testAdapter
	last adapter.Options
}

func (a *howRecordingAdapter) Observe(opt adapter.Options) (adapter.Observation, error) {
	a.last = opt
	return a.testAdapter.Observe(opt)
}

// TestBilledVerbsResolveCardRef is the first JMS-74 defect: `james start
// <stem>` failed because the billed path read the positional argument verbatim
// while the read verbs resolve a path, a bare file name, a stem or the
// immutable id through List. Every accepted spelling must land on the one
// listed card name and read nothing else.
func TestBilledVerbsResolveCardRef(t *testing.T) {
	// The immutable id is the file stem (internal/ids, internal/validate),
	// so these four spellings are exactly findCard's membership rule.
	for _, ref := range []string{"machines/jms-1.yaml", "jms-1.yaml", "jms-1"} {
		t.Run(ref, func(t *testing.T) {
			fx := newActionFixture(t, "active")
			store := &recordingCardStore{inner: fx.store}
			sink := &recordingSink{}
			a := &testAdapter{facts: testFacts()}
			deps := ActionDeps{
				Store: store, Sink: sink,
				NewAdapter: func(name, account string, regions []string) (adapter.Adapter, error) { return a, nil },
				At:         "2026-12-01T12:00:00Z",
			}

			out, err := runCommand(NewStopVerb(deps), ref, "--account", "dev-profile",
				"--region", "test-region-1", "--how", "fake list instances")
			if err != nil {
				t.Fatalf("plan step for %q: %v", ref, err)
			}
			planIDFrom(t, out)
			if !reflect.DeepEqual(store.reads, []string{fx.name}) {
				t.Fatalf("reads = %q; want exactly the listed name %q", store.reads, fx.name)
			}
			if len(sink.Calls) != 0 || a.writes != 0 {
				t.Fatalf("plan step wrote %d file(s) and billed %d time(s); want 0,0", len(sink.Calls), a.writes)
			}
		})
	}
}

// TestBilledVerbsRefuseNonMemberBeforeRead is the security half of the same
// fix: a reference no card owns (including one that would escape the store) is
// refused with the stable card_not_found code and a fix that names `james
// list`, and the store is never asked to read the user's string.
func TestBilledVerbsRefuseNonMemberBeforeRead(t *testing.T) {
	for _, ref := range []string{"nope", "../escape", "machines/../escape", "/etc/passwd"} {
		t.Run(ref, func(t *testing.T) {
			fx := newActionFixture(t, "active")
			store := &recordingCardStore{inner: fx.store}
			sink := &recordingSink{}
			a := &testAdapter{facts: testFacts()}
			deps := ActionDeps{
				Store: store, Sink: sink,
				NewAdapter: func(name, account string, regions []string) (adapter.Adapter, error) { return a, nil },
				At:         "2026-12-01T12:00:00Z",
			}

			_, err := runCommand(NewStartVerb(deps), ref, "--account", "dev-profile",
				"--region", "test-region-1", "--how", "fake list instances")
			if err == nil {
				t.Fatalf("%q was accepted", ref)
			}
			var refusal *actionRefusal
			if !errors.As(err, &refusal) {
				t.Fatalf("error %T = %v; want the shared refusal shape", err, err)
			}
			if refusal.refusal.Code != "card_not_found" {
				t.Fatalf("code = %q; want card_not_found", refusal.refusal.Code)
			}
			if !strings.Contains(refusal.refusal.Fix, "james list") {
				t.Fatalf("fix = %q; want a line that names james list", refusal.refusal.Fix)
			}
			if len(store.reads) != 0 {
				t.Fatalf("store reads = %q; want zero reads before a membership refusal", store.reads)
			}
			if len(sink.Calls) != 0 || a.writes != 0 || a.reads != 0 {
				t.Fatalf("refusal: sink=%d adapter writes=%d reads=%d; want 0,0,0",
					len(sink.Calls), a.writes, a.reads)
			}
		})
	}
}

// TestBilledVerbsDefaultHowForAWS is the second JMS-74 defect: the documented
// plan step `james stop <card> --region <id>` was refused for a missing --how.
// For the aws adapter the observation is about to run one describe call, so an
// empty --how defaults to exactly that call — and only for aws.
func TestBilledVerbsDefaultHowForAWS(t *testing.T) {
	verbs := []struct {
		name string
		verb func(ActionDeps) *cobra.Command
	}{
		{"start", NewStartVerb},
		{"stop", NewStopVerb},
	}
	for _, tc := range verbs {
		t.Run(tc.name, func(t *testing.T) {
			fx := fixtureWithAdapter(t, "aws")
			a := &howRecordingAdapter{testAdapter: &testAdapter{facts: testFacts()}}
			sink := &recordingSink{}
			deps := ActionDeps{
				Store: fx.store, Sink: sink,
				NewAdapter: func(name, account string, regions []string) (adapter.Adapter, error) { return a, nil },
				At:         "2026-12-01T12:00:00Z",
			}

			out, err := runCommand(tc.verb(deps), fx.name,
				"--account", "dev-profile", "--region", "test-region-1")
			if err != nil {
				t.Fatalf("plan step without --how: %v", err)
			}
			if !strings.Contains(out, "0 files written") {
				t.Fatalf("plan step did not print a plan: %q", out)
			}
			planIDFrom(t, out)
			want := adapter.DescribeCall("dev-profile", []string{"test-region-1"})
			if got := a.last.How; got != want {
				t.Fatalf("observation --how = %q; want the describe call %q", got, want)
			}
			if len(sink.Calls) != 0 || a.writes != 0 {
				t.Fatalf("plan step wrote %d file(s) and billed %d time(s); want 0,0", len(sink.Calls), a.writes)
			}

			// The apply step re-derives the plan from the same defaulted
			// source and records it as the change-log --how, so the card says
			// what observed it instead of leaving the column empty.
			id := planIDFrom(t, out)
			if _, err := runCommand(tc.verb(deps), fx.name,
				"--account", "dev-profile", "--region", "test-region-1",
				"--yes", "--plan", id); err != nil {
				t.Fatalf("apply step with the defaulted --how: %v", err)
			}
			if len(sink.Calls) != 1 || a.writes != 1 {
				t.Fatalf("apply: sink writes=%d adapter writes=%d; want 1,1", len(sink.Calls), a.writes)
			}
			var applied model.Card
			if _, findings := yamlio.Decode(sink.Calls[0].Name, sink.Calls[0].Data, &applied); len(findings) != 0 {
				t.Fatalf("applied card does not decode: %v", findings)
			}
			last := applied.ChangeLog[len(applied.ChangeLog)-1]
			if last.Field != "observed.state" || last.How != want {
				t.Fatalf("applied change entry = %+v; want observed.state with how %q", last, want)
			}
		})
	}
}

// TestBilledVerbsKeepHowRequiredForNonAWS pins the other side of the default:
// only the aws adapter has one read the plan is about to perform, so every
// other adapter still refuses an observation with no source.
func TestBilledVerbsKeepHowRequiredForNonAWS(t *testing.T) {
	fx := fixtureWithAdapter(t, "digitalocean")
	a := &howRecordingAdapter{testAdapter: &testAdapter{facts: testFacts()}}
	sink := &recordingSink{}
	deps := ActionDeps{
		Store: fx.store, Sink: sink,
		NewAdapter: func(name, account string, regions []string) (adapter.Adapter, error) { return a, nil },
		At:         "2026-12-01T12:00:00Z",
	}

	_, err := runCommand(NewStartVerb(deps), fx.name,
		"--account", "dev-profile", "--region", "test-region-1")
	var refusal *actionRefusal
	if !errors.As(err, &refusal) {
		t.Fatalf("error %T = %v; want the how_required refusal", err, err)
	}
	if refusal.refusal.Code != adapter.HowRequiredCode {
		t.Fatalf("code = %q; want %q", refusal.refusal.Code, adapter.HowRequiredCode)
	}
	if len(sink.Calls) != 0 || a.writes != 0 {
		t.Fatalf("refusal wrote %d file(s) and billed %d time(s); want 0,0", len(sink.Calls), a.writes)
	}
}

// TestBilledVerbsTakeRegionFromScope is the v1.3.0 successor of the v1.2.1
// `aws_region_required` assertion (W-1, JMS-79). A billed verb no longer
// retypes --region: the card's creation-time scope supplies the account and
// the region, so the describe the plan performs must name the card's own
// region, and a card with no scope is refused before any process exists. It is
// the stricter check of the two: the old test proved a flag was required, this
// one proves the card's recorded region reaches the provider argv. The aws
// adapter's own no-region refusal is still covered by
// TestStack_RequiresRegion (adapter) and TestDestroyRegionGuardNoPlan (cmd).
func TestBilledVerbsTakeRegionFromScope(t *testing.T) {
	fx := lifecycleFixture(t, "active")
	fx.card.Adapter = "aws"
	writeCardFile(t, filepath.Join(fx.root, filepath.FromSlash(fx.name)), fx.card, "owner note\n")
	r := &deniedLifecycleRunner{}
	deps := ActionDeps{
		Store: fx.store, Sink: &recordingSink{},
		NewAdapter: func(name, account string, regions []string) (adapter.Adapter, error) {
			return adapter.NewAWSWithRunner(account, regions, r), nil
		},
		At: "2026-12-01T12:00:00Z",
	}

	// No --account and no --region: the card's scope is the only source.
	out, err := runCommand(NewStopVerb(deps), fx.name)
	if err != nil {
		t.Fatalf("plan from the card's scope alone: %v", err)
	}
	if !strings.Contains(out, "account "+scopedAccount) || !strings.Contains(out, "regions "+scopedRegion) {
		t.Fatalf("plan %q does not name the card's scope (%q, %q)", out, scopedAccount, scopedRegion)
	}
	planIDFrom(t, out)
	if len(r.calls) != 1 {
		t.Fatalf("provider calls = %d; want exactly the one describe", len(r.calls))
	}
	if got := strings.Join(r.calls[0].Args, " "); !strings.Contains(got, "--region "+scopedRegion) {
		t.Fatalf("describe argv = %q; want the card's scope region %q", got, scopedRegion)
	}
	if len(r.billedCalls()) != 0 {
		t.Fatal("the plan step issued a billed call")
	}

	// The same verb on a card that never recorded a scope refuses before any
	// process exists (D-4).
	clearFixtureScope(t, fx)
	r.calls = nil
	_, err = runCommand(NewStopVerb(deps), fx.name)
	var refusal *actionRefusal
	if !errors.As(err, &refusal) {
		t.Fatalf("error %T = %v; want the provider_scope_missing refusal", err, err)
	}
	if refusal.refusal.Code != "provider_scope_missing" {
		t.Fatalf("code = %q; want provider_scope_missing", refusal.refusal.Code)
	}
	if len(r.calls) != 0 {
		t.Fatalf("a scopeless card reached the provider %d time(s); want 0", len(r.calls))
	}
}

// --- JMS-75: a billed start/stop targets the card's own observed.provider_id. ---

const (
	// lifecycleInstanceID is the id the shared cmd describe payload reports;
	// regionOnlyInstanceID is the different instance a cardless list would
	// find in the same region.
	lifecycleInstanceID  = "i-0123456789abcdef0"
	regionOnlyInstanceID = "i-1111222233334444"
)

func describePayloadForCmd(id string) []byte {
	return []byte(`{"Reservations":[{"Instances":[{"InstanceId":"` + id +
		`","InstanceType":"t3.micro","State":{"Name":"running"}}]}]}`)
}

// lifecycleCaseRunner is the JMS-75 trap: a cardless list describe answers
// with the region's only (wrong) instance, while a describe of the card's id
// answers with the payload the case supplies. A billed call answers with an
// empty success result. No process or AWS endpoint is reached.
type lifecycleCaseRunner struct {
	calls        []runner.Invocation
	describeJSON []byte
}

func (r *lifecycleCaseRunner) Run(_ context.Context, inv runner.Invocation) (runner.Result, error) {
	r.calls = append(r.calls, inv)
	joined := strings.Join(inv.Args, " ")
	switch {
	case billedInvocation(inv):
		return runner.Result{Stdout: []byte(`{"StartInstances":[]}`)}, nil
	case strings.Contains(joined, "--instance-ids"):
		return runner.Result{Stdout: r.describeJSON}, nil
	default:
		return runner.Result{Stdout: describePayloadForCmd(regionOnlyInstanceID)}, nil
	}
}

var lifecycleVerbs = []struct {
	name   string
	verb   func(ActionDeps) *cobra.Command
	state  string
	billed string
}{
	{"start", NewStartVerb, "stopped", "start-instances"},
	{"stop", NewStopVerb, "active", "stop-instances"},
}

// lifecycleFixture is newActionFixture with a real-shaped provider id. The
// billed lifecycle shares awscli's instance-id guard with destroy and the
// read path, and the shared plan fixture's placeholder id is not an EC2 id.
// The rewrite stays in this file: plan_test.go is not a write root of this
// card (the same pattern as destroyFixture in destroy_test.go).
func lifecycleFixture(t *testing.T, state string) fixture {
	t.Helper()
	fx := newActionFixture(t, state)
	setFixtureProviderID(t, &fx, lifecycleInstanceID)
	return fx
}

func setFixtureProviderID(t *testing.T, fx *fixture, id string) {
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
	card.Observed.ProviderID = id
	writeCardFile(t, filepath.Join(fx.root, filepath.FromSlash(fx.name)), card, string(body))
	fx.card.Observed.ProviderID = id
}

func lifecycleDeps(fx fixture, sink writeSink, r *lifecycleCaseRunner) ActionDeps {
	return ActionDeps{
		Store: fx.store, Sink: sink,
		NewAdapter: func(name, account string, regions []string) (adapter.Adapter, error) {
			return adapter.NewAWSWithRunner(account, regions, r), nil
		},
		At: "2026-12-02T12:00:00Z",
	}
}

func assertCmdNoListArgv(t *testing.T, calls []runner.Invocation) {
	t.Helper()
	for i, inv := range calls {
		joined := strings.Join(inv.Args, " ")
		if strings.Contains(joined, "describe-instances") && !strings.Contains(joined, "--instance-ids") {
			t.Fatalf("call %d built the cardless list argv: %q", i, joined)
		}
		if strings.Contains(joined, "--instance-ids") && !strings.Contains(joined, lifecycleInstanceID) {
			t.Fatalf("call %d described another instance: %q", i, joined)
		}
	}
}

// TestBilledVerbsTargetCardInstanceEndToEnd is case A through the front door:
// the printed plan names the card's instance, both the plan-step describe and
// the apply-step describe target it, and the billed argv carries it, although
// a cardless list in the same region would have found a different instance.
func TestBilledVerbsTargetCardInstanceEndToEnd(t *testing.T) {
	for _, tc := range lifecycleVerbs {
		t.Run(tc.name, func(t *testing.T) {
			fx := lifecycleFixture(t, tc.state)
			r := &lifecycleCaseRunner{describeJSON: describePayloadForCmd(lifecycleInstanceID)}
			sink := &recordingSink{}
			deps := lifecycleDeps(fx, sink, r)

			out, err := runCommand(tc.verb(deps), baseArgs(fx.name)...)
			if err != nil {
				t.Fatalf("plan step: %v", err)
			}
			if !strings.Contains(out, lifecycleInstanceID) {
				t.Errorf("plan output = %q; want it to name the card's instance", out)
			}
			if strings.Contains(out, regionOnlyInstanceID) {
				t.Errorf("plan output = %q; named the region's only instance", out)
			}
			id := planIDFrom(t, out)
			if len(sink.Calls) != 0 {
				t.Fatalf("plan step wrote %d time(s); want 0", len(sink.Calls))
			}
			before, err := fx.store.Read(fx.name)
			if err != nil {
				t.Fatal(err)
			}
			assertCmdNoListArgv(t, r.calls)

			_, err = runCommand(tc.verb(deps), append(baseArgs(fx.name), "--yes", "--plan", id)...)
			if err != nil {
				t.Fatalf("apply step: %v", err)
			}
			if len(sink.Calls) != 1 {
				t.Fatalf("apply wrote %d time(s); want 1", len(sink.Calls))
			}
			// The sink is in-memory, so the written bytes are the authority,
			// not a fresh read of the store the sink never touched.
			if bytes.Equal(before, sink.Calls[0].Data) {
				t.Error("the applied card was byte-identical to the planned one")
			}

			var billed []runner.Invocation
			for _, inv := range r.calls {
				if billedInvocation(inv) {
					billed = append(billed, inv)
				}
			}
			if len(billed) != 1 {
				t.Fatalf("billed calls = %d; want exactly 1", len(billed))
			}
			joined := strings.Join(billed[0].Args, " ")
			if !strings.Contains(joined, tc.billed) || !strings.Contains(joined, lifecycleInstanceID) {
				t.Errorf("billed argv = %q; want %s for the card's instance", joined, tc.billed)
			}
			if strings.Contains(joined, regionOnlyInstanceID) {
				t.Errorf("billed argv = %q; named the region's only instance", joined)
			}
			assertCmdNoListArgv(t, r.calls)
		})
	}
}

// TestBilledVerbsRefuseBadCardInstancesBeforeBilling is cases B, C and D,
// table-driven over both verbs. Every refusal returns before the billed call,
// writes no bytes and leaves the card byte-identical. The missing-id row moved
// to the plan step in JMS-94 (PLAN.NO_PROVIDER_ID, GH #115): its one recorded
// call is the cardless describe prepareAction performs before planFor refuses.
func TestBilledVerbsRefuseBadCardInstancesBeforeBilling(t *testing.T) {
	cases := []struct {
		name      string
		id        string
		describe  []byte
		want      string
		wantCalls int
	}{
		{"missing provider id", "", describePayloadForCmd(regionOnlyInstanceID), NoProviderIDCode, 1},
		{"malformed provider id", "web-1", describePayloadForCmd(lifecycleInstanceID), adapter.InvalidInstanceIDCode, 0},
		{"instance not found", lifecycleInstanceID, []byte(`{"Reservations":[]}`), awscli.CodeNotFound, 1},
	}
	for _, tc := range cases {
		for _, verb := range lifecycleVerbs {
			t.Run(tc.name+"/"+verb.name, func(t *testing.T) {
				fx := lifecycleFixture(t, verb.state)
				setFixtureProviderID(t, &fx, tc.id)
				before, err := fx.store.Read(fx.name)
				if err != nil {
					t.Fatal(err)
				}
				r := &lifecycleCaseRunner{describeJSON: tc.describe}
				sink := &recordingSink{}
				deps := lifecycleDeps(fx, sink, r)

				_, err = runCommand(verb.verb(deps), baseArgs(fx.name)...)
				var refusal *actionRefusal
				if !errors.As(err, &refusal) || refusal.refusal.Code != tc.want {
					t.Fatalf("error = %v (%T); want the stable refusal %q", err, err, tc.want)
				}
				if got := exitCode(err); got != ExitFindings {
					t.Errorf("exit code = %d; want %d for a stable refusal", got, ExitFindings)
				}
				if len(sink.Calls) != 0 {
					t.Errorf("a refused billed action wrote %d time(s); want 0", len(sink.Calls))
				}
				if len(r.calls) != tc.wantCalls {
					t.Errorf("runner calls = %d; want %d and no billed call", len(r.calls), tc.wantCalls)
				}
				for _, inv := range r.calls {
					if billedInvocation(inv) {
						t.Errorf("a refusal reached the billed call: %q", inv.Args)
					}
				}
				after, err := fx.store.Read(fx.name)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(before, after) {
					t.Fatalf("a refusal changed the card bytes:\nbefore:\n%s\nafter:\n%s", before, after)
				}
			})
		}
	}
}

// --- JMS-88: R32.2 — a successful billed apply appends one incarnation. ---

// incarnationNewID is the id the adapter below observes: one the fixture card
// does not carry, the shape a card meets when the provider replaced the
// instance behind it.
const incarnationNewID = "i-0000aaaa1111bbbb"

// newProviderIDAdapter is the recording fake with one difference: its
// observation reports a provider id the card does not hold. A start or stop
// cannot otherwise yield a new id without a real create call, and this card
// proves the producer, not the provider.
type newProviderIDAdapter struct {
	*testAdapter
	id string
}

func (a *newProviderIDAdapter) Observe(opt adapter.Options) (adapter.Observation, error) {
	obs, err := a.testAdapter.Observe(opt)
	if err != nil {
		return obs, err
	}
	obs.Facts["provider_id"] = a.id
	return obs, nil
}

func incarnationDeps(fx fixture, sink writeSink, a *newProviderIDAdapter, at string) ActionDeps {
	return ActionDeps{
		Store: fx.store, Sink: sink,
		NewAdapter: func(name, account string, regions []string) (adapter.Adapter, error) { return a, nil },
		At:         at,
	}
}

// decodeIncarnationCard decodes one written card body, so a case reads the
// applied card rather than the bytes it hoped for.
func decodeIncarnationCard(t *testing.T, data []byte, name string) model.Card {
	t.Helper()
	var card model.Card
	if _, findings := yamlio.Decode(name, data, &card); len(findings) != 0 {
		t.Fatalf("applied card does not decode: %v", findings)
	}
	return card
}

// TestBilledApplyAppendsIncarnationOnNewProviderID is R32.2's producer: one
// successful billed start whose observation yields a provider id the card does
// not carry appends exactly one incarnation, numbered 1 (len(existing)+1) and
// carrying that id and nothing else.
func TestBilledApplyAppendsIncarnationOnNewProviderID(t *testing.T) {
	// Both lifecycle verbs share applyPlan's producer, so both are proven.
	verbs := []struct {
		name  string
		verb  func(ActionDeps) *cobra.Command
		state string
	}{
		{"start", NewStartVerb, "stopped"},
		{"stop", NewStopVerb, "active"},
	}
	for _, tc := range verbs {
		t.Run(tc.name, func(t *testing.T) {
			fx := newActionFixture(t, tc.state)
			a := &newProviderIDAdapter{testAdapter: &testAdapter{facts: testFacts()}, id: incarnationNewID}
			sink := &recordingSink{}
			deps := incarnationDeps(fx, sink, a, "2026-12-02T12:00:00Z")

			out, err := runCommand(tc.verb(deps), baseArgs(fx.name)...)
			if err != nil {
				t.Fatalf("plan step: %v", err)
			}
			id := planIDFrom(t, out)
			if len(sink.Calls) != 0 {
				t.Fatalf("plan step wrote %d time(s); want 0", len(sink.Calls))
			}
			if _, err := runCommand(tc.verb(deps), append(baseArgs(fx.name), "--yes", "--plan", id)...); err != nil {
				t.Fatalf("apply step: %v", err)
			}
			if len(sink.Calls) != 1 {
				t.Fatalf("apply wrote %d time(s); want exactly 1", len(sink.Calls))
			}

			card := decodeIncarnationCard(t, sink.Calls[0].Data, fx.name)
			want := []model.Incarnation{{N: 1, ProviderID: incarnationNewID}}
			if !reflect.DeepEqual(card.Incarnations, want) {
				t.Fatalf("incarnations = %+v; want exactly %+v", card.Incarnations, want)
			}
			if !strings.Contains(string(sink.Calls[0].Data), "incarnations:") {
				t.Errorf("applied card has no incarnations block:\n%s", sink.Calls[0].Data)
			}
		})
	}
}

// TestBilledApplySameProviderIDAppendsNoSecondIncarnation is the other side:
// the same apply run twice against the same provider id appends nothing the
// second time, so the incarnation block the card carries is byte-identical
// after the second write. The whole-card bytes are not identical — a billed
// apply appends its own change-log entry by design (A4/R9) — so the claim is
// pinned on the block the producer owns.
func TestBilledApplySameProviderIDAppendsNoSecondIncarnation(t *testing.T) {
	fx := newActionFixture(t, "stopped")
	a := &newProviderIDAdapter{testAdapter: &testAdapter{facts: testFacts()}, id: incarnationNewID}
	sink := &fileSink{root: fx.root}
	deps := incarnationDeps(fx, sink, a, "2026-12-02T12:00:00Z")

	apply := func(label string) {
		t.Helper()
		out, err := runCommand(NewStartVerb(deps), baseArgs(fx.name)...)
		if err != nil {
			t.Fatalf("%s plan step: %v", label, err)
		}
		id := planIDFrom(t, out)
		if _, err := runCommand(NewStartVerb(deps), append(baseArgs(fx.name), "--yes", "--plan", id)...); err != nil {
			t.Fatalf("%s apply step: %v", label, err)
		}
	}

	apply("first")
	first, err := fx.store.Read(fx.name)
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeIncarnationCard(t, first, fx.name).Incarnations; len(got) != 1 || got[0].ProviderID != incarnationNewID {
		t.Fatalf("after the first apply incarnations = %+v; want one entry for %q", got, incarnationNewID)
	}

	apply("second")
	second, err := fx.store.Read(fx.name)
	if err != nil {
		t.Fatal(err)
	}
	card := decodeIncarnationCard(t, second, fx.name)
	if len(card.Incarnations) != 1 {
		t.Fatalf("after the second apply incarnations = %+v; want still one entry", card.Incarnations)
	}
	if got, want := incarnationBlock(second), incarnationBlock(first); got != want {
		t.Fatalf("the incarnation block changed on a repeated id:\nfirst:\n%s\nsecond:\n%s", want, got)
	}
}

// incarnationBlock returns the YAML block an incarnation list renders as: the
// "incarnations:" line and its indented lines, up to the next top-level key.
// It is how a case proves the producer appended nothing without claiming the
// change log's own append never happened.
func incarnationBlock(data []byte) string {
	lines := strings.Split(string(data), "\n")
	start := -1
	for i, line := range lines {
		if line == "incarnations:" {
			start = i
			continue
		}
		if start < 0 {
			continue
		}
		if line != "" && !strings.HasPrefix(line, " ") {
			return strings.Join(lines[start:i], "\n")
		}
	}
	if start < 0 {
		return ""
	}
	return strings.Join(lines[start:], "\n")
}

// TestBilledApplyRefusalAppendsNoIncarnation is R32.2's negative arm: a denied
// read and a plan mismatch both refuse before the sink, so no incarnation is
// appended and the card stays byte-identical.
func TestBilledApplyRefusalAppendsNoIncarnation(t *testing.T) {
	t.Run("denied read", func(t *testing.T) {
		fx := newActionFixture(t, "stopped")
		before, err := fx.store.Read(fx.name)
		if err != nil {
			t.Fatal(err)
		}
		a := &newProviderIDAdapter{testAdapter: &testAdapter{facts: testFacts(), deny: true}, id: incarnationNewID}
		sink := &recordingSink{}
		deps := incarnationDeps(fx, sink, a, "2026-12-02T12:00:00Z")

		_, err = runCommand(NewStartVerb(deps), append(baseArgs(fx.name),
			"--yes", "--plan", strings.Repeat("0", 64))...)
		var refusal *actionRefusal
		if !errors.As(err, &refusal) {
			t.Fatalf("denied read error = %v (%T); want the shared refusal shape", err, err)
		}
		assertNoIncarnationWrite(t, fx, sink, before)
	})

	t.Run("plan mismatch", func(t *testing.T) {
		fx := newActionFixture(t, "stopped")
		before, err := fx.store.Read(fx.name)
		if err != nil {
			t.Fatal(err)
		}
		a := &newProviderIDAdapter{testAdapter: &testAdapter{facts: testFacts()}, id: incarnationNewID}
		sink := &recordingSink{}
		deps := incarnationDeps(fx, sink, a, "2026-12-02T12:00:00Z")

		out, err := runCommand(NewStartVerb(deps), baseArgs(fx.name)...)
		if err != nil {
			t.Fatalf("plan step: %v", err)
		}
		planIDFrom(t, out)
		_, err = runCommand(NewStartVerb(deps), append(baseArgs(fx.name),
			"--yes", "--plan", strings.Repeat("0", 64))...)
		var refusal *actionRefusal
		if !errors.As(err, &refusal) || refusal.refusal.Code != "stale_plan" {
			t.Fatalf("apply error = %v (%T); want the stale_plan refusal", err, err)
		}
		assertNoIncarnationWrite(t, fx, sink, before)
	})
}

// assertNoIncarnationWrite proves a refused apply wrote nothing and left the
// card without any incarnation history.
func assertNoIncarnationWrite(t *testing.T, fx fixture, sink *recordingSink, before []byte) {
	t.Helper()
	if len(sink.Calls) != 0 {
		t.Fatalf("a refused apply wrote %d time(s); want 0", len(sink.Calls))
	}
	after, err := fx.store.Read(fx.name)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("a refused apply changed the card bytes:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if got := decodeIncarnationCard(t, after, fx.name).Incarnations; len(got) != 0 {
		t.Fatalf("a refused apply recorded incarnations %+v; want none", got)
	}
}

// --- JMS-94: a billed plan must name the card's own instance, or refuse. ---

// lifecycleVerbCases is start, stop and destroy. All three bill the provider
// and all three derive their plan id through the one planFor site, so the
// JMS-94 refusal and the JMS-75 has-id contract are proven for the whole
// family rather than for start alone. newDestroyVerbWith is the injected-deps
// spelling of the production verb (destroy_test.go's helper).
var lifecycleVerbCases = []struct {
	name  string
	verb  func(ActionDeps) *cobra.Command
	state string
}{
	{"start", NewStartVerb, "stopped"},
	{"stop", NewStopVerb, "active"},
	{"destroy", newDestroyVerbWith, "active"},
}

// isBilledArgv reports whether one recorded call bills the provider, for all
// three billed verbs. billedInvocation covers start and stop only, so a
// destroy plan assertion that reused it would be vacuous.
func isBilledArgv(inv runner.Invocation) bool {
	for _, arg := range inv.Args {
		switch arg {
		case "start-instances", "stop-instances", "terminate-instances":
			return true
		}
	}
	return false
}

// TestBilledVerbsRefuseNoProviderIDNoPlan is GH #115: a card whose
// observed.provider_id is blank must be refused at the PLAN step with the
// stable PLAN.NO_PROVIDER_ID code, before any plan id is minted. The runner's
// default branch answers the cardless list with the region's only instance —
// the exact mis-binding the owner reproduced — so passing proves the refusal
// does not depend on the observation coming back empty.
func TestBilledVerbsRefuseNoProviderIDNoPlan(t *testing.T) {
	for _, tc := range lifecycleVerbCases {
		t.Run(tc.name, func(t *testing.T) {
			fx := lifecycleFixture(t, tc.state)
			setFixtureProviderID(t, &fx, "")
			before, err := fx.store.Read(fx.name)
			if err != nil {
				t.Fatal(err)
			}
			r := &lifecycleCaseRunner{describeJSON: describePayloadForCmd(lifecycleInstanceID)}
			sink := &recordingSink{}
			deps := lifecycleDeps(fx, sink, r)

			out, err := runCommand(tc.verb(deps), baseArgs(fx.name)...)
			var refusal *actionRefusal
			if !errors.As(err, &refusal) {
				t.Fatalf("plan step error = %v (%T); want the %q refusal", err, err, NoProviderIDCode)
			}
			if refusal.refusal.Code != NoProviderIDCode {
				t.Fatalf("refusal code = %q; want %q", refusal.refusal.Code, NoProviderIDCode)
			}
			if refusal.refusal.Field != "observed.provider_id" {
				t.Errorf("refusal field = %q; want observed.provider_id", refusal.refusal.Field)
			}
			if got := exitCode(err); got != ExitFindings {
				t.Errorf("exit code = %d; want %d for a stable refusal", got, ExitFindings)
			}
			if id := planIDPattern.FindString(out); id != "" {
				t.Errorf("a refused plan printed an id: %q (output %q)", id, out)
			}
			if strings.Contains(out, "0 files written") {
				t.Errorf("a refused plan printed the plan footer: %q", out)
			}
			if !strings.Contains(refusal.refusal.Fix, "james adopt") {
				t.Errorf("fix = %q; want it to name james adopt", refusal.refusal.Fix)
			}
			if !strings.Contains(refusal.refusal.Fix, "james observe "+fx.name) {
				t.Errorf("fix = %q; want it to name 'james observe %s provider_id=…' (set refuses that field)", refusal.refusal.Fix, fx.name)
			}
			if strings.Contains(refusal.refusal.Fix, "james set ") {
				t.Errorf("fix = %q; must not send the operator to `james set`, which refuses observed fields", refusal.refusal.Fix)
			}
			if len(sink.Calls) != 0 {
				t.Errorf("a refused plan wrote %d time(s); want 0", len(sink.Calls))
			}
			for _, inv := range r.calls {
				if isBilledArgv(inv) {
					t.Errorf("a refused plan reached the billed call: %q", inv.Args)
				}
			}
			after, err := fx.store.Read(fx.name)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Fatalf("a refused plan changed the card bytes:\nbefore:\n%s\nafter:\n%s", before, after)
			}
		})
	}
}

// TestBilledVerbsWithProviderIDIssuePlanNamingIt is the other side of JMS-94 and
// keeps JMS-75's contract green: a card that HAS observed.provider_id still
// gets a plan, and the printed plan still names exactly that instance, even
// when a cardless list in the same region would have found a different one.
func TestBilledVerbsWithProviderIDIssuePlanNamingIt(t *testing.T) {
	for _, tc := range lifecycleVerbCases {
		t.Run(tc.name, func(t *testing.T) {
			fx := lifecycleFixture(t, tc.state)
			r := &lifecycleCaseRunner{describeJSON: describePayloadForCmd(lifecycleInstanceID)}
			sink := &recordingSink{}
			deps := lifecycleDeps(fx, sink, r)

			out, err := runCommand(tc.verb(deps), baseArgs(fx.name)...)
			if err != nil {
				t.Fatalf("plan step: %v", err)
			}
			planIDFrom(t, out)
			if !strings.Contains(out, lifecycleInstanceID) {
				t.Errorf("plan output = %q; want it to name the card's instance %q", out, lifecycleInstanceID)
			}
			if strings.Contains(out, regionOnlyInstanceID) {
				t.Errorf("plan output = %q; named the region's only instance", out)
			}
			if strings.Contains(out, NoProviderIDCode) {
				t.Errorf("plan output = %q; a card with an id was refused", out)
			}
			if len(sink.Calls) != 0 {
				t.Errorf("plan step wrote %d time(s); want 0", len(sink.Calls))
			}
			for _, inv := range r.calls {
				if isBilledArgv(inv) {
					t.Errorf("the plan step issued a billed call: %q", inv.Args)
				}
			}
			assertCmdNoListArgv(t, r.calls)
		})
	}
}
