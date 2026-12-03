// Command james: the read-only `show` verb (ARCHITECTURE A7, README table).
// It prints one card's detail, its Markdown body or one front-matter section.
// Like every read verb it takes an injected store, supports --json through
// output.BuildEnvelope and writes nothing.
package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/runner"
	"github.com/algoboy-kevin/go-james/internal/status"
)

// NewShowVerb builds the `james show` command: --body, --section, --json and
// one positional card reference (file name, stem or immutable id).
func NewShowVerb(deps ReadDeps) *cobra.Command {
	return NewShowVerbWithRunner(deps, runner.ExecRunner{})
}

// NewShowVerbWithRunner injects the watch-probe seam for tests. Production
// callers use NewShowVerb; both share the exact same read and render path.
func NewShowVerbWithRunner(deps ReadDeps, probeRunner runner.Runner) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "show [card]",
		Short: "print one card's detail or body",
		Args:  cobra.MaximumNArgs(1),
	}
	cmd.Flags().Bool("body", false, "print the Markdown body")
	cmd.Flags().String("section", "", "print one section: id, name, adapter, declared, observed, watch, derived, change_log or body")
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope")
	cmd.RunE = func(c *cobra.Command, args []string) error { return runShow(c, deps, args, probeRunner) }
	return cmd
}

func newShowVerb() *cobra.Command { return NewShowVerb(ReadDeps{}) }

func runShow(c *cobra.Command, deps ReadDeps, args []string, probeRunner runner.Runner) error {
	asJSON, err := c.Flags().GetBool("json")
	if err != nil {
		return err
	}
	bodyOnly, err := c.Flags().GetBool("body")
	if err != nil {
		return err
	}
	section, err := c.Flags().GetString("section")
	if err != nil {
		return err
	}
	if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		refusal := output.Finding{
			Code:    "show_argument_missing",
			Message: "show needs one card reference",
			Fix:     "run james list --json, then show <file name or id>",
		}
		if asJSON {
			if err := emitEnvelope(c, "show", false, refusal, 2); err != nil {
				return err
			}
			return &readExit{Code: 2, Message: refusal.Message, Fix: refusal.Fix}
		}
		return &readExit{Code: 2, Message: refusal.Message, Fix: refusal.Fix}
	}

	resolved, err := resolveDeps(deps)
	if err != nil {
		return unreadable("show", err)
	}
	deps = resolved
	cards, findings, err := readStore(deps)
	if err != nil {
		return unreadable("show", err)
	}
	ref := strings.TrimSpace(args[0])
	item, found := findCard(cards, ref)
	if !found {
		gate := gates.UnresolvedRefGate(ref, "id", ref)
		refusal := output.Finding{Code: gate.Code, Message: gate.Message, Fix: gate.Fix}
		if asJSON {
			if err := emitEnvelope(c, "show", false, refusal, 1,
				output.Field{Name: "findings", Value: findings},
			); err != nil {
				return err
			}
			return &readExit{Code: 1, Message: gate.Message, Fix: gate.Fix}
		}
		findingText(c.OutOrStdout(), gate)
		return &readExit{Code: 1, Message: gate.Message, Fix: gate.Fix}
	}

	cost := derivedCost(item.name, item.card)
	sectionResult := status.Derive(item.card, watchFacts(item.card, probeRunner), deps.Now())
	sectionResult.Card = item.name
	sectionResult.Findings = status.WithCard(item.name, sectionResult.Findings)
	if asJSON {
		ok := len(findings) == 0 && cost.Finding.Code == ""
		allFindings := append(append([]model.Finding(nil), findings...), sectionResult.Findings...)
		var refusal any
		if !ok {
			f := findings
			if len(f) == 0 {
				f = []model.Finding{cost.Finding}
			}
			refusal = showRefusal(f[0])
		}
		if err := emitEnvelope(c, "show", ok, refusal, 1,
			output.Field{Name: "card", Value: item.card},
			output.Field{Name: "body", Value: string(item.body)},
			output.Field{Name: "section", Value: section},
			output.Field{Name: "cost_per_day", Value: cost.PerDay},
			output.Field{Name: "findings", Value: allFindings},
		); err != nil {
			return err
		}
	} else {
		switch {
		case bodyOnly:
			fmt.Fprint(c.OutOrStdout(), string(item.body))
		case section != "":
			text, ok := showSection(item, section, sectionResult)
			if !ok {
				f := output.Finding{
					Code:    "show_section_unknown",
					Message: "show does not know section " + section,
					Fix:     "use id, name, adapter, declared, observed, watch, derived, change_log or body",
				}
				return &readExit{Code: 2, Message: f.Message, Fix: f.Fix}
			}
			fmt.Fprint(c.OutOrStdout(), text)
		default:
			fmt.Fprintf(c.OutOrStdout(), "id: %s\nname: %s\nadapter: %s\nstate: %s\ncost/day: %s\n",
				item.card.ID, item.card.Name, item.card.Adapter,
				item.card.Observed.State, cost.PerDay)
			fmt.Fprintf(c.OutOrStdout(), "liveness: %s\nfreshness: %s\nservices: %s\n",
				sectionResult.Liveness, sectionResult.Freshness, strings.Join(sectionResult.Services, ","))
			for _, f := range sectionResult.Findings {
				findingText(c.OutOrStdout(), f)
			}
		}
		for _, f := range findings {
			findingText(c.OutOrStdout(), f)
		}
	}
	if len(findings) != 0 || cost.Finding.Code != "" {
		return &readExit{Code: 1, Message: "show reported one or more findings", Fix: "fix the findings and run show again"}
	}
	return nil
}

// showSection renders one front-matter section through yaml.Marshal, so it
// cannot drift from the model's field names. No credential value is read.
func showSection(item listCardRecord, section string, derived status.DerivedSection) (string, bool) {
	var value any
	switch section {
	case "id":
		value = item.card.ID
	case "name":
		value = item.card.Name
	case "adapter":
		value = item.card.Adapter
	case "declared":
		value = item.card.Declared
	case "observed":
		value = item.card.Observed
	case "watch":
		value = item.card.Watch
	case "derived":
		value = derived
	case "change_log":
		value = item.card.ChangeLog
	case "body":
		return string(item.body), true
	default:
		return "", false
	}
	data, err := yaml.Marshal(value)
	if err != nil {
		return "", false
	}
	return string(data), true
}

func showRefusal(f model.Finding) output.Finding {
	return output.Finding{Code: f.Code, Message: f.Message, Fix: f.Fix}
}
