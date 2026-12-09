// File stdout_test.go: the R47 / S13 acceptance suite for the billed-response
// contract.
//
// One table drives all four AWS calls through their public adapter methods with
// a response a proxy or a broken stream could really produce, so a future leg
// cannot reintroduce the asymmetry that let start/stop believe rc alone. Every
// case injects the fake runner from aws_test.go: no case starts a process,
// reaches AWS or writes a card.
package adapter_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/awscli"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

// interceptedResponse is what rc 0 with an unreadable body looks like: a
// transport answered instead of the EC2 API.
var interceptedResponse = []byte("<html><body>200 OK</body></html>")

// TestBilledCallsRefuseUnverifiableStdout is R47.1–R47.3 in one table: rc 0
// with a body that does not parse refuses bad_json on describe, start, stop
// and terminate. Each refusal returns a zero plan, and the caller writes a card
// only after the adapter succeeds, so the card stays byte-identical
// (internal/cmd/start.go:503 is the single write and it sits behind the error
// return). Removing validateStdout from any one leg turns exactly that row red.
func TestBilledCallsRefuseUnverifiableStdout(t *testing.T) {
	cases := []struct {
		name string
		// results are the scripted responses for the whole call.
		results []runner.Result
		call    func(*adapter.AWS) (adapter.Plan, error)
		// wantCalls is every process the call must have issued: the describe
		// (or the terminate itself) plus, for start/stop, the billed call.
		wantCalls int
	}{
		{
			name:    "describe",
			results: []runner.Result{{RC: 0, Stdout: interceptedResponse}},
			call: func(a *adapter.AWS) (adapter.Plan, error) {
				_, err := a.ObserveInstance(cliOptions(), cliInstanceID)
				return adapter.Plan{}, err
			},
			wantCalls: 1,
		},
		{
			name: "start",
			results: []runner.Result{
				{Stdout: []byte(describePayload)},
				{RC: 0, Stdout: interceptedResponse},
			},
			call:      func(a *adapter.AWS) (adapter.Plan, error) { return a.Start(confirmedOptions()) },
			wantCalls: 2,
		},
		{
			name: "stop",
			results: []runner.Result{
				{Stdout: []byte(describePayload)},
				{RC: 0, Stdout: interceptedResponse},
			},
			call:      func(a *adapter.AWS) (adapter.Plan, error) { return a.Stop(confirmedOptions()) },
			wantCalls: 2,
		},
		{
			name:    "terminate",
			results: []runner.Result{{RC: 0, Stdout: interceptedResponse}},
			call: func(a *adapter.AWS) (adapter.Plan, error) {
				return a.Destroy(destroyOptions(cliInstanceID, "retired"))
			},
			wantCalls: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeRunner{results: tc.results}
			a := adapter.NewAWSWithRunner(awscli.Profile, []string{"us-east-1"}, fake)

			plan, err := tc.call(a)
			var refusal adapter.Refusal
			if !errors.As(err, &refusal) {
				t.Fatalf("%s error = %v (%T); want an adapter.Refusal", tc.name, err, err)
			}
			if refusal.Code != awscli.CodeBadJSON {
				t.Errorf("%s refusal code = %q; want the shared %q", tc.name, refusal.Code, awscli.CodeBadJSON)
			}
			if plan.ID != "" || plan.Operation != "" || len(plan.Proposals) != 0 {
				t.Errorf("%s returned a usable plan after a refusal: %+v", tc.name, plan)
			}
			if len(fake.calls) != tc.wantCalls {
				t.Errorf("%s runner calls = %d; want %d (the refused attempt, never a retry)",
					tc.name, len(fake.calls), tc.wantCalls)
			}
		})
	}
}

// TestStartStopRefusalStderrErrorLine proves the third leg of the rule: rc 0
// and a body that happens to parse are still not trusted when the transport
// printed an error line. awscli.Classify finds no marker text there and sees rc
// 0, so only the stdout gate can refuse it.
func TestStartStopRefusalStderrErrorLine(t *testing.T) {
	for _, verb := range []struct {
		name string
		call func(*adapter.AWS, adapter.Options) (adapter.Plan, error)
	}{
		{"start", func(a *adapter.AWS, o adapter.Options) (adapter.Plan, error) { return a.Start(o) }},
		{"stop", func(a *adapter.AWS, o adapter.Options) (adapter.Plan, error) { return a.Stop(o) }},
	} {
		t.Run(verb.name, func(t *testing.T) {
			fake := &fakeRunner{results: []runner.Result{
				{Stdout: []byte(describePayload)},
				{RC: 0, Stdout: []byte(`{"StartInstances":[]}`),
					Stderr: []byte("Error: the connection was intercepted before the API call\n")},
			}}
			a := adapter.NewAWSWithRunner(awscli.Profile, []string{"us-east-1"}, fake)

			plan, err := verb.call(a, confirmedOptions())
			var refusal adapter.Refusal
			if !errors.As(err, &refusal) || refusal.Code != awscli.CodeBadJSON {
				t.Fatalf("%s error = %v; want the shared %q", verb.name, err, awscli.CodeBadJSON)
			}
			if plan.ID != "" {
				t.Errorf("%s returned plan id %q after a refusal", verb.name, plan.ID)
			}
		})
	}
}

// TestStartStopRefusalSaysUnknownAndNamesTheCall is R47.4. A bad_json refusal
// reports that james could not verify the call — never that the instance
// failed — names the AWS call to run by hand, and points the fix at observe.
func TestStartStopRefusalSaysUnknownAndNamesTheCall(t *testing.T) {
	for _, verb := range []struct {
		name string
		call func(*adapter.AWS, adapter.Options) (adapter.Plan, error)
	}{
		{"start", func(a *adapter.AWS, o adapter.Options) (adapter.Plan, error) { return a.Start(o) }},
		{"stop", func(a *adapter.AWS, o adapter.Options) (adapter.Plan, error) { return a.Stop(o) }},
	} {
		t.Run(verb.name, func(t *testing.T) {
			fake := &fakeRunner{results: []runner.Result{
				{Stdout: []byte(describePayload)},
				{RC: 0, Stdout: interceptedResponse},
			}}
			a := adapter.NewAWSWithRunner(awscli.Profile, []string{"us-east-1"}, fake)

			_, err := verb.call(a, confirmedOptions())
			var refusal adapter.Refusal
			if !errors.As(err, &refusal) {
				t.Fatalf("%s error = %v (%T); want an adapter.Refusal", verb.name, err, err)
			}
			text := strings.ToLower(refusal.Message + " " + refusal.Fix + " " + err.Error())
			if !strings.Contains(text, "unknown") {
				t.Errorf("%s refusal does not say the state is unknown: %q", verb.name, refusal.Message)
			}
			if !strings.Contains(text, "describe-instances") {
				t.Errorf("%s refusal does not name the AWS call to run by hand: %q", verb.name, refusal.Message)
			}
			if !strings.Contains(text, "james observe") {
				t.Errorf("%s fix does not point at james observe: %q", verb.name, refusal.Fix)
			}
			for _, claim := range []string{"failed", "did not start", "did not stop", "could not start", "could not stop"} {
				if strings.Contains(text, claim) {
					t.Errorf("%s refusal claims %q; a refusal means james could not verify the call: %q", verb.name, claim, text)
				}
			}
		})
	}
}

// TestRefusalDoesNotConsumeThePlanID is R47.2's second half. Plans are
// ephemeral and an id is only spent by a successful apply, so the same id the
// refused attempt carried still applies once the CLI answers properly.
func TestRefusalDoesNotConsumeThePlanID(t *testing.T) {
	fake := &fakeRunner{results: []runner.Result{
		{Stdout: []byte(describePayload)},
		{RC: 0, Stdout: interceptedResponse},
		{Stdout: []byte(describePayload)},
		{RC: 0, Stdout: []byte(`{"StartInstances":[]}`)},
	}}
	a := adapter.NewAWSWithRunner(awscli.Profile, []string{"us-east-1"}, fake)

	opt := confirmedOptions()
	if _, err := a.Start(opt); err == nil {
		t.Fatal("the intercepted start was accepted")
	}
	plan, err := a.Start(opt) // same plan id, same adapter
	if err != nil {
		t.Fatalf("the re-run of the refused plan id was refused: %v", err)
	}
	if plan.ID != opt.PlanID {
		t.Errorf("plan id = %q; want the same unconsumed id %q", plan.ID, opt.PlanID)
	}
}

// TestSuccessfulStartStopAddsNoFields is R47.5. A reply that parses returns the
// gated plan unchanged: no proposals, no field taken from the transition reply
// (a start answers CurrentState.Name "pending", a state the card model does not
// have). The card's state stays what observe saw, so the command layer's
// mutation is the same one v1.5.0 performed.
func TestSuccessfulStartStopAddsNoFields(t *testing.T) {
	const transitionReply = `{"StartInstances":[{"InstanceId":"i-0123456789abcdef0",` +
		`"CurrentState":{"Code":0,"Name":"pending"},"PreviousState":{"Code":80,"Name":"stopped"}}]}`
	for _, verb := range []struct {
		name string
		call func(*adapter.AWS, adapter.Options) (adapter.Plan, error)
	}{
		{"start", func(a *adapter.AWS, o adapter.Options) (adapter.Plan, error) { return a.Start(o) }},
		{"stop", func(a *adapter.AWS, o adapter.Options) (adapter.Plan, error) { return a.Stop(o) }},
	} {
		t.Run(verb.name, func(t *testing.T) {
			fake := &fakeRunner{results: []runner.Result{
				{Stdout: []byte(describePayload)},
				{RC: 0, Stdout: []byte(transitionReply)},
			}}
			a := adapter.NewAWSWithRunner(awscli.Profile, []string{"us-east-1"}, fake)

			plan, err := verb.call(a, confirmedOptions())
			if err != nil {
				t.Fatalf("%s: %v", verb.name, err)
			}
			if plan.ID != "plan-abc123" || plan.Operation != verb.name {
				t.Errorf("plan = %+v; want the gated id and operation %q", plan, verb.name)
			}
			if len(plan.Proposals) != 0 {
				t.Fatalf("%s returned %d proposals; a billed call must add no field: %+v",
					verb.name, len(plan.Proposals), plan.Proposals)
			}
			for _, proposal := range plan.Proposals {
				if strings.Contains(proposal.To, "pending") {
					t.Errorf("%s wrote a transition state onto the plan: %+v", verb.name, proposal)
				}
			}
			if len(fake.calls) != 2 {
				t.Errorf("%s runner calls = %d; want 2 (describe then the billed call)", verb.name, len(fake.calls))
			}
		})
	}
}
