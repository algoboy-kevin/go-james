// File aws.go: the in-process AWS EC2 adapter (PRD §8, R10; ARCHITECTURE A8).
//
// It is a fake, deliberately: no SDK, no HTTP, no endpoint, no credential and
// no clock. It implements the merged four-operation contract and returns canned
// EC2 facts, so sync can be exercised end to end on a laptop or in a test with
// no provider account (R7, R9, R18). A real provider replaces the body of
// Observe with the DescribeInstances call and keeps the same four methods and
// the same flags.

package adapter

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/algoboy-kevin/go-james/internal/propose"
)

// ErrDeniedRead is the error a provider returns when it refuses a read. A
// denial is not absence: the sync verb reports it as UNKNOWN and leaves the
// card's state untouched (R9, A9).
var ErrDeniedRead = errors.New("aws: read denied")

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
}

// NewAWS returns the in-process AWS adapter for one named account and the
// regions to read. It performs no I/O; the account and region ids are checked
// by Validate before the first fact is read.
func NewAWS(account string, regions []string) *AWS {
	return &AWS{
		Account: strings.TrimSpace(account),
		Regions: append([]string(nil), regions...),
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
	key := strings.ToLower(strings.TrimSpace(name))
	switch key {
	case awsName:
		return NewAWS(account, regions), nil
	case DigitalOceanName:
		return NewDigitalOcean(account, regions), nil
	}
	return nil, fmt.Errorf("adapter %q is not implemented (known: %s)",
		name, strings.Join(KnownAdapters(), ", "))
}

// Contract returns the merged four-operation contract.
func (a *AWS) Contract() Contract { return Shared() }

// Observe validates the call and returns the canned EC2 facts with the source
// that observed them. A missing or secret-shaped --how is refused before any
// fact is read, so an unverified observation cannot reach a card.
func (a *AWS) Observe(opt Options) (Observation, error) {
	if err := Validate(ObserveOp, opt); err != nil {
		return Observation{}, err
	}
	a.ReadRegions = append([]string(nil), opt.Regions...)
	facts, err := a.read()
	if err != nil {
		return Observation{}, err
	}
	return Observation{Facts: facts, How: opt.How}, nil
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
	facts, err := a.read()
	if err != nil {
		return nil, err
	}
	changes := propose.Diff(nil, facts, opt.How)
	out := make([]Proposal, 0, len(changes))
	for _, change := range changes {
		out = append(out, Proposal{Change: change})
	}
	return out, nil
}

// Start validates the two-step plan gate and returns the printed plan. It
// performs no write: the owner must confirm the exact plan with --yes before
// anything is billed.
func (a *AWS) Start(opt Options) (Plan, error) {
	return a.plan(StartOp, opt)
}

// Stop validates the two-step plan gate and returns the printed plan. Like
// Start it performs no write.
func (a *AWS) Stop(opt Options) (Plan, error) {
	return a.plan(StopOp, opt)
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

// read counts the attempt, applies the denial model and returns the canned
// facts as a fresh map. It is the only place the fake touches its table.
func (a *AWS) read() (map[string]string, error) {
	a.ReadCalls.Add(1)
	if a.DenyAllReads {
		return nil, ErrDeniedRead
	}
	facts := a.facts()
	out := make(map[string]string, len(facts))
	for field, value := range facts {
		out[field] = value
	}
	return out, nil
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
