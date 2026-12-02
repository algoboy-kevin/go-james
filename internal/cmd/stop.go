// File stop.go: the plan-gated billed stop verb (ARCHITECTURE A9, PRD §13
// requirement 16, docs/requirements/R16.yaml). There is no delete or destroy
// verb: a retired machine moves to the terminal state destroyed, its reason
// is recorded in the Markdown body, and its change log is preserved.

package cmd

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/fields"
	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/model"
)

// reasonBodyPrefix is the spelling gates.reasonFromBody reads. The card model
// has no reason field, so the optional Markdown body is the only place an
// owner's reason can live without creating a second truth.
const reasonBodyPrefix = "Reason:"

// newStopVerb is the production spelling for root registration.
func newStopVerb() *cobra.Command { return NewStopVerb(defaultActionDeps()) }

// NewStopVerb builds the real stop command object. Without --reason a stop
// lands in stopped; with --reason the machine is retired to destroyed with
// the reason in its body and its change log intact.
func NewStopVerb(deps ActionDeps) *cobra.Command {
	c := &cobra.Command{
		Use:   "stop <card>",
		Short: "plan a billed stop, or apply its exact plan with --yes --plan <id>",
		Args:  cobra.ExactArgs(1),
	}
	bindActionFlags(c, true)
	c.RunE = func(c *cobra.Command, args []string) error {
		f := readActionFlags(c, args, true)
		p, err := prepareAction(deps, f)
		if err != nil {
			return err
		}
		f.account = p.account
		plan, err := planFor(adapter.StopOp, p, f)
		if err != nil {
			return err
		}
		return applyPlan(c, deps, p, adapter.StopOp, f, plan, mutateStop(deps))
	}
	return c
}

func mutateStop(deps ActionDeps) cardMutation {
	return func(p *prepared, f actionFlags) ([]byte, error) {
		reason := strings.TrimSpace(f.reason)
		body := p.body
		if reason != "" {
			p.card.Observed.State = "destroyed"
			body = withReason(body, reason)
		} else {
			p.card.Observed.State = "stopped"
		}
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

// withReason appends the owner's reason to the preserved body. It refuses no
// value: the caller has already checked that the reason is not secret-shaped.
func withReason(body []byte, reason string) []byte {
	text := string(body)
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return []byte(text + reasonBodyPrefix + " " + strings.TrimSpace(reason) + "\n")
}
