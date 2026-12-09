// Package adapter declares the one provider-neutral contract every james
// adapter implements (ARCHITECTURE A8; PRD §8 and §13 requirement 10; R10).
// It is a contract only: no cloud SDK, network call, credential value, clock
// or file I/O lives here. Concrete providers call Validate before any
// operation and return the typed results below through the same four method
// names. The in-process AWS fake lives in aws.go; DigitalOcean is JMS-16.
package adapter

import (
	"strings"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/propose"
)

// The operation names are the only operations an adapter may expose.
// Every provider spells and orders them identically (A8, R10.2). Destroy is
// additive: the four original names keep their spellings and plan ids.
const (
	ObserveOp = "observe"
	ProposeOp = "propose"
	StartOp   = "start"
	StopOp    = "stop"
	DestroyOp = "destroy"
)

// Operations returns the names in contract order. A fresh slice keeps the
// contract free of package-level mutable state.
func Operations() []string {
	return []string{ObserveOp, ProposeOp, StartOp, StopOp, DestroyOp}
}

// The flag names are shared by every adapter. --account names a credential
// profile or context; --region is a repeatable region id; --how names the
// command/API that observed a fact; --plan and --yes gate the two billed
// operations (A7, A8, A9).
const (
	AccountFlag = "account"
	RegionFlag  = "region"
	HowFlag     = "how"
	PlanFlag    = "plan"
	YesFlag     = "yes"
)

// Flags returns every flag an adapter accepts, in stable order (R10.3).
func Flags() []string {
	return []string{AccountFlag, RegionFlag, HowFlag, PlanFlag, YesFlag}
}

// RepeatableFlags returns the flags that may be passed more than once. Only
// --region is repeatable (A7, A8).
func RepeatableFlags() []string { return []string{RegionFlag} }

// ReadOnlyOperations returns the operations that never write: observe is a
// read-only cloud call and propose only prints changes (A8, PRD §1).
func ReadOnlyOperations() []string { return []string{ObserveOp, ProposeOp} }

// PlanGatedOperations returns the billed writes. All are two-step: a
// printed plan id must be named back with --yes before they may act (A9).
// Destroy is additive; start and stop keep their existing ids and order.
func PlanGatedOperations() []string { return []string{StartOp, StopOp, DestroyOp} }

// Contract is the complete public shape an adapter must expose. The slices
// are values, not shared state: a caller cannot edit the canonical contract
// through one adapter's copy.
type Contract struct {
	Operations []string
	Flags      []string
	Repeatable []string
	ReadOnly   []string
	PlanGated  []string
}

// Shared returns the canonical four-operation contract. Every adapter
// returns this shape, which is what makes providers interchangeable (PRD
// §15) and lets a stub third adapter run the same suite.
func Shared() Contract {
	return Contract{
		Operations: Operations(),
		Flags:      Flags(),
		Repeatable: RepeatableFlags(),
		ReadOnly:   ReadOnlyOperations(),
		PlanGated:  PlanGatedOperations(),
	}
}

// Options is the single option set every operation accepts. Account is the
// name of a profile or context, never a key, token or password value. Regions
// holds region ids and may be empty. How names the command or API that saw a
// fact; it is required for observe and must carry no credential. PlanID is
// the exact id printed by the first step; Yes is the owner's confirmation.
// InstanceID is the exact provider id a billed action targets (the card's
// observed.provider_id). Start, stop and destroy carry it; a call with no id
// is the legacy read that resolves the only instance in the regions. Reason
// is the owner's destroy reason; it is not part of any plan id.
type Options struct {
	Account string
	Regions []string
	How     string
	PlanID  string
	Yes     bool
	// InstanceID names the one instance terminate-instances acts on.
	InstanceID string
	// Reason is recorded on a successful destroy; never a credential value.
	Reason string
}

// Refusal is a pure validation error. It deliberately omits the refused
// value: an error string can never become a second place a credential is
// printed (A9, A12).
//
// ProviderCode and ProviderMessage carry a provider's own error when the
// failure had one (JMS-118, R64.1). They are never invented: both stay empty
// for a local refusal, and a provider message that looks like credential
// material is dropped rather than echoed.
type Refusal struct {
	Code    string
	Field   string
	Message string
	Fix     string
	// ProviderCode is the provider's own error code, e.g.
	// InvalidInstanceID.NotFound. Empty when the provider named no code.
	ProviderCode string
	// ProviderMessage is the provider's own one-line explanation, filtered of
	// credential-shaped material. Empty when the provider gave none.
	ProviderMessage string
}

// Sentence is the one rendering of a refusal, on every surface: the stable
// code, then the provider's own code and message joined by an em dash when the
// failure carried them, or the fixed message otherwise. A text surface prints
// it after "james:" and a --json surface puts it in error.message, so the two
// cannot disagree (R64.3).
func (r Refusal) Sentence() string {
	switch {
	case r.ProviderCode == "":
		return r.Code + ": " + r.Message
	case r.ProviderMessage == "":
		return r.Code + ": " + r.ProviderCode
	default:
		return r.Code + ": " + r.ProviderCode + " — " + r.ProviderMessage
	}
}

// Error returns the sentence. For a refusal with no provider cause this is the
// code plus the message, exactly as it has always been; for one that carries a
// cause, Message is that same sentence, so nothing is printed twice.
func (r Refusal) Error() string { return r.Sentence() }

// Stable refusal codes, shared by every adapter.
const (
	UnknownOperationCode     = "unknown_operation"
	AccountRequiredCode      = "account_required"
	SecretValueCode          = "secret_value_refused"
	HowRequiredCode          = "how_required"
	PlanIDRequiredCode       = "plan_id_required"
	ConfirmationRequiredCode = "confirmation_required"
)

// Validate is the pure gate every implementation calls before an operation.
// It enforces the named-account rule, the repeatable-region shape, a truthful
// secret-free --how, and the two-step plan gate for start, stop and destroy. It reads
// no clock, file or network and writes nothing.
func Validate(op string, opt Options) error {
	switch op {
	case ObserveOp, ProposeOp, StartOp, StopOp, DestroyOp:
	default:
		return Refusal{Code: UnknownOperationCode, Field: "operation", Message: "unknown operation", Fix: "use observe, propose, start, stop or destroy"}
	}

	if strings.TrimSpace(opt.Account) == "" {
		return Refusal{Code: AccountRequiredCode, Field: AccountFlag, Message: "--account must name a credential profile or context", Fix: "pass --account <name>"}
	}
	if SecretShaped(opt.Account) {
		return secretRefusal(AccountFlag)
	}
	for _, region := range opt.Regions {
		if SecretShaped(region) {
			return secretRefusal(RegionFlag)
		}
	}
	if strings.TrimSpace(opt.How) == "" {
		if op == ObserveOp {
			return Refusal{Code: HowRequiredCode, Field: HowFlag, Message: "an observation without a source is refused", Fix: "pass --how <command or API>"}
		}
	} else {
		for _, word := range strings.Fields(opt.How) {
			if SecretShaped(word) {
				return secretRefusal(HowFlag)
			}
		}
	}

	if op == StartOp || op == StopOp || op == DestroyOp {
		if strings.TrimSpace(opt.PlanID) == "" {
			return Refusal{Code: PlanIDRequiredCode, Field: PlanFlag, Message: "a billed action requires the exact printed plan id", Fix: "print a plan first, then pass --plan <id>"}
		}
		if !opt.Yes {
			return Refusal{Code: ConfirmationRequiredCode, Field: YesFlag, Message: "the owner must confirm the exact plan", Fix: "pass --yes with the same --plan <id>"}
		}
	}
	return nil
}

func secretRefusal(field string) Refusal {
	return Refusal{
		Code:    SecretValueCode,
		Field:   field,
		Message: "a credential value is refused; use a named profile or context",
		Fix:     "pass a name such as --account <profile>, never a key, token or password",
	}
}

// SecretShaped reports whether a value looks like a credential rather than a
// human-chosen name. The rule lives in internal/model so `set`, `validate` and
// the adapters share one predicate; this wrapper keeps the exported symbol the
// adapter contract has always offered. It stays deliberately narrow (no rule
// for "=" or ":") so a path or a URI passed to an adapter keeps working.
func SecretShaped(value string) bool {
	return model.SecretShaped(value)
}

// Observation is what one read-only observe call saw, plus the command or API
// that saw it. Facts are keyed by the card field names owned by observe (A4).
type Observation struct {
	Facts map[string]string
	How   string
}

// Validate refuses an observation with no source or a secret-shaped source
// token, so an unverified or unsafe read cannot reach a card.
func (o Observation) Validate() error {
	if strings.TrimSpace(o.How) == "" {
		return Refusal{Code: HowRequiredCode, Field: HowFlag, Message: "an observation without a source is refused", Fix: "pass --how <command or API>"}
	}
	for _, word := range strings.Fields(o.How) {
		if SecretShaped(word) {
			return secretRefusal(HowFlag)
		}
	}
	return nil
}

// Proposal is one proposed field change plus the read that produced it. No
// implementation in this package applies a proposal.
type Proposal struct {
	propose.Change
}

// Plan is the printed first step of a billed action. ID must be named back
// exactly with --yes in the second step; Operation is start or stop. No
// implementation in this package performs the write.
type Plan struct {
	ID        string
	Operation string
	Summary   string
	Proposals []Proposal
}

// Adapter is the contract. Every provider, including a stub third provider
// in tests, implements exactly these methods and returns the same Contract.
// Destroy is additive; the four original methods are unchanged. Provision is
// additive too: it renders the printed provisioning command in the provider's
// own vocabulary (R58, S20 §1), so no provider flag lives in the CLI layer.
type Adapter interface {
	Contract() Contract
	Observe(Options) (Observation, error)
	Propose(Options) ([]Proposal, error)
	Start(Options) (Plan, error)
	Stop(Options) (Plan, error)
	Destroy(Options) (Plan, error)
	Provision(model.Card, ProvisionInput) (Provision, error)
}
