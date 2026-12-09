// File aws_probe.go: the permission preflight probe (R41, S10).
//
// The probe is the real least-privilege call, never iam:SimulatePrincipalPolicy:
// a simulated answer needs its own permission and can say yes where the real
// call says no. Each probe runs through the single process seam
// (internal/runner), so tests inject FakeRunner and no suite touches AWS.
//
// Outcomes are deliberately simple. A DryRunOperation answer means the
// principal holds the action; UnauthorizedOperation means it does not; any
// other EC2 error (InvalidInstanceID.NotFound, InvalidAMIID, ...) means the
// request passed authorization and only the resource or parameter was wrong,
// which is not a permission denial. describe-volumes succeeds with rc 0 when
// permitted and carries the same permission markers when refused.
package adapter

import (
	"context"
	"fmt"
	"strings"

	"github.com/algoboy-kevin/go-james/internal/awscli"
	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

// probeImageID and probeInstanceType are the AMI and type a RunInstances
// dry-run names. A dry run authorizes before it validates the resource, so
// any syntactically valid pair proves the permission; it launches nothing.
const (
	probeImageID      = "ami-0abcdef1234567890"
	probeInstanceType = "t3.micro"
)

// AWSProber proves AWS EC2 permissions with the real call. A nil Runner keeps
// it unable to probe: a test that forgets to inject one fails loudly rather
// than opening a socket.
type AWSProber struct{ Runner runner.Runner }

var _ gates.Prober = (*AWSProber)(nil)

// NewAWSProber returns the production prober behind r. Tests pass a fake.
func NewAWSProber(r runner.Runner) *AWSProber { return &AWSProber{Runner: r} }

// Probe exercises every permission one verb needs in scope, in the order the
// gates table lists them. It returns the evidence (action, optional flag,
// denial, exact command) and never decides the finding: the gates contract
// types a denial as POLICY.MISSING or POLICY.PARTIAL. The probe set is
// gates.RequiredActions: the policy set for a billed verb, and the launch set
// for `create`, which preflight probes on a draft even though james does not
// implement it (R53, S17 §1).
func (p *AWSProber) Probe(verb string, scope gates.ProbeScope) (gates.ProbeResult, error) {
	required, ok := gates.RequiredActions(verb)
	if !ok {
		return gates.ProbeResult{}, fmt.Errorf("probe: verb %q has no permission contract", verb)
	}
	if p == nil || p.Runner == nil {
		return gates.ProbeResult{}, fmt.Errorf("probe: no runner is wired")
	}
	if !awscli.ValidProfile(strings.TrimSpace(scope.Account)) {
		return gates.ProbeResult{}, Refusal{
			Code:    ProfileNameInvalidCode,
			Field:   AccountFlag,
			Message: "the card's account is not a valid AWS profile name",
			Fix:     "record the profile the card was created with, or pass --account <profile>",
		}
	}
	if strings.TrimSpace(scope.Region) == "" {
		return gates.ProbeResult{}, Refusal{
			Code:    RegionRequiredCode,
			Field:   RegionFlag,
			Message: "a permission probe needs the card's region",
			Fix:     "record the card's creation region with 'james adopt', or pass --region <id>",
		}
	}

	result := gates.ProbeResult{Verb: verb, Scope: scope}
	for _, permission := range required {
		argv, err := probeArgv(scope, permission.Action)
		if err != nil {
			// No argv exists for this card (an action that needs an instance
			// and has none). That is not a denial: the plan refuses earlier
			// for a card with no provider id, and check skips such a card.
			return gates.ProbeResult{}, err
		}
		res, runErr := p.Runner.Run(context.Background(), runner.Invocation{
			Program: argv[0],
			Args:    argv[1:],
		})
		how := strings.Join(argv, " ")
		if runErr != nil {
			// A probe that could not run proves nothing. Reporting it as a
			// denial would be a guessed finding; the caller refuses the plan
			// instead of claiming a permission is missing.
			return gates.ProbeResult{}, fmt.Errorf("probe %s: %w", permission.Action, runErr)
		}
		result.Outcomes = append(result.Outcomes, gates.ProbeOutcome{
			Action:   permission.Action,
			Optional: permission.Optional,
			Denied:   probeDenied(res),
			How:      how,
		})
	}
	return result, nil
}

// probeArgv builds the exact least-privilege argv for one action. Profile and
// region precede the service, and --output json is last, matching
// internal/awscli. The argv is a list: no shell, and no caller text can choose
// the program.
func probeArgv(scope gates.ProbeScope, action string) ([]string, error) {
	base := []string{
		"aws", "--profile", strings.TrimSpace(scope.Account),
		"--region", strings.TrimSpace(scope.Region), "ec2",
	}
	switch action {
	case "ec2:DescribeVolumes":
		// The disk read: cheap, side-effect free, and one item is enough to
		// prove the permission (S10 §3).
		return append(base, "describe-volumes", "--max-items", "1", "--output", "json"), nil
	case "ec2:DescribeInstances":
		return append(base, "describe-instances", "--max-items", "1", "--output", "json"), nil
	case "ec2:StartInstances":
		return probeInstanceArgv(base, "start-instances", scope.InstanceID)
	case "ec2:StopInstances":
		return probeInstanceArgv(base, "stop-instances", scope.InstanceID)
	case "ec2:TerminateInstances":
		return probeInstanceArgv(base, "terminate-instances", scope.InstanceID)
	case "ec2:RunInstances":
		// The create action (not implemented today). The dry run proves
		// RunInstances without launching anything.
		return append(base, "run-instances", "--dry-run",
			"--image-id", probeImageID, "--instance-type", probeInstanceType,
			"--output", "json"), nil
	}
	return nil, fmt.Errorf("probe: action %q has no argv", action)
}

// probeInstanceArgv is one instance action under --dry-run. The instance id
// must have the documented EC2 shape before it becomes argv (OPS-24); no argv
// exists for anything else.
func probeInstanceArgv(base []string, call, id string) ([]string, error) {
	if !awscli.ValidInstanceID(strings.TrimSpace(id)) {
		return nil, fmt.Errorf("probe: %s needs an EC2 instance id", call)
	}
	return append(base, call, "--instance-ids", strings.TrimSpace(id),
		"--dry-run", "--output", "json"), nil
}

// probeDenied classifies one finished call. DryRunOperation is the permitted
// answer to a dry run; the permission markers are the refused one. Anything
// else (a missing instance, an invalid AMI, a parameter error) means the
// request passed authorization, so it is not a denial. The text is never
// echoed: it can carry account detail.
func probeDenied(res runner.Result) bool {
	text := string(res.Stderr) + "\n" + string(res.Stdout)
	if strings.Contains(text, "DryRunOperation") {
		return false
	}
	for _, marker := range []string{
		"UnauthorizedOperation",
		"AccessDenied",
		"AuthFailure",
		"UnauthorizedAccess",
		"OptInRequired",
		"not authorized to perform",
	} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}
