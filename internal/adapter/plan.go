// File plan.go: deterministic plan ids for the two-step billed actions
// (ARCHITECTURE A9/A11; PRD §13 requirement 8, docs/requirements/R8.yaml).
//
// A plan id is the SHA-256 of a canonical, length-prefixed encoding of every
// input that names one plan: operation, card id, adapter, named account,
// regions, proposed changes and observed facts. Map keys, region ids and the
// proposal slice are sorted, so map iteration order and caller slice order
// cannot change the id. Nothing here reads a clock, a random source, a file,
// the network or package-level mutable state, and generating a plan writes
// nothing. The refusal of secret-shaped names is the existing adapter.Validate
// gate; this file reuses it and never weakens it.

package adapter

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash"
	"sort"
	"strings"
)

// PlanInputs is the complete set of facts a plan id commits to. It is passed
// by value; PlanID and BuildPlan copy every slice they use and keep no
// reference to caller-owned data.
type PlanInputs struct {
	// Operation is the billed operation the plan is for: start or stop.
	Operation string
	// CardID is the one card this plan names.
	CardID string
	// Adapter is the registered provider name.
	Adapter string
	// Account is a named profile or context, never a credential value.
	Account string
	// Regions holds region ids. Order is not part of the id: --region is a
	// repeatable flag naming a set of regions, so a permutation is the same
	// plan.
	Regions []string
	// Proposals are the proposed changes. Their order is not part of the id.
	Proposals []Proposal
	// Observation holds the observed facts and the read that saw them. Fact
	// order is not part of the id because facts are held in a map.
	Observation Observation
	// InstanceID is display-only: the instance the billed action targets. It
	// is deliberately excluded from PlanID so an existing id stays
	// byte-identical (goldenPlanID); only the printed summary names it.
	InstanceID string
}

// Additional refusal codes for the two fields that make a plan name exactly
// one card on one provider. They follow the existing Refusal shape.
const (
	CardIDRequiredCode  = "card_id_required"
	AdapterRequiredCode = "adapter_required"
)

// ValidatePlanInputs refuses an unsafe or ambiguous plan before an id is
// derived. It first restricts the operation to the billed ones (start, stop
// and the additive destroy), then reuses Validate with ProposeOp to apply the
// shared account, region and --how checks without imposing the apply-time
// --plan/--yes gate (which belongs to the second step, JMS-18). DestroyOp is
// accepted without changing how a start or stop id is derived. A secret-shaped
// account, region or source is refused exactly as Validate refuses it; the
// refused value is never echoed.
func ValidatePlanInputs(in PlanInputs) error {
	switch in.Operation {
	case StartOp, StopOp, DestroyOp:
	default:
		return Refusal{
			Code:    UnknownOperationCode,
			Field:   "operation",
			Message: "a plan is only for a billed start, stop or destroy",
			Fix:     "use start, stop or destroy",
		}
	}
	if strings.TrimSpace(in.CardID) == "" {
		return Refusal{
			Code:    CardIDRequiredCode,
			Field:   "card",
			Message: "a plan must name one card",
			Fix:     "pass the card id",
		}
	}
	if strings.TrimSpace(in.Adapter) == "" {
		return Refusal{
			Code:    AdapterRequiredCode,
			Field:   "adapter",
			Message: "a plan must name one adapter",
			Fix:     "pass a registered adapter name",
		}
	}
	if err := Validate(ProposeOp, Options{
		Account: in.Account,
		Regions: in.Regions,
		How:     in.Observation.How,
	}); err != nil {
		return err
	}
	if err := in.Observation.Validate(); err != nil {
		return err
	}
	for _, p := range in.Proposals {
		for _, word := range strings.Fields(p.How) {
			if SecretShaped(word) {
				return secretRefusal(HowFlag)
			}
		}
	}
	return nil
}

// PlanID derives the exact id for one plan. Equal inputs always give the same
// 64-character hex id, across calls and across processes; any change to an
// observed fact or a proposed change gives a different id. It performs no
// I/O, has no clock or random input and writes nothing.
func PlanID(in PlanInputs) (string, error) {
	if err := ValidatePlanInputs(in); err != nil {
		return "", err
	}
	h := sha256.New()
	writeField(h, "james-plan-v1") // domain separator for a future format change
	writeField(h, in.Operation)
	writeField(h, in.CardID)
	writeField(h, in.Adapter)
	writeField(h, strings.TrimSpace(in.Account))

	regions := append([]string(nil), in.Regions...)
	sort.Strings(regions)
	writeCount(h, len(regions))
	for _, region := range regions {
		writeField(h, region)
	}

	proposals := append([]Proposal(nil), in.Proposals...)
	sort.Slice(proposals, func(i, j int) bool {
		a, b := proposals[i], proposals[j]
		switch {
		case a.Field != b.Field:
			return a.Field < b.Field
		case a.From != b.From:
			return a.From < b.From
		case a.To != b.To:
			return a.To < b.To
		default:
			return a.How < b.How
		}
	})
	writeCount(h, len(proposals))
	for _, p := range proposals {
		writeField(h, p.Field)
		writeField(h, p.From)
		writeField(h, p.To)
		writeField(h, p.How)
	}

	keys := make([]string, 0, len(in.Observation.Facts))
	for field := range in.Observation.Facts {
		keys = append(keys, field)
	}
	sort.Strings(keys)
	writeCount(h, len(keys))
	for _, field := range keys {
		writeField(h, field)
		writeField(h, in.Observation.Facts[field])
	}
	writeField(h, in.Observation.How)

	return hex.EncodeToString(h.Sum(nil)), nil
}

// BuildPlan returns the printed first step of a billed action. It is pure:
// the id comes from PlanID, the summary is rendered only from names (operation,
// card id, adapter, account name, region ids and the display-only instance
// id), never from an observed fact value or a proposed change value, and every
// slice is copied defensively. The owner must still confirm the returned id
// with --yes --plan <id>.
func BuildPlan(in PlanInputs) (Plan, error) {
	id, err := PlanID(in)
	if err != nil {
		return Plan{}, err
	}
	summary := in.Operation + " plan for card " + in.CardID +
		" on adapter " + in.Adapter +
		" account " + strings.TrimSpace(in.Account) +
		" regions " + strings.Join(in.Regions, ",")
	// The instance id is a name in the printed plan only. It is not hashed:
	// adding it to PlanID would invalidate every plan id already printed.
	if id := strings.TrimSpace(in.InstanceID); id != "" {
		summary += " instance " + id
	}
	return Plan{
		ID:        id,
		Operation: in.Operation,
		Summary:   summary,
		Proposals: append([]Proposal(nil), in.Proposals...),
	}, nil
}

// writeField frames a string with its byte length, so no concatenation of
// fields can alias another tuple of fields.
func writeField(h hash.Hash, value string) {
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(len(value)))
	_, _ = h.Write(n[:])
	_, _ = h.Write([]byte(value))
}

func writeCount(h hash.Hash, n int) {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(n))
	_, _ = h.Write(b[:])
}
