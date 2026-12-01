// Package cmd is the james command surface (ARCHITECTURE A7). This file binds the
// observe verb to the pure evidence resolver and the single-writer ownership
// table. The command does no file, cloud or clock I/O of its own: every gate
// runs before the injected sink is reached, so a refusal cannot write.
package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/fields"
	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
)

const observeName = "observe"

// observeUsage is the retry text for argument-level refusals. Field-level
// refusals use fields.RetryCommand instead, so ownership text has one source.
const observeUsage = `james observe <card> <field>=<value> --how "<command you ran or API you read>"`

// Observation is one gated observation handed to the write boundary.
type Observation struct {
	Card  string
	Field string
	Value string
	How   string
}

// ObserveSink is the write boundary. It is called at most once and only after
// every gate passes; a refusal never reaches it.
type ObserveSink func(Observation) error

// Gate runs every rule that must pass before an observation may be written.
// It calls gates.ResolveEvidence for --how and internal/fields for ownership,
// so neither rule is duplicated here. Findings keep their supplied order:
// evidence first, then ownership.
func Gate(obs Observation) []model.Finding {
	var out []model.Finding
	if _, finding, ok := gates.ResolveEvidence(obs.Card, "how", obs.How); !ok {
		out = append(out, finding)
	}
	if finding, refused := fields.CheckWrite(fields.Observe, obs.Field); refused {
		out = append(out, finding)
	}
	return out
}

// Apply gates one observation and, only when every gate passes, writes the
// single observed field and appends one change-log entry. It never touches a
// declared or derived field, and on refusal it leaves the card byte-for-byte
// unchanged. Card and Change are the pure model types: no clock is read.
func Apply(card *model.Card, obs Observation) []model.Finding {
	if card == nil {
		return []model.Finding{{
			Code: "no_card", Severity: model.SeverityError, Card: obs.Card,
			Field: "card", Message: "observe needs a card to update", Fix: observeUsage,
		}}
	}
	findings := Gate(obs)
	if len(findings) != 0 {
		return findings
	}
	setObserved(card, obs.Field, obs.Value)
	card.ChangeLog = append(card.ChangeLog, model.Change{
		Field: obs.Field,
		Verb:  string(fields.Observe),
		How:   obs.How,
	})
	return nil
}

// setObserved is struct plumbing only. Whether the field may be written is
// decided solely by internal/fields via CheckWrite above.
func setObserved(card *model.Card, name, value string) {
	switch name {
	case "state":
		card.Observed.State = value
	case "address":
		card.Observed.Address = value
	case "size":
		card.Observed.Size = value
	case "specs":
		card.Observed.Specs = value
	case "running_build":
		card.Observed.RunningBuild = value
	case "provider_id":
		card.Observed.ProviderID = value
	}
}

// NewObserveVerb builds the observe command with an injected write boundary.
// A nil sink makes a successful observation report the gate result without
// persisting it; a caller that owns the store supplies the real sink.
func NewObserveVerb(sink ObserveSink) *cobra.Command {
	cmd := &cobra.Command{
		Use:           observeName,
		Short:         "record one observed field with a --how source",
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope")
	cmd.Flags().String("adapter", "", "adapter name")
	cmd.Flags().String("how", "", "command run or API read")
	cmd.RunE = func(c *cobra.Command, args []string) error {
		jsonFlag, err := c.Flags().GetBool("json")
		if err != nil {
			return &verbError{name: observeName, err: err}
		}
		how, err := c.Flags().GetString("how")
		if err != nil {
			return &verbError{name: observeName, err: err}
		}

		refuse := func(code, message, fix string) error {
			refusal := &refusalError{Code: code, Message: message, Fix: fix}
			if !jsonFlag {
				return &verbError{name: observeName, err: refusal}
			}
			line, err := output.BuildEnvelope(observeName, false, output.Finding{
				Code: code, Message: message, Fix: fix,
			})
			if err != nil {
				return &verbError{name: observeName, err: err}
			}
			fmt.Fprintln(c.OutOrStdout(), string(line))
			return &verbError{name: observeName, err: &exitStatus{code: ExitFindings}}
		}

		// Findings from Gate already carry path, field and fix; print them
		// verbatim on text and ship them as one envelope on --json.
		refuseFindings := func(findings []model.Finding) error {
			if jsonFlag {
				first := findings[0]
				line, err := output.BuildEnvelope(observeName, false,
					output.Finding{Code: first.Code, Message: first.Message, Fix: first.Fix},
					output.Field{Name: "findings", Value: findings})
				if err != nil {
					return &verbError{name: observeName, err: err}
				}
				fmt.Fprintln(c.OutOrStdout(), string(line))
				return &verbError{name: observeName, err: &exitStatus{code: ExitFindings}}
			}
			for _, f := range findings {
				fmt.Fprintf(c.OutOrStdout(), "%s: %s [%s]: %s\n  fix: %s\n",
					f.Card, f.Field, f.Code, f.Message, f.Fix)
			}
			return &verbError{name: observeName, err: &exitStatus{code: ExitFindings}}
		}

		switch {
		case len(args) == 0:
			return refuse("no_card", "observe needs a card path", observeUsage)
		case len(args) == 1:
			return refuse("no_assignment", "observe needs a field=value assignment", observeUsage)
		case len(args) > 2:
			return refuse("too_many_args", "observe takes one card and one field=value", observeUsage)
		}
		eq := strings.IndexByte(args[1], '=')
		if eq <= 0 {
			return refuse("bad_assignment", `observe needs field=value, got "`+args[1]+`"`, observeUsage)
		}

		obs := Observation{
			Card:  args[0],
			Field: args[1][:eq],
			Value: args[1][eq+1:],
			How:   how,
		}
		if findings := Gate(obs); len(findings) != 0 {
			return refuseFindings(findings)
		}
		// Every gate passed: the sink is the only write and it runs once.
		if sink != nil {
			if err := sink(obs); err != nil {
				return &verbError{name: observeName, err: err}
			}
		}
		if jsonFlag {
			line, err := output.BuildEnvelope(observeName, true, nil,
				output.Field{Name: "card", Value: obs.Card},
				output.Field{Name: "field", Value: obs.Field},
				output.Field{Name: "how", Value: obs.How})
			if err != nil {
				return &verbError{name: observeName, err: err}
			}
			fmt.Fprintln(c.OutOrStdout(), string(line))
			return nil
		}
		fmt.Fprintf(c.OutOrStdout(), "observe: %s %s=%s\n", obs.Card, obs.Field, obs.Value)
		return nil
	}
	return cmd
}

// newObserveVerb is the package-local spelling for root registration. The
// parent registers it on the wave branch after this PR lands; this card does
// not edit cmd/james/root.go.
func newObserveVerb() *cobra.Command { return NewObserveVerb(nil) }
