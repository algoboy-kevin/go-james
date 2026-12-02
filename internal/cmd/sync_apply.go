// File sync_apply.go: the apply path of `sync --apply` (ARCHITECTURE A9, PRD
// §§7, 9, 13 requirement 8). The parent owns adding --apply to the read-only
// sync verb and wiring the real store; this file owns the second step: derive
// the billed operation from the state proposal, recompute the plan id, and
// write only after --yes and that exact id match.

package cmd

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/fields"
	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/model"
)

// NewSyncApplyVerb builds the apply command object. It takes the same card
// argument and the same two-step flags as start and stop; the operation is
// derived from the observed state change rather than chosen by the caller.
func NewSyncApplyVerb(deps ActionDeps) *cobra.Command {
	c := &cobra.Command{
		Use:   "sync --apply <card>",
		Short: "apply the exact sync plan with --yes --plan <id>",
		Args:  cobra.ExactArgs(1),
	}
	bindActionFlags(c, true)
	c.RunE = func(c *cobra.Command, args []string) error {
		f := readActionFlags(c, args, true)
		return runSyncApply(c, deps, f)
	}
	return c
}

// runSyncApply is the shared second step used by the standalone command and
// by `sync --apply` on the root command.
func runSyncApply(c *cobra.Command, deps ActionDeps, f actionFlags) error {
	p, err := prepareAction(deps, f)
	if err != nil {
		return err
	}
	f.account = p.account
	op, err := syncOperation(p)
	if err != nil {
		return err
	}
	plan, err := planFor(op, p, f)
	if err != nil {
		return err
	}
	return applyPlan(c, deps, p, op, f, plan, mutateSync(deps))
}

// syncOperation maps the proposed state to one of the two billed operations.
// A plan id commits to the operation, so a different state proposal changes
// the id and is refused at apply time.
func syncOperation(p *prepared) (string, error) {
	target := ""
	for _, proposal := range p.proposals {
		if proposal.Field == "state" {
			target = proposal.To
		}
	}
	switch target {
	case "active", "draft":
		return adapter.StartOp, nil
	case "stopped", "destroyed":
		return adapter.StopOp, nil
	case "":
		return "", refuseText("no_billed_change", "plan",
			"sync found no observed state change to apply",
			"print a plan first; only an observed state change can be applied")
	default:
		finding := gates.UnsupportedStateGate(p.name, target)
		return "", refuse(adapter.Refusal{
			Code: finding.Code, Field: finding.Field,
			Message: finding.Message, Fix: finding.Fix,
		})
	}
}

// mutateSync writes only observed fields, each through the A4 ownership gate,
// and reconciles a machine that went away into the terminal destroyed state
// with a reason and a kept change log. No card is ever removed.
func mutateSync(deps ActionDeps) cardMutation {
	return func(p *prepared, f actionFlags) ([]byte, error) {
		body := p.body
		for _, proposal := range p.proposals {
			path := "observed." + proposal.Field
			if finding := gates.FieldOwnerGate(p.name, path, fields.Observe); finding.Code != "" {
				return nil, refuse(adapter.Refusal{
					Code: finding.Code, Field: finding.Field,
					Message: finding.Message, Fix: finding.Fix,
				})
			}
			if err := assignObserved(&p.card, proposal.Field, proposal.To); err != nil {
				return nil, err
			}
			p.card.ChangeLog = append(p.card.ChangeLog, model.Change{
				Field: path, Verb: string(fields.Observe), How: proposal.How, At: deps.At,
			})
		}

		reason := strings.TrimSpace(f.reason)
		switch p.card.Observed.State {
		case "absent", "deleted", "gone", "removed":
			if reason == "" {
				return nil, refuseText("reason_required", "reason",
					"a machine that went away needs a reason to move to destroyed",
					"pass --reason \"<plain explanation>\"")
			}
			p.card.Observed.State = "destroyed"
			body = withReason(body, reason)
		case "destroyed":
			if reason == "" {
				return nil, refuseText("reason_required", "reason",
					"a destroyed machine needs a reason",
					"pass --reason \"<plain explanation>\"")
			}
			body = withReason(body, reason)
		}
		if finding := gates.DeletedCardGate(p.name, p.card.Observed.State, reason, len(p.card.ChangeLog) != 0); finding.Code != "" {
			return nil, refuse(adapter.Refusal{
				Code: finding.Code, Field: finding.Field,
				Message: finding.Message, Fix: finding.Fix,
			})
		}
		return body, nil
	}
}
