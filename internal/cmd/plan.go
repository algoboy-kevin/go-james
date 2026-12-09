// File plan.go: the machine-readable plan verb (v1.3.0 W-2, JMS-80).
//
// `james plan <verb> <card> --json` reuses the A9 preparation and plan
// derivation from start.go with the same injected dependencies: it performs
// one provider read, derives the byte-identical plan id and prints exactly one
// versioned envelope. It carries no --yes and no --plan, so it cannot bill
// anything, and it calls no write sink, so it writes zero bytes.
//
// The envelope names the card's creation-time scope, the cost delta the named
// rate source implies, an advisory expiry, the approval the apply gate
// requires, and the one read the plan performed (R33.3). The read cannot be
// removed: adapter.BuildPlan derives the id from PlanID over the observation's
// facts and the proposals Propose derives from them, and the billed verb
// re-derives the same id from a fresh observation before it writes. A read-free
// plan would print an id the billed verb could never match unless the whole
// apply path moved to stored observations, which would weaken the drift
// refusal. The deviation is recorded on issue #76 and in R33's Acceptance body.
package cmd

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/status"
)

// planCommand is the envelope command and Registry key of the plan verb.
const planCommand = "plan"

const (
	// planTTL is the advertised lifetime of a printed plan, measured from the
	// injected plan stamp. It is advisory and nothing refuses on it: the apply
	// gate compares the plan id, which is stronger than a timestamp, because a
	// plan whose cloud inputs moved derives a different id and is refused as
	// stale before any billed call. The TTL exists so a script can show an
	// owner how long the printed plan is meant to stay meaningful.
	planTTL = 15 * time.Minute

	// planUnknown is the printed figure for a plan fact the named sources do
	// not determine. It is never a guessed value and never a substitute zero.
	planUnknown = "UNKNOWN"
)

// planChangeRow is the JSON shape of one proposed change. It is a local
// projection on purpose: adapter.Proposal embeds propose.Change with no json
// tags, so marshalling the plan's proposals directly would print Go field
// names on the wire.
type planChangeRow struct {
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
	How   string `json:"how"`
}

// planScope is the JSON shape of the envelope's scope member: the account the
// card was created in and the region set the plan commits to. It repeats the
// account/regions members beside it on purpose — those two stay exactly as the
// frozen surface printed them, and this object names the pair as one fact (W-1).
type planScope struct {
	Account string   `json:"account"`
	Regions []string `json:"regions"`
}

// planOperation maps the verb's first positional argument onto the billed
// operation it derives a plan for. A verb james does not implement is typed
// CAPABILITY.NOT_SUPPORTED (R41.3): no grant would make it work, so the error
// names a scope gap in james and carries no IAM hint. Any other unknown value
// keeps the existing stable code and is refused before a card is read or a
// provider is built.
func planOperation(raw string) (string, error) {
	verb := strings.TrimSpace(raw)
	switch verb {
	case adapter.StartOp, adapter.StopOp, adapter.DestroyOp:
		return verb, nil
	}
	if gates.IsUnimplementedVerb(verb) {
		finding := gates.CapabilityFinding("", verb)
		return "", refuse(adapter.Refusal{
			Code:    finding.Code,
			Field:   finding.Field,
			Message: finding.Message,
			Fix:     finding.Fix,
		})
	}
	return "", refuse(adapter.Refusal{
		Code:    adapter.UnknownOperationCode,
		Field:   "verb",
		Message: "plan is only for a billed start, stop or destroy",
		Fix:     "run 'james plan start|stop|destroy <card> --json'",
	})
}

// planCardID is the card id the envelope names: the immutable id the card
// records, or its file name when the card carries none.
func planCardID(p *prepared) string {
	if id := strings.TrimSpace(p.card.ID); id != "" {
		return id
	}
	return p.name
}

// postChangeCard is the card the plan will record once it is applied. A billed
// start, stop or destroy records exactly one observed-state move and no other
// field (internal/cmd start.go mutateStart, stop.go mutateStop, destroy.go
// mutateDestroy), so the post-change card differs from the stored one in
// observed.state alone. Keeping this in one place means the cost delta is
// derived from the change the verb actually makes rather than from a guess.
func postChangeCard(op string, card model.Card) model.Card {
	after := card
	switch op {
	case adapter.StartOp:
		after.Observed.State = "active"
	case adapter.StopOp:
		after.Observed.State = "stopped"
	case adapter.DestroyOp:
		after.Observed.State = "destroyed"
	}
	return after
}

// planCostDelta is the per-day change this plan implies, taken from the card's
// named rate source only. Both sides use derivedCost (internal/cmd/list.go),
// the one call site of status.CostPerDay that list, show and status print, so a
// plan can never disagree with the read verbs about a price, and no figure is
// invented here.
//
// A card with no named source, no rate or an unusable rate derives "?", so the
// delta is the literal UNKNOWN, never a number and never zero. When both sides
// are priced, the delta is their difference: the shipped cost rule reads
// declared.rate_source/hourly_rate/monthly_rate, and no billed plan changes a
// declared field, so a priced card's delta is "0.00". That is a measured
// consequence of the one cost rule, not a placeholder: a start, stop or
// destroy reconditions observed.state, which the rule does not read. Recording
// a nonzero reclaim would need a stopped/destroyed rate the card does not
// carry, and inventing one is exactly what A5/PRD §7 forbid.
func planCostDelta(cardID string, op string, card model.Card) string {
	before := derivedCost(cardID, card)
	// R50.2: a figure of record that gates money must fail closed. If any
	// component the delta reads is a fixture, the delta is "?" - a fixture
	// informs a draft but never authorises a billed apply.
	if status.AnyFixture(before.Sources) {
		return status.Unknown
	}
	beforeCents, beforeOK := planCents(before.PerDay)
	afterCents, afterOK := planCents(derivedCost(cardID, postChangeCard(op, card)).PerDay)
	if !beforeOK || !afterOK {
		return planUnknown
	}
	return planFormatCents(afterCents - beforeCents)
}

// planCents parses a two-place dollars-per-day figure as whole cents. It
// accepts only what status.CostPerDay emits and refuses everything else,
// including the UNKNOWN figure "?", so an unknown cost can never become 0.
func planCents(perDay string) (int64, bool) {
	whole, frac, ok := strings.Cut(strings.TrimSpace(perDay), ".")
	if !ok || whole == "" || len(frac) != 2 {
		return 0, false
	}
	dollars, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || dollars < 0 {
		return 0, false
	}
	cents, err := strconv.ParseInt(frac, 10, 64)
	if err != nil || cents < 0 || cents > 99 {
		return 0, false
	}
	return dollars*100 + cents, true
}

// planFormatCents renders a signed whole-cent delta with two places.
func planFormatCents(cents int64) string {
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	return fmt.Sprintf("%s%d.%02d", sign, cents/100, cents%100)
}

// planExpiresAt is the advisory expiry of a printed plan: the injected plan
// stamp plus planTTL, in RFC3339 UTC. The stamp is the caller-supplied value
// the change log already uses (ActionDeps.At), so this file still reads no
// clock; a stamp that cannot be parsed yields UNKNOWN rather than a guessed
// instant.
func planExpiresAt(at string) string {
	stamp, err := time.Parse(time.RFC3339, strings.TrimSpace(at))
	if err != nil {
		return planUnknown
	}
	return stamp.UTC().Add(planTTL).Format(time.RFC3339)
}

// planRequiresApproval reports whether applying this plan needs the owner's
// explicit confirmation. It is derived from the A9 gate, not hardcoded: the
// gate refuses a confirmed apply that carries no exact plan id, so the answer
// follows the gate if that rule ever changes. A plan that the gate would let
// through unconfirmed does not need approval.
func planRequiresApproval(name, op string) bool {
	return string(gates.PlanRequiredGate(name, op, true, "").Code) == string(gates.PlanRequired)
}

// planEnvelopeFields is the one payload shape for a printed plan. The plan
// verb and destroy --json both use it, so the same facts are named in the same
// order on both surfaces and the Registry has one field order to pin. The
// order is: identity, scope, the display facts the frozen surface already
// carried, the plan's changes, then the R33.3 facts (cost delta, expiry,
// approval, the named read), then the summary. at is the injected plan stamp
// the expiry is measured from.
func planEnvelopeFields(op string, p *prepared, plan adapter.Plan, at string, strict bool) []output.Field {
	changes := make([]planChangeRow, 0, len(plan.Proposals))
	for _, proposal := range plan.Proposals {
		changes = append(changes, planChangeRow{
			Field: proposal.Field, From: proposal.From, To: proposal.To, How: proposal.How,
		})
	}
	cardID := planCardID(p)
	cost := derivedCost(cardID, p.card)
	fields := []output.Field{
		output.Field{Name: "plan_id", Value: plan.ID},
		output.Field{Name: "verb", Value: op},
		output.Field{Name: "card", Value: cardID},
		output.Field{Name: "scope", Value: planScope{
			Account: p.account, Regions: append([]string{}, p.regions...),
		}},
		output.Field{Name: "adapter", Value: p.card.Adapter},
		output.Field{Name: "account", Value: p.account},
		output.Field{Name: "regions", Value: append([]string{}, p.regions...)},
		output.Field{Name: "instance_id", Value: strings.TrimSpace(p.card.Observed.ProviderID)},
		output.Field{Name: "changes", Value: changes},
		output.Field{Name: "cost_delta", Value: planCostDelta(cardID, op, p.card)},
	}
	if sources := priceSourceObject(cost.Sources); sources != nil {
		fields = append(fields, output.Field{Name: "price_source", Value: sources})
	}
	return append(fields,
		output.Field{Name: "expires_at", Value: planExpiresAt(at)},
		output.Field{Name: "requires_approval", Value: planRequiresApproval(p.name, op)},
		output.Field{Name: "source", Value: p.how},
		output.Field{Name: "summary", Value: plan.Summary},
	)
}

// printPlan is the one text rendering of a plan, shared by the plan verb and
// each billed verb's plan step, so both surfaces cannot drift. The first two
// lines are the frozen spelling; the lines after them are the R41 preflight
// facts: every warning (POLICY.PARTIAL, and a downgraded POLICY.MISSING), the
// permissions stamp when a probe ran, and the storage and per_day figures the
// probe did or did not fill. A denied disk probe leaves storage unknown and
// per_day ? (R41.2), never an instance-only figure that omits the disk.
func printPlan(c *cobra.Command, op string, p *prepared, plan adapter.Plan) {
	out := c.OutOrStdout()
	strict := strictPrices(c)
	fmt.Fprintf(out, "%s plan %s: %s\n", op, plan.ID, plan.Summary)
	fmt.Fprintf(out, "%s: 0 files written; apply with --yes --plan %s\n", op, plan.ID)
	for _, f := range p.preflight {
		fmt.Fprintf(out, "%s: %s [%s]: %s\n  fix: %s\n", f.Card, f.Field, f.Code, f.Message, f.Fix)
	}
	if p.permissions != "" {
		fmt.Fprintf(out, "permissions: %s\n", p.permissions)
	}
	fmt.Fprintf(out, "storage: %s\n", p.storageLabel())
	marker := ""
	if !strict {
		marker = priceMarker(p.card, derivedCost(planCardID(p), p.card).Sources)
	}
	fmt.Fprintf(out, "per_day: %s%s\n", p.perDayLabel(op, strict), marker)
}

// FixturePriceApplyCode refuses --yes on a plan whose cost delta is
// fixture-backed. R50.2: a fixture informs a draft but never authorises money.
// The plan id is still issued; only the apply is blocked.
const FixturePriceApplyCode = "PRICE.FIXTURE_APPLY_REFUSED"

// fixturePriceApplyRefusal is the one apply-gate refusal for a fixture-backed
// price (R50.2). It names the component and the exact command that fixes it,
// and returns nil when every component is a probe, an overlay or a manual
// entry, so a priced plan applies exactly as it did in v1.6.0.
func fixturePriceApplyRefusal(cardID string, card model.Card) error {
	cost := derivedCost(cardID, card)
	if !status.AnyFixture(cost.Sources) {
		return nil
	}
	components := status.FixtureComponents(cost.Sources)
	fixes := make([]string, 0, len(components))
	for _, component := range components {
		fixes = append(fixes, "'"+priceProbeCommand(card, component)+"'")
	}
	return refuse(adapter.Refusal{
		Code:  FixturePriceApplyCode,
		Field: "price_source",
		Message: "this plan's cost is backed by a fixture price for " + strings.Join(components, ", ") +
			": a fixture may inform a draft but never authorise a billed apply",
		Fix: "run " + strings.Join(fixes, ", then ") + " to record a real price, then print and apply a fresh plan",
	})
}

// storageLabel is the disk a reader sees on the plan: the card's declared disk
// when the adapter could read one, and "unknown" when the optional
// DescribeVolumes probe was denied. It never prints "0 GB".
func (p *prepared) storageLabel() string {
	if p.volumesUnknown {
		return "unknown"
	}
	if label := model.DiskLabel(p.card.Declared.StorageGB, p.card.Declared.VolumeType); label != "" {
		return label
	}
	return "unknown"
}

// perDayLabel is the plan's per-day figure from the one cost rule. A denied
// disk probe makes it "?" because the total would understate a machine whose
// disk cost is unproven (R43/F16, R41.2).
func (p *prepared) perDayLabel(op string, strict bool) string {
	if p.volumesUnknown {
		return status.Unknown
	}
	return status.RenderCost(derivedCost(planCardID(p), postChangeCard(op, p.card)), strict)
}

// newPlanVerb is the production spelling registered on the root command.
func newPlanVerb() *cobra.Command { return newPlanVerbWith(defaultActionDeps()) }

// NewPlanVerbWithProber is the plan verb with the preflight seam injected, the
// same shape as NewShowVerbWithRunner: production uses newPlanVerb, tests
// drive a fake prober and touch no network. A nil prober runs no preflight.
func NewPlanVerbWithProber(deps ActionDeps, prober gates.Prober) *cobra.Command {
	deps.Prober = prober
	return newPlanVerbWith(deps)
}

// newPlanVerbWith builds the plan command around injected side effects. The
// positional card keeps the existing billed flow: the printed id is applied
// with `james <verb> <card> --yes --plan <id>`, never by an id alone.
// Without --json it prints the same text lines the verb's plan step does,
// so both surfaces derive one id and the text surface is byte-identical to it.
func newPlanVerbWith(deps ActionDeps) *cobra.Command {
	c := &cobra.Command{
		Use:   "plan <verb> <card>",
		Short: "print a billed plan (start, stop or destroy) as text or one JSON envelope",
		Args:  cobra.ExactArgs(2),
	}
	c.Flags().String(adapter.AccountFlag, "", "named credential profile or context (never a key, token or password)")
	c.Flags().StringSlice(adapter.RegionFlag, nil, "cloud region or scope; repeatable")
	c.Flags().String(adapter.HowFlag, "", "named command or API that observed the facts")
	c.Flags().Bool("json", false, "print one versioned JSON envelope instead of the text plan")
	// --best-effort is per verb (S10 §6 ruling 1): the risk belongs to this one
	// plan. It downgrades POLICY.MISSING to a warning and stamps the plan
	// permissions: unverified; it cannot reach CAPABILITY.NOT_SUPPORTED.
	c.Flags().Bool(bestEffortFlag, false, "downgrade a POLICY.MISSING preflight to a warning; the plan is stamped permissions: unverified and still needs --yes")
	c.RunE = func(c *cobra.Command, args []string) error {
		op, err := planOperation(args[0])
		if err != nil {
			return err
		}
		jsonOut, err := c.Flags().GetBool("json")
		if err != nil {
			return &verbError{name: planCommand, err: err}
		}
		f := readActionFlags(c, args[1:], false)
		p, err := prepareAction(deps, f)
		if err != nil {
			return err
		}
		f.account, f.regions = p.account, p.regions
		plan, err := planFor(op, p, f)
		if err != nil {
			return err
		}
		if jsonOut {
			return emitEnvelope(c, planCommand, true, nil, ExitOK, planEnvelopeFields(op, p, plan, deps.At, strictPrices(c))...)
		}
		printPlan(c, op, p, plan)
		return nil
	}
	return c
}
