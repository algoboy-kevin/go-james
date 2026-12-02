// File aws_lifecycle.go: the real billed start/stop path of the AWS adapter.
//
// Start and Stop are declared in aws.go because they are two of the four
// contract methods; this file owns the machinery they call when a Runner is
// injected. The plan gate stays in aws.go's plan()/Validate: no argv is ever
// built and no process is ever run until the exact printed plan id and --yes
// are both present. The describe that resolves the instance id and the billed
// call itself both go through the single runner seam, so a test injects a
// fake and no unit test starts a process or reaches AWS. Every classified
// provider refusal becomes a stable Refusal; nothing here writes a card.
package adapter

import (
	"context"
	"errors"
	"strings"

	"github.com/algoboy-kevin/go-james/internal/awscli"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

// LifecycleAmbiguousCode is the stable code for a billed call that cannot pick
// one instance because the account holds more than one. It is additive to the
// shared refusal codes and never changes.
const LifecycleAmbiguousCode = "aws_instance_ambiguous"

// LiveSmokeGate names the owner-authorized gate for a real start/stop smoke on
// the default profile. It is deliberately not exercised by any automated
// test: unit tests always inject a fake runner, and no live permission result
// is claimed here (design ruling 4, decision 8).
const LiveSmokeGate = "JMS-43-LIVE-SMOKE-OWNER-AUTHORIZED"

// lifecycleRefusal maps a stable awscli code onto a Refusal. Messages and fix
// lines are fixed text: stderr, argv and environment values are never echoed,
// so no credential-shaped text can reach a card or a report.
func lifecycleRefusal(code string) Refusal {
	switch code {
	case awscli.CodePermission:
		return Refusal{Code: code, Field: AccountFlag,
			Message: "the AWS profile refused the billed action",
			Fix:     "grant the required ec2 rights to the default profile, or use an account that has them"}
	case awscli.CodeTimeout:
		return Refusal{Code: code, Field: "aws",
			Message: "the AWS CLI call exceeded its deadline",
			Fix:     "retry when the provider is reachable; no card was changed"}
	case awscli.CodeSpawnFailed:
		return Refusal{Code: code, Field: "aws",
			Message: "the AWS CLI could not be started",
			Fix:     "install the AWS CLI on PATH; no card was changed"}
	case awscli.CodeNotFound:
		return Refusal{Code: code, Field: "observed.provider_id",
			Message: "the instance was not found in the configured regions",
			Fix:     "refresh the card's observation with james observe"}
	case awscli.CodeBadJSON:
		return Refusal{Code: code, Field: "aws",
			Message: "the AWS CLI returned an unreadable response",
			Fix:     "retry; no card was changed"}
	case LifecycleAmbiguousCode:
		return Refusal{Code: code, Field: "observed.provider_id",
			Message: "more than one instance was listed; a billed action needs exactly one",
			Fix:     "record the instance's provider_id on the card and observe it"}
	case ProfileUnsupportedCode:
		return Refusal{Code: code, Field: AccountFlag,
			Message: "this build bills only the fixed AWS CLI profile default",
			Fix:     "pass --account default"}
	case RegionRequiredCode:
		return Refusal{Code: code, Field: RegionFlag,
			Message: "a billed AWS call needs at least one --region",
			Fix:     "pass --region us-east-1"}
	case InvalidInstanceIDCode:
		return Refusal{Code: code, Field: "observed.provider_id",
			Message: "the card does not name a valid EC2 instance id",
			Fix:     "observe the card to record its provider id"}
	default:
		return Refusal{Code: code, Field: "aws",
			Message: "the AWS CLI call failed",
			Fix:     "retry; no card was changed"}
	}
}

// lifecycleTarget resolves the one instance a billed action acts on and the
// region that listed it. The Adapter contract carries no provider id, so the
// lifecycle reads the same single-instance describe the plan step observed.
// The region that found the instance is returned so start/stop target the
// same region instead of assuming the first one.
func (a *AWS) lifecycleTarget(opt Options) (id, region string, err error) {
	if strings.TrimSpace(a.Account) != awscli.Profile {
		return "", "", lifecycleRefusal(ProfileUnsupportedCode)
	}
	regions := opt.Regions
	if len(regions) == 0 {
		regions = a.Regions
	}
	if len(regions) == 0 {
		return "", "", lifecycleRefusal(RegionRequiredCode)
	}
	for _, r := range regions {
		facts, _, found, ferr := a.regionFacts(r, "")
		if ferr != nil {
			switch {
			case errors.Is(ferr, ErrDeniedRead):
				return "", "", lifecycleRefusal(awscli.CodePermission)
			case errors.Is(ferr, ErrInstanceAmbiguous):
				return "", "", lifecycleRefusal(LifecycleAmbiguousCode)
			}
			var cli CLIError
			if errors.As(ferr, &cli) {
				return "", "", lifecycleRefusal(cli.Code)
			}
			var refusal Refusal
			if errors.As(ferr, &refusal) {
				return "", "", refusal
			}
			return "", "", ferr
		}
		if !found {
			continue
		}
		candidate := strings.TrimSpace(facts["provider_id"])
		if candidate == "" {
			continue
		}
		return candidate, r, nil
	}
	return "", "", lifecycleRefusal(awscli.CodeNotFound)
}

// lifecycleArgv builds the exact AWS CLI argv for one billed operation. It
// delegates to internal/awscli so the lifecycle and the read path share one
// builder and one instance-id guard.
func lifecycleArgv(op, region, id string) ([]string, error) {
	switch op {
	case StartOp:
		return awscli.StartArgv(region, id)
	case StopOp:
		return awscli.StopArgv(region, id)
	default:
		return nil, lifecycleRefusal(UnknownOperationCode)
	}
}

// lifecycleRun is the billed call behind a.Start/a.Stop. The plan gate is the
// first thing it enforces, before any describe or argv is built. With a nil
// Runner it keeps the canned plan-only behaviour so every in-process fake
// test is unchanged. With a Runner it resolves the instance through the seam,
// builds the exact argv and runs it through the same seam. A classified
// refusal is returned as a stable Refusal; the caller writes nothing.
func (a *AWS) lifecycleRun(op string, opt Options) (Plan, error) {
	// Keep the two-step gate: no --plan/--yes means no billed call at all.
	plan, err := a.plan(op, opt)
	if err != nil {
		return Plan{}, err
	}
	if a.Runner == nil {
		return plan, nil
	}

	id, region, err := a.lifecycleTarget(opt)
	if err != nil {
		return Plan{}, err
	}
	argv, buildErr := lifecycleArgv(op, region, id)
	if buildErr != nil {
		return Plan{}, lifecycleRefusal(InvalidInstanceIDCode)
	}

	res, runErr := a.Runner.Run(context.Background(), runner.Invocation{
		Program: argv[0], // fixed literal "aws" from awscli; no shell
		Args:    argv[1:],
	})
	if runErr != nil {
		timedOut := errors.Is(runErr, context.DeadlineExceeded) || errors.Is(runErr, context.Canceled)
		return Plan{}, lifecycleRefusal(awscli.Classify("", 0, timedOut, !timedOut).Code)
	}
	if denial := awscli.Classify(string(res.Stderr), res.RC, false, false); denial.Code != "" {
		return Plan{}, lifecycleRefusal(denial.Code)
	}
	return plan, nil
}
