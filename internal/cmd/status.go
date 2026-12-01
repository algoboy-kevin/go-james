// Command james: the read-only dashboard verb (ARCHITECTURE A7, R13). It
// composes merged primitives only — status.Build for derived values,
// gates.Check for stable findings and next.Next for the one action — and
// writes nothing. The adapter filter is applied to the dashboard, not to the
// whole-store check, so a finding on another adapter is never hidden.
package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/next"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/status"
)

// NewStatusVerb builds the `james status` command: --adapter, --json.
func NewStatusVerb(deps ReadDeps) *cobra.Command {
	cmd := &cobra.Command{Use: "status", Short: "print counts, cost, drift, stale cards and next action"}
	cmd.Flags().String("adapter", "", "adapter name or all")
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope")
	cmd.RunE = func(c *cobra.Command, args []string) error { return runStatus(c, deps) }
	return cmd
}

func newStatusVerb() *cobra.Command { return NewStatusVerb(ReadDeps{}) }

func runStatus(c *cobra.Command, deps ReadDeps) error {
	asJSON, err := c.Flags().GetBool("json")
	if err != nil {
		return err
	}
	adapter, err := c.Flags().GetString("adapter")
	if err != nil {
		return err
	}
	resolved, err := resolveDeps(deps)
	if err != nil {
		return unreadable("status", err)
	}
	deps = resolved

	cards, decodeFindings, err := readStore(deps)
	if err != nil {
		return unreadable("status", err)
	}
	selected := make([]status.Card, 0, len(cards))
	for _, item := range cards {
		if adapter != "" && adapter != "all" && item.card.Adapter != adapter {
			continue
		}
		selected = append(selected, status.Card{Path: item.name, Card: item.card})
	}

	now := deps.Now()
	dashboard := status.Build(status.Input{Cards: selected, MaxAge: deps.MaxAge, Now: now})
	checked := gates.Check(gates.Options{
		Store:  deps.Store,
		Config: deps.Config,
		MaxAge: deps.MaxAge,
		Now:    now,
	})
	action := next.Next(next.Input{Findings: checked.Findings, Cards: cardPaths(selected)})
	code := gates.ExitCode(checked)
	ok := code == 0 && len(decodeFindings) == 0

	if asJSON {
		var refusal any
		if !ok {
			refusal = output.Finding{
				Code:    "status_findings",
				Message: fmt.Sprintf("status reported %d finding(s)", len(checked.Findings)+len(decodeFindings)),
				Fix:     "fix the findings listed and run status again",
			}
		}
		if err := emitEnvelope(c, "status", ok, refusal, code,
			output.Field{Name: "total", Value: dashboard.Total},
			output.Field{Name: "counts", Value: dashboard.Counts},
			output.Field{Name: "costs", Value: dashboard.Costs},
			output.Field{Name: "stale", Value: dashboard.Stale},
			output.Field{Name: "mismatches", Value: dashboard.Mismatches},
			output.Field{Name: "findings", Value: checked.Findings},
			output.Field{Name: "derived_findings", Value: dashboard.Findings},
			output.Field{Name: "next", Value: action},
		); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(c.OutOrStdout(), "total: %d\n", dashboard.Total)
		for _, row := range dashboard.Counts {
			fmt.Fprintf(c.OutOrStdout(), "state %s: %d\n", row.State, row.Count)
		}
		for _, row := range dashboard.Costs {
			fmt.Fprintf(c.OutOrStdout(), "cost %s: %s\n", row.Card, row.PerDay)
		}
		fmt.Fprintf(c.OutOrStdout(), "stale: %s\n", strings.Join(dashboard.Stale, " "))
		fmt.Fprintf(c.OutOrStdout(), "mismatch: %s\n", strings.Join(dashboard.Mismatches, " "))
		for _, f := range checked.Findings {
			findingText(c.OutOrStdout(), f)
		}
		for _, f := range decodeFindings {
			findingText(c.OutOrStdout(), f)
		}
		fmt.Fprintf(c.OutOrStdout(), "next: %s: %s\n", action.Code, action.Reason)
		for _, step := range action.Steps {
			fmt.Fprintf(c.OutOrStdout(), "  step: %s\n", step)
		}
	}
	if !ok {
		return &readExit{Code: code, Message: "status reported findings", Fix: "fix the findings and run status again"}
	}
	return nil
}

func cardPaths(cards []status.Card) []string {
	out := make([]string, 0, len(cards))
	for _, card := range cards {
		out = append(out, card.Path)
	}
	return out
}
