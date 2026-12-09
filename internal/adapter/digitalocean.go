// File digitalocean.go: the in-process DigitalOcean Droplet adapter (PRD §8,
// R10; ARCHITECTURE A8).
//
// It is a fake, deliberately: no SDK, no HTTP, no endpoint, no credential and
// no clock. It implements the merged four-operation contract and returns canned
// Droplet facts, so sync can be exercised end to end with no provider account
// (R7, R9, R18). A real provider replaces the body of Observe with the droplets
// list call and keeps the same four methods and the same flags.
//
// The fake holds one droplet, like aws.go holds one instance: --region is
// accepted, repeatable and recorded, but every region reports the same facts
// because there is no per-region Droplet behaviour to fake. Denial returns the
// package's single read-denial sentinel so the sync verb reports a denied
// DigitalOcean read as the A6 UNKNOWN finding instead of a refusal; the
// sentinel's text names aws because the package ships one sentinel and
// aws.go owns its text (aws.go is outside this card's write roots).

package adapter

import (
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/propose"
)

// DigitalOceanName is the provider name the registry, the plan text and the
// adapters verb use.
const DigitalOceanName = "digitalocean"

// DigitalOcean is the in-process DigitalOcean Droplet adapter. It implements
// Adapter and returns canned Droplet facts. It performs no network call and
// needs no SDK, endpoint or credential: the account is a name only and
// Validate refuses a secret-shaped one before the first fact is read.
type DigitalOcean struct {
	// Account is the named credential context, never a key, token or password
	// value. A secret-shaped value is refused by Validate before any fact is
	// read.
	Account string
	// Regions are the Droplet region slugs the adapter was asked about, as
	// passed to NewDigitalOcean and carried on every read. Validate refuses a
	// secret-shaped region slug.
	Regions []string

	// Facts is the canned Droplet: one card field per observed fact (state,
	// address, size, region, specs, cost_per_month, running_build). A nil
	// Facts uses DigitalOceanFacts. The fake has one droplet, so every region
	// reports the same facts; there is no per-region Droplet behaviour to
	// fake.
	Facts map[string]string

	// DenyAllReads makes every validated read fail with ErrDeniedRead instead
	// of returning facts, which models a provider that accepts the account but
	// answers no read (R9). The sync verb maps that sentinel to UNKNOWN.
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

// NewDigitalOcean returns the in-process DigitalOcean adapter for one named
// context and the region slugs to read. It performs no I/O; the account and
// region ids are checked by Validate before the first fact is read.
func NewDigitalOcean(account string, regions []string) *DigitalOcean {
	return &DigitalOcean{
		Account: strings.TrimSpace(account),
		Regions: append([]string(nil), regions...),
	}
}

// KnownDigitalOcean returns the provider's registered name in stable order. It
// is the list the parent's NewAdapter case and the adapters verb read from.
func KnownDigitalOcean() []string { return []string{DigitalOceanName} }

// Contract returns the merged four-operation contract.
func (a *DigitalOcean) Contract() Contract { return Shared() }

// Provision refuses to print a provisioning command: this build ships no
// Droplet renderer, and rendering one with another provider's vocabulary would
// be a lie the operator pastes into a shell (R58.4, S20 §2). The refusal names
// this adapter and the operation; the fix is a `james` invocation, not another
// provider's command.
func (a *DigitalOcean) Provision(card model.Card, in ProvisionInput) (Provision, error) {
	op := strings.TrimSpace(in.Op)
	if op == "" {
		op = ProvisionOpCreate
	}
	return Provision{}, Refusal{
		Code:    ProvisionProviderCode,
		Field:   "adapter",
		Message: fmt.Sprintf("the %s adapter cannot print a %s command in this build", DigitalOceanName, op),
		Fix: fmt.Sprintf("create the droplet in the provider's console, then record it on the card: "+
			"james observe %s provider_id=<droplet-id> --how \"<command or API read>\"", strings.TrimSpace(card.ID)),
	}
}

// Observe validates the call and returns the canned Droplet facts with the
// source that observed them. A missing or secret-shaped --how is refused before
// any fact is read, so an unverified observation cannot reach a card.
func (a *DigitalOcean) Observe(opt Options) (Observation, error) {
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
func (a *DigitalOcean) Propose(opt Options) ([]Proposal, error) {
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
func (a *DigitalOcean) Start(opt Options) (Plan, error) {
	return a.plan(StartOp, opt)
}

// Stop validates the two-step plan gate and returns the printed plan. Like
// Start it performs no write.
func (a *DigitalOcean) Stop(opt Options) (Plan, error) {
	return a.plan(StopOp, opt)
}

// plan applies the shared plan gate to one billed operation and returns the
// plan without acting on it.
func (a *DigitalOcean) plan(op string, opt Options) (Plan, error) {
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
func (a *DigitalOcean) read() (map[string]string, error) {
	a.ReadCalls.Add(1)
	if a.DenyAllReads {
		return nil, fmt.Errorf("%w: droplets read", ErrDeniedRead)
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
func (a *DigitalOcean) facts() map[string]string {
	if a.Facts != nil {
		out := make(map[string]string, len(a.Facts))
		for field, value := range a.Facts {
			out[field] = value
		}
		return out
	}
	return DigitalOceanFacts()
}

// DigitalOceanFacts returns the canned Droplet table. It is the DigitalOcean
// spelling of the shared fake-fact helper: aws.go owns DefaultFacts, and the
// package ships one canned table per provider so a test can tell which fake
// answered. The card's observed.state is one of the four A6 states, so a
// running droplet is reported as active and a stopped one as stopped; there is
// no other value an observe may write. The address is a documentation address
// (TEST-NET-3, 203.0.113.0/24), so a fixture can never be mistaken for a real
// host. It is a fresh map on every call.
func DigitalOceanFacts() map[string]string {
	return map[string]string{
		"state":          "active",
		"address":        "203.0.113.20",
		"size":           "s-1vcpu-1gb",
		"region":         "ams3",
		"specs":          "1 vCPU / 1 GiB",
		"cost_per_month": "4.00 USD",
		"running_build":  "james-1.0.0",
	}
}
