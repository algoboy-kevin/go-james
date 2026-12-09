// File preflight.go: the read-only `james preflight <card>` verb (R53, S17 §1-3).
//
// The permission probe has always run inside a plan (S10), after planFor has
// refused a card with no observed provider id. That order made the one
// question that decides whether launching is possible — can this account run
// this? — unanswerable for a draft card. This verb asks the same probe table
// directly.
//
// It is pure with respect to the store: it reads one card, runs the probe set
// for that card's shape, prints one line per required action, and writes
// nothing. No plan id is minted, no permissions stamp is recorded (that is the
// applied plan's job, R41.5), and no result is cached: every invocation
// re-probes, exactly as every plan does.
//
// The vocabulary is plan's (R53.3): a line's code is POLICY.MISSING or
// POLICY.PARTIAL and an allowed action carries none. CAPABILITY.NOT_SUPPORTED
// belongs to the same vocabulary but is not restated here: whether james builds
// a verb is `adapters`' answer and `plan`'s refusal, and printing it as a fourth
// preflight verdict would be exactly the new vocabulary the requirement bans.
// A draft is still probed for the launch intent's actions, because that is the
// question the operator asked.
package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/runner"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// preflightName is the verb's envelope command and Registry key.
const preflightName = "preflight"

// PreflightDeps is the verb's I/O: a read-only store and the injected prober.
// A nil Store resolves the fixed ~/.james store; a nil Prober is a wiring bug,
// never a silent "no permissions needed".
type PreflightDeps struct {
	Store  ReadStore
	Prober gates.Prober
}

// NewPreflightVerb builds the verb around the injected seams so a test can
// point it at a fixture store and a fake prober without touching AWS.
func NewPreflightVerb(deps PreflightDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "preflight <card>",
		Short: "probe the permissions a card's next billed verb requires, before any plan",
		Args:  cobra.MaximumNArgs(1),
	}
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope")
	cmd.RunE = func(c *cobra.Command, args []string) error { return runPreflight(c, deps, args) }
	return cmd
}

// newPreflightVerb is the package-local spelling root registers. Production
// wires the real AWS prober: the probe is the real least-privilege call, never
// iam:SimulatePrincipalPolicy (S10 §1).
func newPreflightVerb() *cobra.Command {
	return NewPreflightVerb(PreflightDeps{Prober: adapter.NewAWSProber(runner.ExecRunner{})})
}

// runPreflight answers one card's permissions. The exit contract is S17 §2: 0
// when no verdict is MISSING, 1 when any is, 2 for a usage error.
func runPreflight(c *cobra.Command, deps PreflightDeps, args []string) error {
	asJSON, err := c.Flags().GetBool("json")
	if err != nil {
		return err
	}
	if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
		return preflightUsage(c, asJSON, "preflight names exactly one card",
			"run 'james preflight <card>'")
	}
	if deps.Store == nil {
		fallback, err := defaultReadDeps()
		if err != nil {
			return err
		}
		deps.Store = fallback.Store
	}
	if deps.Prober == nil {
		return preflightUsage(c, asJSON, "preflight has no permission prober wired",
			"use a build that wires the AWS prober")
	}

	name, err := resolveCardRef(deps.Store, args[0])
	if err != nil {
		return err
	}
	data, err := deps.Store.Read(name)
	if err != nil {
		return fmt.Errorf("read card %q: %w", name, err)
	}
	var card model.Card
	if _, findings := yamlio.Decode(name, data, &card); len(findings) != 0 {
		return refuseText("invalid_card", "front_matter", findings[0].Message, findings[0].Fix)
	}
	// The creation-time scope is where the probe runs (W-1). A scopeless card
	// cannot say which account or region to ask about, so it refuses instead
	// of guessing the adapter default.
	account, regions, err := resolveActionScope(name, card, actionFlags{})
	if err != nil {
		return err
	}

	cardID := strings.TrimSpace(card.ID)
	if cardID == "" {
		cardID = name
	}
	adapterName := strings.ToLower(strings.TrimSpace(card.Adapter))
	verdicts := []gates.PreflightVerdict{}

	if adapterName == gates.PermissionAdapter {
		scope := gates.ProbeScope{
			Account:    account,
			Region:     firstRegion(regions),
			InstanceID: strings.TrimSpace(card.Observed.ProviderID),
		}
		for _, verb := range gates.PreflightVerbs(card) {
			result, err := deps.Prober.Probe(verb, scope)
			if err != nil {
				// A probe that could not run proves nothing. A typed refusal
				// (a bad profile, a missing region) keeps its own code; any
				// other failure is preflight_unavailable, never a guessed
				// permission verdict.
				if refusal, ok := err.(adapter.Refusal); ok {
					return refuse(refusal)
				}
				return refuseText("preflight_unavailable", "permissions",
					"james could not probe the permissions this card requires",
					"check that the AWS CLI and the card's profile are usable, then re-run preflight")
			}
			verdicts = append(verdicts, gates.VerdictsFrom(result)...)
		}
	}

	code := ExitOK
	if gates.AnyMissing(verdicts) {
		code = ExitFindings
	}

	if asJSON {
		var refusal any
		if code != ExitOK {
			refusal = output.Finding{
				Code:    gates.PolicyMissingCode,
				Message: "one or more required provider actions are missing",
				Fix:     "grant the actions marked MISSING to the credential profile, then re-run preflight",
			}
		}
		return emitEnvelope(c, preflightName, code == ExitOK, refusal, code,
			output.Field{Name: "card", Value: cardID},
			output.Field{Name: "adapter", Value: adapterName},
			output.Field{Name: "verdicts", Value: verdicts},
		)
	}

	lines := gates.PreflightLines(verdicts)
	if len(lines) == 0 {
		// No verdict is MISSING, so the exit stays 0. Say which of the two
		// reasons applies instead of printing an empty report.
		if adapterName != gates.PermissionAdapter {
			fmt.Fprintf(c.OutOrStdout(),
				"preflight: adapter %q has no provider permission contract; nothing to probe for card %q\n",
				adapterName, cardID)
		} else {
			fmt.Fprintf(c.OutOrStdout(),
				"preflight: card %q needs no billed verb from its observed state; nothing to probe\n",
				cardID)
		}
		return &exitStatus{code: code}
	}
	for _, line := range lines {
		fmt.Fprintln(c.OutOrStdout(), line)
	}
	return &exitStatus{code: code}
}

// preflightUsage is the one exit-2 path. With --json it prints the failure
// envelope itself and returns exitStatus, so nothing reaches stderr twice and
// the invocation still owes stdout exactly one envelope (S12 §1). Without
// --json it returns a usage refusal for the shared printer.
func preflightUsage(c *cobra.Command, asJSON bool, message, fix string) error {
	if asJSON {
		return emitEnvelope(c, preflightName, false,
			output.Finding{Code: "usage", Message: message, Fix: fix}, ExitUsage)
	}
	return &readExit{Code: ExitUsage, Message: message, Fix: fix}
}
