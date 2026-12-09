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
// the resolved profile (default when the store configures none). It is
// deliberately not exercised by any automated test: unit tests always inject a
// fake runner, and no live permission result is claimed here (design ruling 4,
// decision 8).
const LiveSmokeGate = "JMS-43-LIVE-SMOKE-OWNER-AUTHORIZED"

// lifecycleRefusal maps a stable code onto a Refusal for the codes the
// lifecycle owns. Classified awscli denials go through RefusalForDenial, so the
// permission mapping has exactly one definition (refusal.go) and no second
// copy can drift. Messages and fix lines are fixed text: stderr, argv and
// environment values are never echoed, so no credential-shaped text can reach
// a card or a report.
//
// There is no "generic failure" text here any more (JMS-118): every classified
// denial maps in refusal.go, and a call that carried a provider error is
// mapped through RefusalForCall, which quotes it. The tail below is reached
// only by a code neither table knows, which is a defect rather than a
// recoverable failure, so it advises no retry.
func lifecycleRefusal(code string) Refusal {
	if refusal, ok := RefusalForDenial(awscli.Denial{Code: code}); ok {
		return refusal
	}
	switch code {
	case LifecycleAmbiguousCode:
		return Refusal{Code: code, Field: "observed.provider_id",
			Message: "more than one instance was listed; a billed action needs exactly one",
			Fix:     "record the instance's provider_id on the card and observe it"}
	case ProfileNameInvalidCode:
		return Refusal{Code: code, Field: AccountFlag,
			Message: "the configured AWS account is not a valid profile name",
			Fix:     "set adapters[].account to a profile named in ~/.aws/config, or pass --account <profile>"}
	case RegionRequiredCode:
		return Refusal{Code: code, Field: RegionFlag,
			Message: "a billed AWS call needs at least one --region",
			Fix:     "pass --region us-east-1"}
	case InvalidInstanceIDCode:
		return Refusal{Code: code, Field: "observed.provider_id",
			Message: "the card does not name a valid EC2 instance id",
			Fix:     "observe the card to record its provider id"}
	}
	return Refusal{Code: code, Field: "aws",
		Message: "the provider reported a failure james does not classify",
		Fix:     "read the provider's message and correct the request; no card was changed"}
}

// lifecycleTarget resolves the one instance a billed action acts on and the
// region that holds it. When Options.InstanceID names the card's instance the
// describe targets exactly that id and the billed argv carries that same id;
// a cardless legacy call still describes the region and resolves its only
// instance, and refuses when several are listed. The region that found the
// instance is returned so start/stop target the same region instead of
// assuming the first one.
func (a *AWS) lifecycleTarget(opt Options) (id, region string, err error) {
	if !awscli.ValidProfile(strings.TrimSpace(a.Account)) {
		return "", "", lifecycleRefusal(ProfileNameInvalidCode)
	}
	regions := opt.Regions
	if len(regions) == 0 {
		regions = a.Regions
	}
	if len(regions) == 0 {
		return "", "", lifecycleRefusal(RegionRequiredCode)
	}
	want := strings.TrimSpace(opt.InstanceID)
	for _, r := range regions {
		facts, _, found, _, ferr := a.regionFacts(r, want)
		if ferr != nil {
			switch {
			case errors.Is(ferr, ErrDeniedRead):
				return "", "", PermissionDeniedRefusal()
			case errors.Is(ferr, ErrInstanceAmbiguous):
				return "", "", lifecycleRefusal(LifecycleAmbiguousCode)
			}
			var cli CLIError
			if errors.As(ferr, &cli) {
				if refusal, ok := cli.Refusal(); ok {
					return "", "", refusal
				}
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
		if want != "" {
			// The card named its instance: describe proved it exists here,
			// and the billed argv must carry that same id. Never substitute
			// another id from the payload or the region's only instance.
			return want, r, nil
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
// builder and one instance-id guard. The profile is the adapter's resolved
// account, never a fixed literal.
func lifecycleArgv(op, profile, region, id string) ([]string, error) {
	switch op {
	case StartOp:
		return awscli.StartArgvWithProfile(profile, region, id)
	case StopOp:
		return awscli.StopArgvWithProfile(profile, region, id)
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
	argv, buildErr := lifecycleArgv(op, a.Account, region, id)
	if buildErr != nil {
		return Plan{}, lifecycleRefusal(InvalidInstanceIDCode)
	}

	res, runErr := a.Runner.Run(context.Background(), runner.Invocation{
		Program: argv[0], // fixed literal "aws" from awscli; no shell
		Args:    argv[1:],
	})
	if runErr != nil {
		timedOut := errors.Is(runErr, context.DeadlineExceeded) || errors.Is(runErr, context.Canceled)
		denial := awscli.Classify("", 0, timedOut, !timedOut)
		if refusal, ok := RefusalForCall(denial, ""); ok {
			return Plan{}, refusal
		}
		return Plan{}, lifecycleRefusal(denial.Code)
	}
	if denial := awscli.Classify(string(res.Stderr), res.RC, false, false); denial.Code != "" {
		// The call's own stderr is the cause: the refusal quotes the
		// provider's code and message instead of a generic sentence
		// (JMS-118, R64).
		if refusal, ok := RefusalForCall(denial, string(res.Stderr)); ok {
			return Plan{}, refusal
		}
		return Plan{}, lifecycleRefusal(denial.Code)
	}
	// rc 0 is not evidence the call took effect (R47, S13): a proxy, a wrapper
	// or a truncated stream also exits 0. The response must parse before the
	// plan is handed back, so nothing is written on an unverified start/stop.
	// The transition reply (StartingInstances[].CurrentState.Name) is
	// deliberately not read: a start answers "pending", and state stays an
	// observation owned by describe/observe (S13 §3).
	if err := validateStdout(lifecycleCall(op), res.Stdout, res.Stderr, res.RC); err != nil {
		return Plan{}, err
	}
	return plan, nil
}

// lifecycleCall names the EC2 operation a billed lifecycle op issues, for the
// refusal text that tells the operator which call to run by hand.
func lifecycleCall(op string) string {
	if op == StopOp {
		return "stop-instances"
	}
	return "start-instances"
}
