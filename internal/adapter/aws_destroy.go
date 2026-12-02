// File aws_destroy.go: the real, plan-gated terminate-instances path of the
// AWS adapter (owner ruling 2, design T9).
//
// Destroy is the only operation that may bill an EC2 termination. The plan
// gate is enforced by a.plan/Validate before any argv is built and before any
// process is run. The target is the exact provider id carried in Options,
// which the command layer copies from the card's observed.provider_id; no
// describe-and-first-instance shortcut can substitute another machine. The
// single process seam is runner.Runner, so a unit test injects a fake and no
// process or network is reached. A classified refusal is returned as a stable
// Refusal; this file never writes a card.
package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/algoboy-kevin/go-james/internal/awscli"
	"github.com/algoboy-kevin/go-james/internal/propose"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

// Additive stable refusal codes. They are fixed strings: an owner or a viewer
// may key on them, so they are never renamed or removed.
const (
	ProviderIDRequiredCode = "provider_id_required"
	ReasonRequiredCode     = "reason_required"
)

// DestroyTimeout is the fixed deadline of the one terminate-instances call.
const DestroyTimeout = 60 * time.Second

// destroyStateField is the one card field a successful destroy changes.
const destroyStateField = "observed.state"

// destroyRefusal builds a fixed refusal. No caller value is echoed: a provider
// id, a reason, stderr and the environment never appear in an error string.
func destroyRefusal(code, field, message, fix string) Refusal {
	return Refusal{Code: code, Field: field, Message: message, Fix: fix}
}

// Destroy is the real terminate path. With a nil Runner it is a dry run that
// returns the plan alone. With a Runner it issues exactly one
// `aws ec2 terminate-instances --instance-ids <id> --output json` through the
// seam, classifies any failure into a stable refusal, and on success returns
// the plan with one proposal: observed.state -> destroyed, How = reason.
func (a *AWS) Destroy(opt Options) (Plan, error) {
	plan, err := a.plan(DestroyOp, opt)
	if err != nil {
		return Plan{}, err
	}

	id := strings.TrimSpace(opt.InstanceID)
	if id == "" {
		return Plan{}, destroyRefusal(ProviderIDRequiredCode, "observed.provider_id",
			"a destroy needs the card's exact provider id",
			"observe the card to record observed.provider_id")
	}

	if a.Runner == nil {
		return plan, nil // dry run: the plan, no process, no card write
	}

	// Fixed argv. The provider id is one argv element, never a shell string;
	// no profile, region or other caller text is added to target a machine.
	argv := []string{"aws", "ec2", "terminate-instances", "--instance-ids", id, "--output", "json"}
	res, runErr := a.Runner.Run(context.Background(), runner.Invocation{
		Program: "aws",
		Args:    argv[1:],
		Timeout: DestroyTimeout,
		// Stdin stays nil and no environment is supplied: the runner owns
		// both, so no caller value can reach the child through them.
	})
	if runErr != nil {
		timedOut := errors.Is(runErr, context.DeadlineExceeded) || errors.Is(runErr, context.Canceled)
		denial := awscli.Classify("", 0, timedOut, !timedOut)
		if refusal, ok := RefusalForDenial(denial); ok {
			return Plan{}, refusal
		}
		return Plan{}, destroyRefusal(denial.Code, "aws", "the AWS CLI call failed", "retry; no card was changed")
	}
	if denial := awscli.Classify(string(res.Stderr), res.RC, false, false); denial.Code != "" {
		if refusal, ok := RefusalForDenial(denial); ok {
			return Plan{}, refusal
		}
		return Plan{}, destroyRefusal(denial.Code, "aws", "the AWS CLI call failed", "retry; no card was changed")
	}
	if !json.Valid(res.Stdout) {
		refusal, _ := RefusalForDenial(awscli.BadJSONDenial())
		return Plan{}, refusal
	}

	reason := strings.TrimSpace(opt.Reason)
	if reason == "" {
		reason = "destroyed"
	}
	plan.Proposals = []Proposal{{Change: propose.Change{
		Field: destroyStateField,
		To:    "destroyed",
		How:   reason,
	}}}
	return plan, nil
}

// Destroy on DigitalOcean is a stable not_implemented refusal: this wave has
// no Droplet terminate path. Defining it here keeps digitalocean.go untouched
// while the widened Adapter interface stays complete. It writes nothing.
func (d *DigitalOcean) Destroy(opt Options) (Plan, error) {
	return Plan{}, destroyRefusal("not_implemented", "adapter",
		"destroy is not implemented for digitalocean",
		"use the AWS adapter for a real terminate-instances destroy")
}
