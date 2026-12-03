// Command james: the read-only dashboard verb (ARCHITECTURE A7, R13). It
// composes merged primitives only — status.Build for derived values,
// gates.Check for stable findings and next.Next for the one action — and
// writes nothing. The adapter filter is applied to the dashboard, not to the
// whole-store check, so a finding on another adapter is never hidden.
package cmd

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/next"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/probe"
	"github.com/algoboy-kevin/go-james/internal/runner"
	"github.com/algoboy-kevin/go-james/internal/status"
)

// watchProbeTimeout bounds one probe invocation. A probe runs only while a
// read verb asks for it; there is no daemon and no polling loop at rest.
const watchProbeTimeout = 5 * time.Second

// NewStatusVerb builds the `james status` command: --adapter, --json.
func NewStatusVerb(deps ReadDeps) *cobra.Command {
	return NewStatusVerbWithRunner(deps, runner.ExecRunner{})
}

// NewStatusVerbWithRunner injects the process seam so a read verb can be
// tested with a fake runner. Production callers use NewStatusVerb.
func NewStatusVerbWithRunner(deps ReadDeps, probeRunner runner.Runner) *cobra.Command {
	cmd := &cobra.Command{Use: "status", Short: "print counts, cost, drift, stale cards and next action"}
	cmd.Flags().String("adapter", "", "adapter name or all")
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope")
	cmd.RunE = func(c *cobra.Command, args []string) error { return runStatus(c, deps, probeRunner) }
	return cmd
}

func newStatusVerb() *cobra.Command { return NewStatusVerb(ReadDeps{}) }

func runStatus(c *cobra.Command, deps ReadDeps, probeRunner runner.Runner) error {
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
	derived := make([]status.DerivedSection, 0, len(selected))
	for _, item := range selected {
		section := status.Derive(item.Card, watchFacts(item.Card, probeRunner), now)
		section.Card = item.Path
		section.Findings = status.WithCard(item.Path, section.Findings)
		derived = append(derived, section)
	}
	checked := gates.Check(gates.Options{
		Store:  deps.Store,
		Config: deps.Config,
		MaxAge: deps.MaxAge,
		Now:    now,
	})
	action := next.Next(next.Input{Findings: checked.Findings, Cards: cardPaths(selected)})
	code := gates.ExitCode(checked)
	ok := code == 0 && len(decodeFindings) == 0
	derivedFindings := make([]model.Finding, 0, len(dashboard.Findings))
	derivedFindings = append(derivedFindings, dashboard.Findings...)
	for _, row := range derived {
		derivedFindings = append(derivedFindings, row.Findings...)
	}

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
			output.Field{Name: "derived_findings", Value: derivedFindings},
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
		for _, row := range derived {
			fmt.Fprintf(c.OutOrStdout(), "derived %s: liveness=%s freshness=%s services=%s\n",
				row.Card, row.Liveness, row.Freshness, strings.Join(row.Services, ","))
			for _, f := range row.Findings {
				findingText(c.OutOrStdout(), f)
			}
		}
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

// watchFacts runs the card's declared probes through the injected runner and
// returns values for the pure status rules. No watch block means no process is
// started. A denied, failed or unparsable probe adds a stable finding and
// deliberately leaves the fact fields empty: UNKNOWN is never inferred from a
// refusal. Nothing here writes to the store or to the card.
func watchFacts(card model.Card, probeRunner runner.Runner) status.WatchFacts {
	facts := status.WatchFacts{}
	watch := card.Watch
	if watch == nil {
		return facts
	}
	needProcesses := len(watch.Processes) > 0 || len(watch.Services) > 0
	if !needProcesses && len(watch.Paths) == 0 {
		return facts
	}
	target := probe.Target{User: card.Declared.LoginUser, Address: card.Observed.Address, Port: card.Declared.Port}
	if !target.Valid() {
		facts.Findings = append(facts.Findings, status.ProbeRefusal("watch", status.CodeTargetInvalid,
			"watch needs declared.login_user, a valid declared.port and observed.address"))
		return facts
	}
	if probeRunner == nil {
		facts.Findings = append(facts.Findings, status.ProbeRefusal("watch", status.CodeProbeDenied,
			"no process runner is available for the watch probe"))
		return facts
	}
	ctx := context.Background()
	if needProcesses {
		command, err := probe.Processes(target)
		if err != nil {
			facts.Findings = append(facts.Findings, status.ProbeRefusal("watch.processes", status.CodeWatchInvalid,
				"the process probe could not be built from the watch target"))
		} else if result, refusal := runWatchProbe(ctx, probeRunner, command); refusal != nil {
			facts.Findings = append(facts.Findings, *refusal)
		} else {
			facts.Processes = probe.ParseProcesses(result.Stdout)
		}
	}
	if len(watch.Paths) > 0 {
		var outputs [][]byte
		for _, path := range watch.Paths {
			command, err := probe.NewestFile(target, path)
			if err != nil {
				facts.Findings = append(facts.Findings, status.ProbeRefusal("watch.paths", status.CodeWatchInvalid,
					"a watched path is empty or malformed"))
				continue
			}
			result, refusal := runWatchProbe(ctx, probeRunner, command)
			if refusal != nil {
				facts.Findings = append(facts.Findings, *refusal)
				continue
			}
			outputs = append(outputs, result.Stdout)
		}
		if len(facts.Findings) == 0 && len(outputs) > 0 {
			newest, ok := probe.NewestMTime(outputs...)
			if !ok {
				facts.Findings = append(facts.Findings, status.ProbeRefusal("watch.paths", status.CodeProbeInvalid,
					"the path probe returned no readable modification time"))
			} else {
				facts.MTimeSec, facts.MTimeOK = newest, true
			}
		}
	}
	return facts
}

// runWatchProbe maps a runner outcome onto one stable finding. A non-zero exit
// is a failed probe; an error (including a deadline) is a denied source. The
// probe's stdout is never substituted with a guessed value.
func runWatchProbe(ctx context.Context, probeRunner runner.Runner, command probe.Command) (runner.Result, *model.Finding) {
	result, err := probeRunner.Run(ctx, runner.Invocation{
		Program: command.Program,
		Args:    command.Args,
		Timeout: watchProbeTimeout,
	})
	if err != nil {
		f := status.ProbeRefusal("watch", status.CodeProbeDenied, "the watch probe was denied or timed out")
		return result, &f
	}
	if result.RC != 0 {
		f := status.ProbeRefusal("watch", status.CodeProbeFailed, "the watch probe exited without a result")
		return result, &f
	}
	return result, nil
}
