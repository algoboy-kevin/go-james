// File aws_probe_test.go: the real-call probe is exercised through the same
// fake process seam as every other adapter read. No case starts aws.
package adapter_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

// dryRunDenied is the AWS CLI answer to a dry run the principal may not make.
const dryRunDenied = `An error occurred (UnauthorizedOperation) when calling the StartInstances operation: You are not authorized to perform this operation.`

// dryRunAllowed is the AWS CLI answer to a permitted dry run. The CLI exits
// non-zero with this JSON on stderr, which is why classification reads text.
const dryRunAllowed = `An error occurred (DryRunOperation) when calling the StartInstances operation: Request would have succeeded, but DryRun flag is set.`

func probeScope() gates.ProbeScope {
	return gates.ProbeScope{Account: "prod", Region: "us-east-1", InstanceID: cliInstanceID}
}

// TestAWSProberStartArgv proves the probe is the real least-privilege call:
// the exact start-instances dry run, and describe-volumes --max-items 1.
func TestAWSProberStartArgv(t *testing.T) {
	f := &fakeRunner{results: []runner.Result{
		{RC: 255, Stderr: []byte(dryRunAllowed)},
		{RC: 0, Stdout: []byte(`{"Reservations":[]}`)},
		{RC: 0, Stdout: []byte(`{"Volumes":[]}`)},
	}}
	result, err := adapter.NewAWSProber(f).Probe("start", probeScope())
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if len(f.calls) != 3 {
		t.Fatalf("probe calls = %d, want 3 (start, describe-instances, describe-volumes)", len(f.calls))
	}
	if f.calls[0].Program != "aws" {
		t.Errorf("program = %q, want aws", f.calls[0].Program)
	}
	start := strings.Join(f.calls[0].Args, " ")
	for _, want := range []string{"ec2 start-instances", "--instance-ids " + cliInstanceID, "--dry-run", "--output json"} {
		if !strings.Contains(start, want) {
			t.Errorf("start dry-run argv %q is missing %q", start, want)
		}
	}
	volumes := strings.Join(f.calls[2].Args, " ")
	if !strings.Contains(volumes, "ec2 describe-volumes") || !strings.Contains(volumes, "--max-items 1") {
		t.Errorf("describe-volumes argv %q is not the least-privilege read", volumes)
	}
	if len(result.Outcomes) != 3 {
		t.Fatalf("outcomes = %+v", result.Outcomes)
	}
	for _, outcome := range result.Outcomes {
		if outcome.Denied {
			t.Errorf("%s was reported denied on a permitted probe", outcome.Action)
		}
		if outcome.How == "" {
			t.Errorf("%s has no recorded command", outcome.Action)
		}
	}
}

// TestAWSProberClassifies proves the three answers: permitted, denied and
// "authorized but the resource was wrong", which is not a denial.
func TestAWSProberClassifies(t *testing.T) {
	cases := []struct {
		name   string
		answer string
		rc     int
		denied bool
	}{
		{"dry run allowed", dryRunAllowed, 255, false},
		{"unauthorized", dryRunDenied, 255, true},
		{"access denied", `An error occurred (AccessDenied) when calling the StartInstances operation`, 255, true},
		{"missing instance", `An error occurred (InvalidInstanceID.NotFound) when calling the StartInstances operation`, 255, false},
		{"invalid image", `An error occurred (InvalidAMIID.NotFound) when calling the RunInstances operation`, 255, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeRunner{results: []runner.Result{
				{RC: tc.rc, Stderr: []byte(tc.answer)},
				{RC: 0, Stdout: []byte(`{}`)},
				{RC: 0, Stdout: []byte(`{}`)},
			}}
			result, err := adapter.NewAWSProber(f).Probe("start", probeScope())
			if err != nil {
				t.Fatalf("Probe: %v", err)
			}
			if got := result.Outcomes[0].Denied; got != tc.denied {
				t.Errorf("StartInstances denied = %v, want %v", got, tc.denied)
			}
		})
	}
}

// TestAWSProberOptionalDenial proves a refused disk probe is a denied
// OPTIONAL outcome, which is what gates types as POLICY.PARTIAL.
func TestAWSProberOptionalDenial(t *testing.T) {
	f := &fakeRunner{results: []runner.Result{
		{RC: 255, Stderr: []byte(dryRunAllowed)},
		{RC: 0, Stdout: []byte(`{}`)},
		{RC: 255, Stderr: []byte(`An error occurred (UnauthorizedOperation) when calling the DescribeVolumes operation`)},
	}}
	result, err := adapter.NewAWSProber(f).Probe("start", probeScope())
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	volumes := result.Outcomes[2]
	if volumes.Action != "ec2:DescribeVolumes" || !volumes.Optional || !volumes.Denied {
		t.Errorf("volumes outcome = %+v, want a denied optional ec2:DescribeVolumes", volumes)
	}
	if !gates.VolumesDenied(result) {
		t.Error("VolumesDenied = false")
	}
	if got := gates.PreflightFindings("web-1", result, false); len(got) != 1 || got[0].Code != gates.PolicyPartialCode {
		t.Errorf("findings = %+v, want one POLICY.PARTIAL", got)
	}
}

// TestAWSProberRefusesBadScope proves no argv exists for a profile that is not
// a profile name or a scope with no region.
func TestAWSProberRefusesBadScope(t *testing.T) {
	f := &fakeRunner{}
	if _, err := adapter.NewAWSProber(f).Probe("start", gates.ProbeScope{Account: "bad profile", Region: "us-east-1"}); err == nil {
		t.Fatal("probe accepted a profile that is not a profile name")
	}
	if _, err := adapter.NewAWSProber(f).Probe("start", gates.ProbeScope{Account: "prod"}); err == nil {
		t.Fatal("probe accepted a scope with no region")
	}
	if len(f.calls) != 0 {
		t.Errorf("a refused scope still started %d process(es)", len(f.calls))
	}
}

// TestAWSProberNeedsARunner is R41.6's guarantee: without the injected seam
// the probe cannot run, so a test can never reach AWS by accident.
func TestAWSProberNeedsARunner(t *testing.T) {
	if _, err := adapter.NewAWSProber(nil).Probe("start", probeScope()); err == nil {
		t.Fatal("a prober with no runner returned a result")
	}
	var nilProber *adapter.AWSProber
	if _, err := nilProber.Probe("start", probeScope()); err == nil {
		t.Fatal("a nil prober returned a result")
	}
}

// TestAWSProberTransportErrorIsNotADenial proves a call that could not run is
// an error, not a guessed POLICY.MISSING.
func TestAWSProberTransportErrorIsNotADenial(t *testing.T) {
	f := &fakeRunner{errs: []error{errors.New("runner: cannot execute aws")}}
	if _, err := adapter.NewAWSProber(f).Probe("start", probeScope()); err == nil {
		t.Fatal("a transport failure was reported as a probe result")
	}
}
