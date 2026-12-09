// Command james: the read-only `next` verb (ARCHITECTURE A7, R14). Advice is
// not a report progress line: it always exits 0, prints one action and never
// writes. The rule itself is pure in internal/next; this file only supplies a
// read-only store, an injected clock and the one JSON envelope.
package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/gates"
	nextRule "github.com/algoboy-kevin/go-james/internal/next"
	"github.com/algoboy-kevin/go-james/internal/output"
)

// NewNextVerb builds the `james next` command: --json only.
func NewNextVerb(deps ReadDeps) *cobra.Command {
	cmd := &cobra.Command{Use: "next", Short: "print the next action and its fixed steps"}
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope")
	cmd.RunE = func(c *cobra.Command, args []string) error { return runNext(c, deps) }
	return cmd
}

func newNextVerb() *cobra.Command { return NewNextVerb(ReadDeps{}) }

func runNext(c *cobra.Command, deps ReadDeps) error {
	asJSON, err := c.Flags().GetBool("json")
	if err != nil {
		return err
	}
	resolved, err := resolveDeps(deps)
	if err != nil {
		return unreadable("next", err)
	}
	deps = resolved

	cards, _, err := readStore(deps)
	if err != nil {
		return unreadable("next", err)
	}
	drafts := draftEntries(cards)
	checked := gates.Check(gates.Options{
		Store:  deps.Store,
		Config: deps.Config,
		MaxAge: deps.MaxAge,
		Now:    deps.Now(),
	})
	// R51.2/R51.3: a draft has no observation to age, so gates' staleness
	// finding for one is not advice — it would send the operator to write an
	// observation for a machine that does not exist. Every other finding is
	// kept, so a real breakage still outranks the draft advice below.
	findings := withoutDraftStaleness(checked.Findings, draftPathSet(drafts))
	action := nextRule.Next(nextRule.Input{Findings: findings, Cards: cardPathNames(cards)})
	if len(findings) == 0 && len(drafts) != 0 {
		action = draftAction(drafts)
	}

	if asJSON {
		if err := emitEnvelope(c, "next", true, nil, 0,
			output.Field{Name: "action", Value: action},
		); err != nil {
			return err
		}
		return nil // advice always exits 0
	}

	fmt.Fprintf(c.OutOrStdout(), "next: %s\n", action.Code)
	fmt.Fprintf(c.OutOrStdout(), "why: %s\n", action.Reason)
	if len(action.Files) != 0 {
		fmt.Fprintf(c.OutOrStdout(), "read: %s\n", joinWith(action.Files, " "))
	}
	for _, step := range action.Steps {
		fmt.Fprintf(c.OutOrStdout(), "step: %s\n", step)
	}
	return nil
}

func joinWith(values []string, sep string) string {
	out := ""
	for i, v := range values {
		if i > 0 {
			out += sep
		}
		out += v
	}
	return out
}
