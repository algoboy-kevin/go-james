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
	// RegionAmbiguousCode refuses a destroy whose plan named more than one
	// region: terminate-instances targets exactly one region, and a billed
	// call must never pick one of several for the owner.
	RegionAmbiguousCode = "aws_region_ambiguous"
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
// `aws --profile <resolved account> --region <r> ec2 terminate-instances
// --instance-ids <id> --output json` through the seam, classifies any failure
// into a stable refusal, and on success returns the plan with one proposal:
// observed.state -> destroyed, How = reason.
//
// The argv comes from internal/awscli, the same builder the read and the
// start/stop lifecycle use, so this path cannot drift from them. The region
// is the one the plan id committed to (PlanInputs.Regions); the profile is the
// account the adapter was built with (resolved once by the command layer from
// --account or the store config), never caller text here. A destroy that names
// zero or several regions is refused before any process exists.
func (a *AWS) Destroy(opt Options) (Plan, error) {
	plan, err := a.plan(DestroyOp, opt)
	if err != nil {
		return Plan{}, err
	}
	if !awscli.ValidProfile(strings.TrimSpace(a.Account)) {
		return Plan{}, destroyRefusal(ProfileNameInvalidCode, AccountFlag,
			"the configured AWS account is not a valid profile name",
			"set adapters[].account to a profile named in ~/.aws/config, or pass --account <profile>")
	}

	id := strings.TrimSpace(opt.InstanceID)
	if id == "" {
		return Plan{}, destroyRefusal(ProviderIDRequiredCode, "observed.provider_id",
			"a destroy needs the card's exact provider id",
			"observe the card to record observed.provider_id")
	}

	// One region, taken from the plan's own inputs. The shared builder
	// validates the region and the id shape before any process exists, so a
	// malformed target is refused without ever reaching the provider.
	if len(opt.Regions) == 0 {
		return Plan{}, lifecycleRefusal(RegionRequiredCode)
	}
	if len(opt.Regions) > 1 {
		return Plan{}, destroyRefusal(RegionAmbiguousCode, RegionFlag,
			"a destroy targets exactly one region",
			"print the plan with one --region and apply that exact id")
	}
	argv, buildErr := awscli.TerminateArgvWithProfile(a.Account, opt.Regions[0], id)
	if buildErr != nil {
		return Plan{}, lifecycleRefusal(InvalidInstanceIDCode)
	}

	if a.Runner == nil {
		return plan, nil // dry run: the plan, no process, no card write
	}

	res, runErr := a.Runner.Run(context.Background(), runner.Invocation{
		Program: argv[0], // the fixed literal "aws" from the awscli builder
		Args:    argv[1:],
		Timeout: DestroyTimeout,
		// Stdin stays nil and no environment is supplied: the runner owns
		// both, so no caller value can reach the child through them.
	})
	if runErr != nil {
		timedOut := errors.Is(runErr, context.DeadlineExceeded) || errors.Is(runErr, context.Canceled)
		denial := awscli.Classify("", 0, timedOut, !timedOut)
		// Every classified denial maps onto its stable refusal (refusal.go),
		// so there is no second, hardcoded text to drift from it.
		refusal, _ := RefusalForCall(denial, "")
		return Plan{}, refusal
	}
	if denial := awscli.Classify(string(res.Stderr), res.RC, false, false); denial.Code != "" {
		// The call's own stderr carries the provider's code and message, so
		// a terminate that names a missing instance reports that cause
		// instead of a generic failure (JMS-118, R64).
		refusal, _ := RefusalForCall(denial, string(res.Stderr))
		return Plan{}, refusal
	}
	// The response itself must be verifiable before the destroy is trusted
	// (R47, S13). terminate-instances has validated its stdout since it
	// landed; the gate now lives in one helper shared with describe and the
	// start/stop pair, so no leg can drift back to trusting rc.
	if err := validateStdout("terminate-instances", res.Stdout, res.Stderr, res.RC); err != nil {
		return Plan{}, err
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
