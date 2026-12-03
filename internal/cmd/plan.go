// File plan.go: the machine-readable plan verb (v1.3.0 W-2, JMS-80).
//
// `james plan <verb> <card> --json` reuses the A9 preparation and plan
// derivation from start.go with the same injected dependencies: it performs
// one provider read, derives the byte-identical plan id and prints exactly one
// versioned envelope. It carries no --yes and no --plan, so it cannot bill
// anything, and it calls no write sink, so it writes zero bytes. The envelope
// names only facts adapter.Plan actually carries: there is deliberately no
// expires_at and no cost_delta member, because the plan source holds no clock
// and no cost computation (the exclusion is recorded in the card's report).
package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/output"
)

// planCommand is the envelope command and Registry key of the plan verb.
const planCommand = "plan"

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

// planOperation maps the verb's first positional argument onto the billed
// operation it derives a plan for. An unknown value is refused with the
// existing stable code before a card is read or a provider is built.
func planOperation(raw string) (string, error) {
	switch strings.TrimSpace(raw) {
	case adapter.StartOp:
		return adapter.StartOp, nil
	case adapter.StopOp:
		return adapter.StopOp, nil
	case adapter.DestroyOp:
		return adapter.DestroyOp, nil
	}
	return "", refuse(adapter.Refusal{
		Code:    adapter.UnknownOperationCode,
		Field:   "verb",
		Message: "plan is only for a billed start, stop or destroy",
		Fix:     "run 'james plan start|stop|destroy <card> --json'",
	})
}

// planEnvelopeFields is the one payload shape for a printed plan. The plan
// verb and destroy --json both use it, so the same facts are named in the same
// order on both surfaces and the Registry has one field order to pin.
func planEnvelopeFields(op string, p *prepared, plan adapter.Plan) []output.Field {
	changes := make([]planChangeRow, 0, len(plan.Proposals))
	for _, proposal := range plan.Proposals {
		changes = append(changes, planChangeRow{
			Field: proposal.Field, From: proposal.From, To: proposal.To, How: proposal.How,
		})
	}
	cardID := strings.TrimSpace(p.card.ID)
	if cardID == "" {
		cardID = p.name
	}
	return []output.Field{
		output.Field{Name: "plan_id", Value: plan.ID},
		output.Field{Name: "verb", Value: op},
		output.Field{Name: "card", Value: cardID},
		output.Field{Name: "adapter", Value: p.card.Adapter},
		output.Field{Name: "account", Value: p.account},
		output.Field{Name: "regions", Value: append([]string{}, p.regions...)},
		output.Field{Name: "instance_id", Value: strings.TrimSpace(p.card.Observed.ProviderID)},
		output.Field{Name: "changes", Value: changes},
		output.Field{Name: "summary", Value: plan.Summary},
	}
}

// newPlanVerb is the production spelling registered on the root command.
func newPlanVerb() *cobra.Command { return newPlanVerbWith(defaultActionDeps()) }

// newPlanVerbWith builds the plan command around injected side effects. The
// positional card keeps the existing billed flow: the printed id is applied
// with `james <verb> <card> --yes --plan <id>`, never by an id alone.
// Without --json it prints the same two text lines the verb's plan step does,
// so both surfaces derive one id.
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
			return emitEnvelope(c, planCommand, true, nil, ExitOK, planEnvelopeFields(op, p, plan)...)
		}
		fmt.Fprintf(c.OutOrStdout(), "%s plan %s: %s\n", op, plan.ID, plan.Summary)
		fmt.Fprintf(c.OutOrStdout(), "%s: 0 files written; apply with --yes --plan %s\n", op, plan.ID)
		return nil
	}
	return c
}
