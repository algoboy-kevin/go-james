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
			fx := newActionFixture(t, tc.from)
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

// TestBilledVerbsStillRequireRegion proves the defaulted source does not weaken
// the aws read gate: with no --region the aws adapter still refuses with its
// stable aws_region_required code, before any process runs.
func TestBilledVerbsStillRequireRegion(t *testing.T) {
	fx := fixtureWithAdapter(t, "aws")
	r := &deniedLifecycleRunner{}
	deps := ActionDeps{
		Store: fx.store, Sink: &recordingSink{},
		NewAdapter: func(name, account string, regions []string) (adapter.Adapter, error) {
			return adapter.NewAWSWithRunner(account, regions, r), nil
		},
		At: "2026-12-01T12:00:00Z",
	}

	_, err := runCommand(NewStopVerb(deps), fx.name, "--account", "dev-profile")
	var refusal *actionRefusal
	if !errors.As(err, &refusal) {
		t.Fatalf("error %T = %v; want the aws_region_required refusal", err, err)
	}
	if refusal.refusal.Code != adapter.RegionRequiredCode {
		t.Fatalf("code = %q; want %q", refusal.refusal.Code, adapter.RegionRequiredCode)
	}
	if len(r.calls) != 0 {
		t.Fatalf("runner calls = %d; want 0 before a region exists", len(r.calls))
	}
}
