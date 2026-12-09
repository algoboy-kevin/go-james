// File provider_cause_test.go: R64.3 — text and --json render one sentence for
// the same provider failure.
//
// R64.1 and R64.2 are proved on the refusal itself in
// internal/adapter/refusal_cause_test.go. This file proves the last step: the
// two surfaces print that refusal identically, so an operator reading stderr
// and a script reading the envelope see the same cause and the same fix.
package cmd

import (
	"context"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/awscli"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

// causeAdapter is the armed provider: it returns one error carrying a
// classified failure and the provider's own cause, so no test here spawns a
// process or reaches a socket.
type causeAdapter struct{ err error }

var _ adapter.Adapter = causeAdapter{}

func (a causeAdapter) Contract() adapter.Contract { return adapter.Shared() }

func (a causeAdapter) Observe(adapter.Options) (adapter.Observation, error) {
	return adapter.Observation{}, a.err
}

func (a causeAdapter) Propose(adapter.Options) ([]adapter.Proposal, error) {
	return nil, a.err
}

func (a causeAdapter) Start(adapter.Options) (adapter.Plan, error) {
	return adapter.Plan{}, a.err
}

func (a causeAdapter) Stop(adapter.Options) (adapter.Plan, error) {
	return adapter.Plan{}, a.err
}

func (a causeAdapter) Destroy(adapter.Options) (adapter.Plan, error) {
	return adapter.Plan{}, a.err
}

// causeDeps wires the fixture store to the armed adapter. The sink is never
// reached: a refused plan writes nothing.
func causeDeps(t *testing.T, fx fixture, err error) ActionDeps {
	t.Helper()
	return ActionDeps{
		Store: fx.store,
		Sink:  &recordingSink{},
		NewAdapter: func(name, account string, regions []string) (adapter.Adapter, error) {
			return causeAdapter{err: err}, nil
		},
		At: "2026-12-01T12:00:00Z",
	}
}

// missRunner answers every describe with one canned result.
type missRunner struct{}

func (missRunner) Run(_ context.Context, _ runner.Invocation) (runner.Result, error) {
	return runner.Result{
		RC: 255,
		Stderr: []byte("An error occurred (InvalidInstanceID.NotFound) when calling the " +
			"DescribeInstances operation: The instance ID 'i-0123abcd' does not exist"),
	}, nil
}

// textSentence is the one sentence the text surface printed: the first stderr
// line with its "james:" prefix removed. It fails when no line was printed.
func textSentence(t *testing.T, stderr string) string {
	t.Helper()
	line, _, _ := strings.Cut(strings.TrimSpace(stderr), "\n")
	const prefix = "james: "
	if !strings.HasPrefix(line, prefix) {
		t.Fatalf("stderr = %q, want a line beginning %q", stderr, prefix)
	}
	return strings.TrimPrefix(line, prefix)
}

// textFix is the fix line the text surface printed, or "" when it printed none.
func textFix(stderr string) string {
	for _, line := range strings.Split(stderr, "\n") {
		if strings.HasPrefix(line, "fix: ") {
			return strings.TrimPrefix(line, "fix: ")
		}
	}
	return ""
}

// TestProviderFailureRendersOneSentence is R64.3 for a classified failure that
// carries the provider's cause: the sentence after "james:" is the envelope's
// error.message, the fix line is the envelope's error.fix, and the stable code
// is unchanged.
func TestProviderFailureRendersOneSentence(t *testing.T) {
	cause := adapter.CLIError{
		Code:            awscli.CodeGeneric,
		ProviderCode:    "InvalidInstanceID.NotFound",
		ProviderMessage: "The instance ID 'i-0123abcd' does not exist",
	}
	fx := newActionFixture(t, "active")

	code, textOut, stderr := runExecute(t, standAlone(t, newPlanVerbWith(causeDeps(t, fx, cause))),
		"plan", "start", "jms-1")
	if code != ExitUsage {
		t.Fatalf("text exit = %d, want %d", code, ExitUsage)
	}
	if textOut != "" {
		t.Errorf("text stdout = %q, want empty", textOut)
	}

	jsonCode, stdout, _ := runExecute(t, standAlone(t, newPlanVerbWith(causeDeps(t, fx, cause))),
		"plan", "start", "jms-1", "--json")
	if jsonCode != ExitUsage {
		t.Fatalf("json exit = %d, want %d", jsonCode, ExitUsage)
	}
	finding := decodeOneEnvelope(t, "plan start", stdout)

	sentence := textSentence(t, stderr)
	if finding.Message != sentence {
		t.Errorf("text sentence = %q, --json message = %q; want the same sentence", sentence, finding.Message)
	}
	if want := "aws_failed: InvalidInstanceID.NotFound — The instance ID 'i-0123abcd' does not exist"; sentence != want {
		t.Errorf("sentence = %q, want %q", sentence, want)
	}
	if finding.Code != awscli.CodeGeneric {
		t.Errorf("envelope code = %q, want the unchanged stable %q", finding.Code, awscli.CodeGeneric)
	}
	if fix := textFix(stderr); fix != finding.Fix {
		t.Errorf("text fix = %q, --json fix = %q; want the same fix", fix, finding.Fix)
	}
	if strings.Contains(finding.Fix, "retry") {
		t.Errorf("fix = %q; a missing instance cannot be retried into existence", finding.Fix)
	}
	if strings.Contains(finding.Fix, "james --help") {
		t.Errorf("fix = %q; the generic help line is the defect R64 names", finding.Fix)
	}
}

// TestInstanceMissRendersOneSentence is R64.3 on the command the requirement
// was opened for: `james plan start <card>` against a card whose instance does
// not exist. The read path carries the provider's cause into the refusal, so
// both surfaces print `aws_not_found: InvalidInstanceID.NotFound — …`.
func TestInstanceMissRendersOneSentence(t *testing.T) {
	fx := lifecycleFixture(t, "active")
	deps := ActionDeps{
		Store: fx.store,
		Sink:  &recordingSink{},
		NewAdapter: func(name, account string, regions []string) (adapter.Adapter, error) {
			return adapter.NewAWSWithRunner(account, regions, missRunner{}), nil
		},
		At: "2026-12-01T12:00:00Z",
	}
	args := []string{"plan", "start", "jms-1", "--how", "aws ec2 describe-instances"}

	code, _, stderr := runExecute(t, standAlone(t, newPlanVerbWith(deps)), args...)
	if code != ExitFindings {
		t.Fatalf("text exit = %d, want %d", code, ExitFindings)
	}

	jsonArgs := append(append([]string{}, args...), "--json")
	jsonCode, stdout, _ := runExecute(t, standAlone(t, newPlanVerbWith(deps)), jsonArgs...)
	if jsonCode != ExitFindings {
		t.Fatalf("json exit = %d, want %d", jsonCode, ExitFindings)
	}
	finding := decodeOneEnvelope(t, "plan start", stdout)

	sentence := textSentence(t, stderr)
	if finding.Message != sentence {
		t.Errorf("text sentence = %q, --json message = %q; want the same sentence", sentence, finding.Message)
	}
	want := "aws_not_found: InvalidInstanceID.NotFound — The instance ID 'i-0123abcd' does not exist"
	if sentence != want {
		t.Errorf("sentence = %q, want %q", sentence, want)
	}
	if finding.Code != awscli.CodeNotFound {
		t.Errorf("envelope code = %q, want the unchanged stable %q", finding.Code, awscli.CodeNotFound)
	}
	if fix := textFix(stderr); fix != finding.Fix {
		t.Errorf("text fix = %q, --json fix = %q; want the same fix", fix, finding.Fix)
	}
	if !strings.Contains(finding.Fix, "james sync") {
		t.Errorf("fix = %q; want the repair a miss implies (james sync / adopt --existing)", finding.Fix)
	}
	if strings.Contains(finding.Fix, "retry") {
		t.Errorf("fix = %q; a missing instance cannot be retried into existence", finding.Fix)
	}
}
