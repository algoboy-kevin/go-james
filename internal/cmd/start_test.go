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
	"reflect"
	"testing"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/awscli"
	"github.com/algoboy-kevin/go-james/internal/runner"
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
