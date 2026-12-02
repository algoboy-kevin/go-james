// File destroy.go: the real, plan-gated destroy verb (design T9).
//
// It reuses the A9 two-step gate from start.go: printing a plan writes
// nothing, and only an exact plan id plus --yes reaches the provider. The
// difference is the provider id: the card's observed.provider_id is copied
// into adapter.Options.InstanceID, so terminate-instances targets exactly the
// instance the plan named. A refusal returns before the single Sink.Write, so
// the card bytes are unchanged. This verb is text-only: it emits no
// output.Field and is deliberately not registered in root.go by this card.
package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/fields"
	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/model"
)

// destroyJSONFlag is accepted for flag-surface parity. This verb is text
// only, so the accepted flag never emits an output.Field; the output
// contract is unchanged.
const destroyJSONFlag = "json"

// NewDestroyVerb is the production spelling; it is not registered in
// root.go by this card (the front-door gap is reported in the handoff).
func NewDestroyVerb() *cobra.Command { return newDestroyVerbWith(defaultActionDeps()) }

// newDestroyVerbWith builds the destroy command with injected side effects.
func newDestroyVerbWith(deps ActionDeps) *cobra.Command {
	c := &cobra.Command{
		Use:   "destroy <card>",
		Short: "plan a real terminate-instances destroy, or apply its exact plan with --yes --plan <id>",
		Args:  cobra.ExactArgs(1),
	}
	bindActionFlags(c, true) // --account, --region, --how, --plan, --yes, --reason
	c.Flags().Bool(destroyJSONFlag, false, "accepted for flag parity; destroy prints text only")
	c.RunE = func(c *cobra.Command, args []string) error {
		f := readActionFlags(c, args, true)
		// A terminate-instances call targets exactly one region and the plan
		// id commits to that region set, so the gate is closed before a plan
		// can be printed for a target that could not be applied.
		if len(f.regions) == 0 {
			return refuse(adapter.Refusal{Code: adapter.RegionRequiredCode, Field: adapter.RegionFlag,
				Message: "a destroy needs the one region the plan named",
				Fix:     "pass --region <region-id>, for example --region us-east-1"})
		}
		if len(f.regions) > 1 {
			return refuse(adapter.Refusal{Code: adapter.RegionAmbiguousCode, Field: adapter.RegionFlag,
				Message: "a destroy targets exactly one region",
				Fix:     "print the plan with one --region and apply that exact id"})
		}
		p, err := prepareAction(deps, f)
		if err != nil {
			return err
		}
		plan, err := planFor(adapter.DestroyOp, p, f)
		if err != nil {
			return err
		}
		return applyDestroy(c, deps, p, f, plan)
	}
	return c
}

// applyDestroy is the destroy spelling of the A9 gate. It mirrors applyPlan
// but calls a.Destroy and carries the exact provider id and reason. Nothing
// is written until after the billed call has succeeded.
func applyDestroy(c *cobra.Command, deps ActionDeps, p *prepared, f actionFlags, plan adapter.Plan) error {
	if !f.yes && f.planID == "" {
		fmt.Fprintf(c.OutOrStdout(), "%s plan %s: %s\n", adapter.DestroyOp, plan.ID, plan.Summary)
		fmt.Fprintf(c.OutOrStdout(), "%s: 0 files written; apply with --yes --plan %s\n", adapter.DestroyOp, plan.ID)
		return nil
	}

	if finding := gates.PlanRequiredGate(p.name, adapter.DestroyOp, f.yes, f.planID); finding.Code != "" {
		return refuse(adapter.Refusal{
			Code: finding.Code, Field: "plan", Message: finding.Message, Fix: finding.Fix,
		})
	}
	opt := adapter.Options{
		Account: f.account, Regions: f.regions, How: f.how,
		PlanID: f.planID, Yes: f.yes,
	}
	if err := adapter.Validate(adapter.DestroyOp, opt); err != nil {
		if refusal, ok := err.(adapter.Refusal); ok {
			return refuse(refusal)
		}
		return err
	}
	if f.planID != plan.ID {
		return refuseText("stale_plan", adapter.PlanFlag,
			"the plan id no longer matches the current cloud inputs",
			fmt.Sprintf("print a fresh plan with 'james destroy %s' and apply that exact id", p.name))
	}
	if strings.TrimSpace(f.reason) == "" {
		return refuse(adapter.Refusal{
			Code: adapter.ReasonRequiredCode, Field: "reason",
			Message: "a destroy must record why the machine was retired",
			Fix:     "pass a short plain reason such as --reason \"owner retired the machine\"",
		})
	}
	if adapter.SecretShaped(f.reason) {
		return refuse(adapter.Refusal{
			Code: adapter.SecretValueCode, Field: "reason",
			Message: "a credential value is refused as a reason; use a plain explanation",
			Fix:     "pass a short plain reason such as --reason \"owner retired the machine\"",
		})
	}

	// Render the post-destroy card in memory before the billed call. A gate
	// that fires here refuses without ever billing the provider.
	updatedBody, err := mutateDestroy(deps)(p, f)
	if err != nil {
		return err
	}
	p.body = updatedBody
	data, err := renderAppliedCard(p)
	if err != nil {
		return err
	}

	a, err := p.newAdapter()
	if err != nil {
		return err
	}
	confirmed := adapter.Options{
		Account: f.account, Regions: f.regions, How: f.how,
		PlanID: plan.ID, Yes: true,
		InstanceID: p.card.Observed.ProviderID,
		Reason:     f.reason,
	}
	applied, err := a.Destroy(confirmed)
	if err != nil {
		if refusal, ok := err.(adapter.Refusal); ok {
			return refuse(refusal)
		}
		return err
	}
	if applied.ID != plan.ID || applied.Operation != adapter.DestroyOp {
		return refuseText("plan_mismatch", adapter.PlanFlag,
			"the adapter did not accept the exact plan id",
			"print a fresh plan and apply that exact id")
	}

	if err := deps.Sink.Write(p.name, data); err != nil {
		return fmt.Errorf("write card %q: %w", p.name, err)
	}
	fmt.Fprintf(c.OutOrStdout(), "%s: applied plan %s to %s (1 write)\n", adapter.DestroyOp, plan.ID, p.name)
	return nil
}

// mutateDestroy records the terminal state, the reason and the destruction
// stamp in memory only. The card model has no reason or timestamp field, so
// the preserved Markdown body carries them alongside the kept change log.
func mutateDestroy(deps ActionDeps) cardMutation {
	return func(p *prepared, f actionFlags) ([]byte, error) {
		reason := strings.TrimSpace(f.reason)
		p.card.Observed.State = "destroyed"
		body := withReason(p.body, reason)
		body = appendDestroyRecord(body, deps.At, reason)
		p.card.ChangeLog = append(p.card.ChangeLog, model.Change{
			Field: "observed.state", Verb: string(fields.Observe), How: f.how, At: deps.At,
		})
		if finding := gates.DeletedCardGate(p.name, p.card.Observed.State, reason, len(p.card.ChangeLog) != 0); finding.Code != "" {
			return nil, refuse(adapter.Refusal{
				Code: finding.Code, Field: finding.Field,
				Message: finding.Message, Fix: finding.Fix,
			})
		}
		return body, nil
	}
}

// appendDestroyRecord writes the destruction stamp and actor into the body.
// The reason is also written as a plain Reason: line so the A6 terminal gate
// can read it; no credential value is accepted by either line.
func appendDestroyRecord(body []byte, at, reason string) []byte {
	text := string(body)
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	text += "DestroyedAt: " + strings.TrimSpace(at) + "\n"
	text += "DestroyedBy: " + strings.TrimSpace(reason) + "\n"
	return []byte(text)
}
