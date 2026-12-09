// Package cmd is the james command surface (ARCHITECTURE A7). This file binds the
// observe verb to the pure evidence resolver and the single-writer ownership
// table. The command does no file, cloud or clock I/O of its own: every gate
// runs before the injected sink is reached, so a refusal cannot write.
//
// R52/S16 §3-5 extends one observation to a batch: several field=value
// assignments share the call's one --how, every gate runs over the whole
// batch, and the sink is called once with the batch so the write is one card
// write with one change-log entry.
package cmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/algoboy-kevin/go-james/internal/fields"
	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

const observeName = "observe"

// observeUsage is the retry text for argument-level refusals. Field-level
// refusals use fields.RetryCommand instead, so ownership text has one source.
const observeUsage = `james observe <card> <field>=<value> [<field>=<value> ...] --how "<command you ran or API you read>"`

// Observation is one gated observation handed to the write boundary.
type Observation struct {
	Card  string
	Field string
	Value string
	How   string
}

// ObserveSink is the write boundary. It receives the whole batch and is called
// at most once, only after every gate passes; a refusal never reaches it. A
// batch-shape sink (not one call per observation) is what makes the apply one
// write and one change-log entry (S16 §4).
type ObserveSink func([]Observation) error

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
	// A keyed member is observed one entry at a time and the key is part of the
	// claim (R38/S9 §4): the bare member has no whole-list assignment, and a
	// name outside the S9 §3 shape cannot key an entry.
	if obs.Field == "workloads" {
		out = append(out, model.Finding{
			Code: workloadKeyCode, Severity: model.SeverityError, Card: obs.Card, Field: obs.Field,
			Message: "`workloads` is keyed by workload name: one observation writes one entry",
			Fix:     "observe one workload at a time, e.g. james observe <card> workloads.gms=<version> --how \"<read>\"",
		})
	} else if member, key, keyed := fields.Keyed(obs.Field); keyed && member == "workloads" {
		if !model.ValidWorkloadName(key) {
			out = append(out, model.WorkloadNameFinding(obs.Card, obs.Field, key))
		}
	}
	return out
}

// GateAll gates every observation of a batch and returns every refusal, in
// batch order. A finding that is the same for every assignment (a missing or
// guessed --how is one fact about the call, not N facts) is reported once.
func GateAll(batch []Observation) []model.Finding {
	var out []model.Finding
	seen := make(map[string]bool, len(batch))
	for _, obs := range batch {
		for _, finding := range Gate(obs) {
			key := finding.Code + "\x00" + finding.Field + "\x00" + finding.Message
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, finding)
		}
	}
	return out
}

// Apply gates one observation and, only when every gate passes, writes the
// single observed field and appends one change-log entry. It never touches a
// declared or derived field, and on refusal it leaves the card byte-for-byte
// unchanged. Card and Change are the pure model types: no clock is read.
func Apply(card *model.Card, obs Observation) []model.Finding {
	return ApplyAll(card, []Observation{obs})
}

// ApplyAll applies a whole observation batch all-or-nothing (R52/S16 §3-4).
// Every gate runs first; the fields are then written to a draft copy of the
// card, and only when every assignment applies does the draft replace the
// card, with ONE change-log entry naming every observed field. A refusal
// names the offending field and leaves the card untouched.
func ApplyAll(card *model.Card, batch []Observation) []model.Finding {
	if card == nil || len(batch) == 0 {
		return []model.Finding{{
			Code: "no_card", Severity: model.SeverityError, Card: observationCard(batch),
			Field: "card", Message: "observe needs a card to update", Fix: observeUsage,
		}}
	}
	if findings := GateAll(batch); len(findings) != 0 {
		return findings
	}
	// The draft copies the one slice setObserved mutates, so a conflict found
	// midway through the batch cannot leave a half-applied card behind.
	draft := *card
	draft.Observed.Workloads = append([]model.Workload(nil), card.Observed.Workloads...)
	draft.ChangeLog = append([]model.Change(nil), card.ChangeLog...)

	var refusals []model.Finding
	for _, obs := range batch {
		if finding, refused := workloadConflict(&draft, obs); refused {
			refusals = append(refusals, finding)
			continue
		}
		setObserved(&draft, obs.Field, obs.Value)
	}
	if len(refusals) != 0 {
		return refusals
	}
	draft.ChangeLog = append(draft.ChangeLog, model.Change{
		Field: observationFieldList(batch),
		Verb:  string(fields.Observe),
		How:   batch[0].How,
	})
	*card = draft
	return nil
}

// observationCard is the card reference a batch carries, for a refusal that
// has no single assignment to name.
func observationCard(batch []Observation) string {
	if len(batch) == 0 {
		return ""
	}
	return batch[0].Card
}

// observationFieldList is the change-log `field` of one observation batch:
// every observed field, once, in the order it was written (the same rule
// assignmentFieldList applies to a set batch).
func observationFieldList(batch []Observation) string {
	names := make([]string, 0, len(batch))
	for _, obs := range batch {
		names = append(names, obs.Field)
	}
	return joinFieldNames(names)
}

// workloadConflict refuses an observation that would leave the card carrying
// two answers to "which build runs" (R38/S9 §5): the scalar running_build and
// the per-workload list cannot both be non-empty. The check needs the card, so
// it sits here rather than in the pure Gate.
func workloadConflict(card *model.Card, obs Observation) (model.Finding, bool) {
	if card == nil {
		return model.Finding{}, false
	}
	if member, _, keyed := fields.Keyed(obs.Field); keyed && member == "workloads" {
		if card.Observed.RunningBuild != "" && strings.TrimSpace(obs.Value) != "" {
			return model.WorkloadsConflictFinding(obs.Card, "running_build", "workloads"), true
		}
	}
	if obs.Field == "running_build" && strings.TrimSpace(obs.Value) != "" && len(card.Observed.Workloads) != 0 {
		return model.WorkloadsConflictFinding(obs.Card, "running_build", "workloads"), true
	}
	return model.Finding{}, false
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
	default:
		if member, key, keyed := fields.Keyed(name); keyed && member == "workloads" {
			setWorkload(card, key, value)
		}
	}
}

// setWorkload writes one entry of the observed workload list in place: an
// existing name keeps its position, a new name is appended, and an empty value
// removes that entry. Clearing the last entry drops the list so the card
// renders exactly as v1.3.0 did (R38/S9 §4).
func setWorkload(card *model.Card, key, value string) {
	trimmed := strings.TrimSpace(value)
	if i, ok := model.WorkloadIndex(card, key); ok {
		if trimmed == "" {
			card.Observed.Workloads = append(card.Observed.Workloads[:i], card.Observed.Workloads[i+1:]...)
			if len(card.Observed.Workloads) == 0 {
				card.Observed.Workloads = nil
			}
			return
		}
		card.Observed.Workloads[i].Version = trimmed
		return
	}
	if trimmed == "" {
		return
	}
	card.Observed.Workloads = append(card.Observed.Workloads, model.Workload{Name: key, Version: trimmed})
}

// NewObserveVerb builds the observe command with an injected write boundary.
// The real registration passes NewFileObserveSink: a nil sink reports the gate
// result without persisting it, so it belongs in gate tests only and must
// never be what root.go registers (JMS-32).
func NewObserveVerb(sink ObserveSink) *cobra.Command {
	cmd := &cobra.Command{
		Use:           observeName,
		Short:         "record observed fields with one --how source",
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

		// The --json success envelope is frozen to one observation (card,
		// field, how; internal/output's registry pins one payload shape per
		// verb). A batch is refused on --json rather than silently reshaping
		// v1, and nothing is written; the text surface applies the batch.
		if jsonFlag && len(args) > 2 {
			return refuse("usage",
				"observe --json reports one observation: the v1 envelope is frozen to card, field and how",
				"drop --json to apply the batch, or run one --json observe call per field")
		}
		switch {
		case len(args) == 0:
			return refuse("no_card", "observe needs a card reference", observeUsage)
		case len(args) == 1:
			return refuse("no_assignment", "observe needs a field=value assignment", observeUsage)
		}
		// R52/S16 §3/§5: one shared --how covers the whole batch. Every
		// assignment is parsed before any gate runs, so a malformed token
		// names itself; an empty value stays legal (it clears a workload
		// entry, R38/S9 §4).
		batch := make([]Observation, 0, len(args)-1)
		for _, arg := range args[1:] {
			eq := strings.IndexByte(arg, '=')
			if eq <= 0 {
				return refuse("bad_assignment", `observe needs field=value, got "`+arg+`"`, observeUsage)
			}
			batch = append(batch, Observation{
				Card:  args[0],
				Field: arg[:eq],
				Value: arg[eq+1:],
				How:   how,
			})
		}
		if findings := GateAll(batch); len(findings) != 0 {
			return refuseFindings(findings)
		}
		// Every gate passed: the sink is the only write and it runs once for
		// the whole batch. A sink refusal is a finding, so text and --json
		// both take the same refusal path as a gate failure instead of the
		// generic "cannot run" exit a bare error would produce.
		if sink != nil {
			if err := sink(batch); err != nil {
				var refusal *refusalError
				if errors.As(err, &refusal) {
					return refuse(refusal.Code, refusal.Message, refusal.Fix)
				}
				return &verbError{name: observeName, err: err}
			}
		}
		if jsonFlag {
			// One observation only (a batch was refused above), so the frozen
			// card/field/how envelope is emitted exactly as v1 pins it.
			line, err := output.BuildEnvelope(observeName, true, nil,
				output.Field{Name: "card", Value: batch[0].Card},
				output.Field{Name: "field", Value: batch[0].Field},
				output.Field{Name: "how", Value: batch[0].How})
			if err != nil {
				return &verbError{name: observeName, err: err}
			}
			fmt.Fprintln(c.OutOrStdout(), string(line))
			return nil
		}
		applied := make([]assignment, 0, len(batch))
		for _, obs := range batch {
			applied = append(applied, assignment{Name: obs.Field, Value: obs.Value})
		}
		fmt.Fprintf(c.OutOrStdout(), "observe: %s %s\n", batch[0].Card, assignmentList(applied))
		return nil
	}
	return cmd
}

// NewFileObserveSink returns the real observe write boundary: it resolves the
// card through the one resolver every verb uses (R52/S16 §1), decodes it with
// yamlio, applies the whole batch atomically and publishes the mutated card
// through the same writeCard writer `set` uses. The Markdown body is carried
// over byte-for-byte. It is the boundary root registers; a gate refusal never
// reaches it.
func NewFileObserveSink() ObserveSink { return applyObserveToStore }

// applyObserveToStore is the store-backed sink. Every refusal is a
// refusalError, so the verb prints it as a finding (exit 1) instead of the
// generic "cannot run" exit. A reference that leaves the store is refused
// before the store is listed, the reference is then resolved by the shared
// resolver against that listing, and the resolved name is proven to sit inside
// <root>/machines before the bytes are read or rewritten.
func applyObserveToStore(batch []Observation) error {
	if len(batch) == 0 {
		return &refusalError{
			Code: "no_card", Message: "observe needs a card to update", Fix: observeUsage,
		}
	}
	root, err := resolveStore("")
	if err != nil {
		return &refusalError{
			Code: "store_unusable", Message: "observe cannot find the store: " + err.Error(),
			Fix: "set a home directory, then run the observe command again",
		}
	}
	resolved, problem := resolveWriteCard(root, batch[0].Card)
	if problem != nil {
		return &refusalError{Code: problem.Code, Message: problem.Message, Fix: problem.Fix}
	}
	data, err := readCard(resolved.Path)
	if err != nil {
		return &refusalError{
			Code: "unreadable_card", Message: err.Error(),
			Fix: "check the card path and permissions, then run the observe command again",
		}
	}

	var card model.Card
	body, strict := yamlio.Decode(resolved.Name, data, &card)
	if len(strict) != 0 {
		f := strict[0]
		return &refusalError{Code: "invalid_card", Message: f.Message, Fix: f.Fix}
	}
	// Gate once more at the write boundary: the verb gates before calling the
	// sink, and the sink refuses to persist a card ApplyAll rejected.
	if findings := ApplyAll(&card, batch); len(findings) != 0 {
		f := findings[0]
		return &refusalError{Code: f.Code, Message: f.Message, Fix: f.Fix}
	}

	front, err := yaml.Marshal(&card)
	if err != nil {
		return &refusalError{
			Code: "write_failed", Message: fmt.Sprintf("cannot render card %q: %v", resolved.Path, err),
			Fix: "fix the card content and run the observe command again",
		}
	}
	updated := make([]byte, 0, len(front)+len(body)+8)
	updated = append(updated, "---\n"...)
	updated = append(updated, front...)
	updated = append(updated, "---\n"...)
	updated = append(updated, body...)
	if err := writeCard(resolved.Path, updated); err != nil {
		return &refusalError{
			Code: "write_failed", Message: err.Error(),
			Fix: "check the card directory is writable and run the observe command again",
		}
	}
	return nil
}
