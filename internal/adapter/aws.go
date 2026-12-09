// File aws.go: the AWS EC2 adapter (PRD §8, R10; ARCHITECTURE A8).
//
// It has two read paths behind the same four-operation contract. With no
// Runner it is the in-process fake: no SDK, no HTTP, no endpoint, no
// credential and no clock, returning canned EC2 facts so sync can be
// exercised end to end on a laptop or in a test with no provider account
// (R7, R9, R18). With a Runner it issues the real AWS CLI read built by
// internal/awscli through the single process seam, parses the payload and
// maps it onto the same card facts. Tests inject a fake Runner; only
// cmd/james supplies the exec one.

package adapter

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/algoboy-kevin/go-james/internal/awscli"
	"github.com/algoboy-kevin/go-james/internal/propose"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

// ErrDeniedRead is the error a provider returns when it refuses a read. A
// denial is not absence: the sync verb reports it as UNKNOWN and leaves the
// card's state untouched (R9, A9).
var ErrDeniedRead = errors.New("aws: read denied")

// ErrInstanceNotFound is the error a read returns when the named provider id
// is not listed in any configured region. It is a describe miss, not a
// denial and not a stopped machine: the caller fails the read and the card
// keeps the state it recorded.
var ErrInstanceNotFound = errors.New("aws: instance not found")

// ErrInstanceAmbiguous is the error a read returns when it was not given a
// provider id and the account/regions hold more than one instance. A card
// must name the instance it describes.
var ErrInstanceAmbiguous = errors.New("aws: more than one instance; a card must name its provider_id")

// Stable refusal codes this adapter reports beyond the shared ones.
const (
	// RegionRequiredCode refuses a real read with no region to read.
	RegionRequiredCode = "aws_region_required"
	// ProfileUnsupportedCode kept its name and text for compatibility: it was
	// the pre-JMS-68 refusal for any account other than the fixed "default".
	// This build accepts every valid configured profile, so the code is no
	// longer emitted; it is never renamed or removed because an owner or a
	// viewer may key on it.
	ProfileUnsupportedCode = "profile_not_supported"
	// ProfileNameInvalidCode refuses an account that is not shaped like an
	// AWS CLI profile name (a secret, a path, whitespace or a metacharacter).
	// No argv exists for such a value.
	ProfileNameInvalidCode = "profile_name_invalid"
	// InvalidInstanceIDCode refuses a real read whose card carries a provider
	// id that is not an EC2 instance id. No argv exists for such a value.
	InvalidInstanceIDCode = "invalid_provider_id"
)

// CLIError is a classified AWS CLI failure carrying its stable code
// (awscli.Code*) and, when the call printed one, the provider's own code and
// message. It never echoes stderr, which can contain account text: the
// provider message is the filtered one Refusal carries (JMS-118, R64).
type CLIError struct {
	Code string
	// ProviderCode is the provider's own error code, e.g.
	// InvalidInstanceID.NotFound. Empty when the call printed none.
	ProviderCode string
	// ProviderMessage is the provider's one-line explanation, filtered of
	// credential-shaped material.
	ProviderMessage string
}

func (e CLIError) Error() string { return "aws: " + e.Code }

// Refusal maps the classified failure onto its stable refusal, carrying the
// provider's cause when the call recorded one. The second result is false for
// a code the adapter has no mapping for.
func (e CLIError) Refusal() (Refusal, bool) {
	hasCause := e.ProviderCode != ""
	return refusalWithCause(
		awscli.Denial{Code: e.Code},
		awscli.ProviderError{Code: e.ProviderCode, Message: e.ProviderMessage},
		hasCause,
	)
}

// cliErrorFor builds the error a read path returns for one classified call,
// attaching the provider's own code and message when its stderr carried them.
func cliErrorFor(denial awscli.Denial, stderr string) CLIError {
	err := CLIError{Code: denial.Code}
	if cause, ok := awscli.ParseProviderError(stderr); ok {
		err.ProviderCode = cause.Code
		err.ProviderMessage = safeProviderMessage(cause.Message)
	}
	return err
}

// instanceMiss is a describe miss that carries the provider's own error, so a
// caller can report the cause instead of only "not found". It unwraps to
// ErrInstanceNotFound, which stays the one predicate a caller tests.
type instanceMiss struct {
	providerID string
	cause      awscli.ProviderError
	hasCause   bool
}

func (e *instanceMiss) Error() string {
	return ErrInstanceNotFound.Error() + ": " + e.providerID
}

func (e *instanceMiss) Unwrap() error { return ErrInstanceNotFound }

// awsName is the provider name NewAdapter and the plan text use.
const awsName = "aws"

// AWS is the in-process AWS EC2 adapter. It implements Adapter and returns
// canned EC2 facts. It performs no network call and needs no SDK, endpoint or
// credential: the account is a name only and Validate refuses a secret-shaped
// one before the first fact is read.
type AWS struct {
	// Account is the named profile or context name, never a key, token or
	// password value. A secret-shaped value is refused by Validate before any
	// fact is read.
	Account string
	// Regions are the region ids the adapter was asked about, as passed to
	// NewAWS and carried on every read. Validate refuses a secret-shaped
	// region id.
	Regions []string

	// Facts is the canned EC2 instance: one card field per observed fact
	// (state, address, size, specs, running_build). A nil Facts uses
	// DefaultFacts. The fake has one instance, so every region reports the
	// same facts; there is no per-region EC2 behaviour to fake.
	Facts map[string]string

	// DenyAllReads makes every validated read fail with ErrDeniedRead instead
	// of returning facts, which models a provider that accepts the account but
	// answers no read (R9).
	DenyAllReads bool

	// ReadRegions records the region ids the last validated read was asked
	// for, so a caller can prove that the repeatable --region reached the
	// provider.
	ReadRegions []string

	// ReadCalls counts validated read attempts, including one the provider
	// refuses. It is incremented before the facts are read, so a skipped read
	// (--max-age) leaves it at zero and a denied read shows one.
	ReadCalls atomic.Int64

	// Runner, when non-nil, replaces the canned facts with a real read
	// through the single process seam: one AWS CLI call per configured
	// region, parsed by internal/awscli. A nil Runner keeps the in-process
	// fake, so a test that builds NewAWS needs no process and no account.
	Runner runner.Runner
}

// NewAWS returns the in-process AWS adapter for one named account and the
// regions to read. It performs no I/O; the account and region ids are checked
// by Validate before the first fact is read.
func NewAWS(account string, regions []string) *AWS {
	return NewAWSWithRunner(account, regions, nil)
}

// NewAWSWithRunner returns the AWS adapter with a real read path behind r. A
// nil r is the canned fake that NewAWS builds.
func NewAWSWithRunner(account string, regions []string, r runner.Runner) *AWS {
	return &AWS{
		Account: strings.TrimSpace(account),
		Regions: append([]string(nil), regions...),
		Runner:  r,
	}
}

// KnownAdapters returns the registered provider names in stable order. It is
// the list the registry refuses names against.
func KnownAdapters() []string { return []string{awsName, DigitalOceanName} }

// NewAdapter returns the registered provider for name. Only the two in-process
// fakes exist at this wave; any other name is a refusal rather than a guess.
// It is the factory the sync verb uses, so adding a provider needs one case
// here.
func NewAdapter(name, account string, regions []string) (Adapter, error) {
	return NewAdapterWithRunner(name, account, regions, nil)
}

// NewAdapterWithRunner is the factory a front door uses to build a provider
// whose reads go through the process seam. Only AWS has a CLI read; every
// other provider ignores r and stays in-process.
func NewAdapterWithRunner(name, account string, regions []string, r runner.Runner) (Adapter, error) {
	key := strings.ToLower(strings.TrimSpace(name))
	switch key {
	case awsName:
		return NewAWSWithRunner(account, regions, r), nil
	case DigitalOceanName:
		return NewDigitalOcean(account, regions), nil
	}
	return nil, fmt.Errorf("adapter %q is not implemented (known: %s)",
		name, strings.Join(KnownAdapters(), ", "))
}

// Contract returns the merged four-operation contract.
func (a *AWS) Contract() Contract { return Shared() }

// Observe validates the call and returns the facts of one instance in the
// configured regions, with the read that produced them. It honours
// Options.InstanceID: a card's id is described directly, so the read cannot
// fall back to the first instance a list returned. A missing or secret-shaped
// --how is refused before any fact is read, so an unverified observation
// cannot reach a card.
func (a *AWS) Observe(opt Options) (Observation, error) {
	return a.ObserveInstance(opt, strings.TrimSpace(opt.InstanceID))
}

// ObserveInstance is Observe for one card's instance. providerID is the
// card's observed.provider_id; empty asks for the only instance in the
// account/regions and is refused when there are several. A nil Runner keeps
// the canned fake and ignores the id, so the existing adapter tests are
// unchanged.
func (a *AWS) ObserveInstance(opt Options, providerID string) (Observation, error) {
	if err := Validate(ObserveOp, opt); err != nil {
		return Observation{}, err
	}
	a.ReadRegions = append([]string(nil), opt.Regions...)
	facts, how, err := a.read(opt, strings.TrimSpace(providerID))
	if err != nil {
		return Observation{}, err
	}
	return Observation{Facts: facts, How: how}, nil
}

// Propose validates the call and diffs the canned facts against no card. It
// has no card, so it reports every observed field as a new value; the sync
// verb diffs against the card in-process, which is the only diff with a
// current value to compare.
func (a *AWS) Propose(opt Options) ([]Proposal, error) {
	if err := Validate(ProposeOp, opt); err != nil {
		return nil, err
	}
	if strings.TrimSpace(opt.How) == "" {
		return nil, Refusal{
			Code:    HowRequiredCode,
			Field:   HowFlag,
			Message: "a proposal without a source is not an observation",
			Fix:     "pass --how <command or API>",
		}
	}
	facts, how, err := a.read(opt, "")
	if err != nil {
		return nil, err
	}
	changes := propose.Diff(nil, facts, how)
	out := make([]Proposal, 0, len(changes))
	for _, change := range changes {
		out = append(out, Proposal{Change: change})
	}
	return out, nil
}

// Start enforces the two-step plan gate, then bills one start through the
// runner when one is injected. With a nil Runner it only returns the printed
// plan: the owner must confirm the exact plan with --yes before anything is
// billed. A provider refusal is a stable Refusal and writes nothing.
func (a *AWS) Start(opt Options) (Plan, error) {
	return a.lifecycleRun(StartOp, opt)
}

// Stop enforces the two-step plan gate, then bills one stop through the runner
// when one is injected. Like Start it is plan-only with a nil Runner and
// refuses with a stable code on a provider denial.
func (a *AWS) Stop(opt Options) (Plan, error) {
	return a.lifecycleRun(StopOp, opt)
}

// plan applies the shared plan gate to one billed operation and returns the
// plan without acting on it.
func (a *AWS) plan(op string, opt Options) (Plan, error) {
	if err := Validate(op, opt); err != nil {
		return Plan{}, err
	}
	return Plan{
		ID:        opt.PlanID,
		Operation: op,
		Summary: fmt.Sprintf("%s account %q, region(s) %s",
			op, opt.Account, strings.Join(a.Regions, ", ")),
	}, nil
}

// read counts the attempt and returns one instance's facts plus the read that
// produced them. It is the only place the fake touches its table; a non-nil
// Runner replaces the table with the real AWS CLI read.
func (a *AWS) read(opt Options, providerID string) (map[string]string, string, error) {
	a.ReadCalls.Add(1)
	if a.DenyAllReads {
		return nil, "", ErrDeniedRead
	}
	if a.Runner == nil {
		return a.facts(), opt.How, nil
	}
	return a.readCLI(providerID)
}

// readCLI reads every configured region and returns the facts for providerID.
// A region the profile refuses is remembered, not fatal: one denied region
// never stops the others. Only when every region denied does the read report
// ErrDeniedRead. The returned how is the argv of the call that produced the
// facts, so a card records the command that saw it (R7).
func (a *AWS) readCLI(providerID string) (map[string]string, string, error) {
	if !awscli.ValidProfile(strings.TrimSpace(a.Account)) {
		return nil, "", Refusal{
			Code:    ProfileNameInvalidCode,
			Field:   AccountFlag,
			Message: "the configured AWS account is not a valid profile name",
			Fix:     "set adapters[].account to a profile named in ~/.aws/config, or pass --account <profile>",
		}
	}
	if len(a.Regions) == 0 {
		return nil, "", Refusal{
			Code:    RegionRequiredCode,
			Field:   RegionFlag,
			Message: "an AWS CLI read needs at least one --region",
			Fix:     "pass --region <region-id>, for example --region us-east-1",
		}
	}

	denied := false
	var deniedCause awscli.ProviderError
	hasDeniedCause := false
	var lastMiss *awscli.ProviderError
	for _, region := range a.Regions {
		facts, how, found, missCause, err := a.regionFacts(region, providerID)
		if err != nil {
			if errors.Is(err, ErrDeniedRead) {
				denied = true
				var cli CLIError
				if errors.As(err, &cli) && cli.ProviderCode != "" && !hasDeniedCause {
					deniedCause = awscli.ProviderError{Code: cli.ProviderCode, Message: cli.ProviderMessage}
					hasDeniedCause = true
				}
				continue
			}
			return nil, how, err
		}
		if !found {
			if missCause != nil {
				miss := *missCause
				lastMiss = &miss
			}
			continue
		}
		return facts, how, nil
	}
	if denied {
		deniedCLI := CLIError{Code: awscli.CodePermission}
		if hasDeniedCause {
			deniedCLI.ProviderCode = deniedCause.Code
			deniedCLI.ProviderMessage = safeProviderMessage(deniedCause.Message)
		}
		return nil, "", fmt.Errorf("%w: %w", ErrDeniedRead, deniedCLI)
	}
	if providerID == "" {
		return nil, "", fmt.Errorf("%w: no instance in regions %s",
			ErrInstanceNotFound, strings.Join(a.Regions, ","))
	}
	return nil, "", missError(providerID, lastMiss)
}

// missError builds the describe miss for providerID, carrying the provider's
// own error when the last region described one.
func missError(providerID string, cause *awscli.ProviderError) error {
	miss := &instanceMiss{providerID: providerID}
	if cause != nil {
		miss.cause, miss.hasCause = *cause, true
	}
	return miss
}

// regionFacts runs one AWS CLI read in one region. found is false when the
// provider answered successfully but does not list providerID in that region.
// A miss the provider described (InvalidInstanceID.NotFound) also returns its
// cause, so the caller can report what the provider said instead of only that
// the instance is absent (R64).
func (a *AWS) regionFacts(region, providerID string) (facts map[string]string, how string, found bool, cause *awscli.ProviderError, err error) {
	var argv []string
	if providerID == "" {
		argv = awscli.ListArgvWithProfile(a.Account, region)
	} else {
		built, buildErr := awscli.DescribeArgvWithProfile(a.Account, region, providerID)
		if buildErr != nil {
			return nil, "", false, nil, Refusal{
				Code:    InvalidInstanceIDCode,
				Field:   "observed.provider_id",
				Message: "the provider id on the card is not an EC2 instance id",
				Fix:     "record the id the provider shows, such as i-0123456789abcdef0",
			}
		}
		argv = built
	}
	how = strings.Join(argv, " ")

	res, runErr := a.Runner.Run(context.Background(), runner.Invocation{
		Program: argv[0],
		Args:    argv[1:],
	})
	if runErr != nil {
		timedOut := errors.Is(runErr, context.DeadlineExceeded) || errors.Is(runErr, context.Canceled)
		denial := awscli.Classify("", 0, timedOut, !timedOut)
		return nil, how, false, nil, CLIError{Code: denial.Code}
	}

	denial := awscli.Classify(string(res.Stderr), res.RC, false, false)
	switch denial.Kind {
	case awscli.DenialPermission:
		return nil, how, false, nil, fmt.Errorf("%w: %w", ErrDeniedRead, cliErrorFor(denial, string(res.Stderr)))
	case awscli.DenialNotFound:
		// A describe miss: the next region may still list the instance, and
		// the provider's own sentence is carried for the caller's refusal.
		if parsed, ok := awscli.ParseProviderError(string(res.Stderr)); ok {
			cause = &parsed
		}
		return nil, how, false, cause, nil
	}
	if denial.Code != "" {
		return nil, how, false, nil, cliErrorFor(denial, string(res.Stderr))
	}

	// One gate for the response itself (R47, S13): rc, stderr and the body,
	// not rc alone. A zero exit with an unreadable body refuses bad_json
	// here, before any fact is mapped onto a card.
	if err := validateStdout("describe-instances", res.Stdout, res.Stderr, res.RC); err != nil {
		return nil, how, false, nil, err
	}
	instances, parseErr := awscli.ParseDescribe(res.Stdout)
	if parseErr != nil {
		// Valid JSON in a shape describe-instances never prints is the same
		// unreadable response as garbage bytes, so it earns the same refusal.
		return nil, how, false, nil, badResponseRefusal("describe-instances")
	}
	if providerID == "" {
		switch len(instances) {
		case 0:
			return nil, how, false, nil, nil
		case 1:
			for _, instance := range instances {
				return factsFrom(instance), how, true, nil, nil
			}
		default:
			return nil, how, false, nil, ErrInstanceAmbiguous
		}
	}
	instance, ok := instances[providerID]
	if !ok {
		return nil, how, false, nil, nil
	}
	return factsFrom(instance), how, true, nil, nil
}

// factsFrom maps one parsed EC2 instance onto the card fields observe owns.
// An in-flight provider state is omitted, never written: the store has no
// transitioning state, and a read must not promote one. specs is omitted too:
// describe-instances reports no memory, so a CLI read cannot honestly restate
// the card's human spec string; size carries the instance type.
func factsFrom(instance awscli.Instance) map[string]string {
	out := make(map[string]string, 5)
	if instance.ID != "" {
		out["provider_id"] = instance.ID
	}
	if !instance.Transitioning && instance.State != "" {
		out["state"] = instance.State
	}
	if instance.Address != "" {
		out["address"] = instance.Address
	}
	if instance.Size != "" {
		out["size"] = instance.Size
	}
	return out
}

// facts returns the canned table, copying it so a caller that edits the map
// it gets back cannot change the adapter's next read.
func (a *AWS) facts() map[string]string {
	if a.Facts != nil {
		out := make(map[string]string, len(a.Facts))
		for field, value := range a.Facts {
			out[field] = value
		}
		return out
	}
	return DefaultFacts()
}

// DefaultFacts returns the canned EC2 instance. The card's observed.state is
// one of the four A6 states, so a running instance is reported as active and a
// stopped one as stopped; there is no other value an observe may write. The
// address is a documentation address (TEST-NET-3, 203.0.113.0/24), so a
// fixture can never be mistaken for a real host. It is a fresh map on every
// call.
func DefaultFacts() map[string]string {
	return map[string]string{
		"state":         "active",
		"address":       "203.0.113.10",
		"size":          "t3.micro",
		"specs":         "2 vCPU / 1 GiB",
		"running_build": "james-1.0.0",
	}
}

// DescribeCall names the EC2 read a denial is reporting. It names the API and
// the account and region ids, never a credential value.
func DescribeCall(account string, regions []string) string {
	if len(regions) == 0 {
		return "ec2:DescribeInstances account=" + strings.TrimSpace(account)
	}
	return "ec2:DescribeInstances account=" + strings.TrimSpace(account) +
		" regions=" + strings.Join(regions, ",")
}
