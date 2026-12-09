// Package cmd is the james command surface (ARCHITECTURE A7). This file binds the
// observe verb to the pure evidence resolver and the single-writer ownership
// table. The command does no file, cloud or clock I/O of its own: every gate
// runs before the injected sink is reached, so a refusal cannot write.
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
	cardstore "github.com/algoboy-kevin/go-james/internal/store"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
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
	if finding, refused := workloadConflict(card, obs); refused {
		return []model.Finding{finding}
	}
	setObserved(card, obs.Field, obs.Value)
	card.ChangeLog = append(card.ChangeLog, model.Change{
		Field: obs.Field,
		Verb:  string(fields.Observe),
		How:   obs.How,
	})
	return nil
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
		// A sink refusal is a finding, so text and --json both take the
		// same refusal path as a gate failure instead of the generic
		// "cannot run" exit a bare error would produce.
		if sink != nil {
			if err := sink(obs); err != nil {
				var refusal *refusalError
				if errors.As(err, &refusal) {
					return refuse(refusal.Code, refusal.Message, refusal.Fix)
				}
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

// NewFileObserveSink returns the real observe write boundary: it resolves the
// card through the same read-store/findCard path `show` uses, decodes it with
// yamlio, applies the observation and publishes the mutated card through the
// same writeCard writer `set` uses. The Markdown body is carried over
// byte-for-byte. It is the boundary root registers; a gate refusal never
// reaches it.
func NewFileObserveSink() ObserveSink { return applyObserveToStore }

// applyObserveToStore is the store-backed sink. Every refusal is a
// refusalError, so the verb prints it as a finding (exit 1) instead of the
// generic "cannot run" exit. The reference is resolved against the store root
// (R49/S14 §2): an absolute path or a `..` segment is refused before the store
// is listed, findCard resolves the remaining loose spellings against that
// listing, and the resolved name is then proven to sit inside <root>/machines
// before the bytes are read or rewritten, so a reference can never point
// outside the machine directory.
func applyObserveToStore(obs Observation) error {
	root, err := resolveStore("")
	if err != nil {
		return &refusalError{
			Code: "store_unusable", Message: "observe cannot find the store: " + err.Error(),
			Fix: "set a home directory, then run the observe command again",
		}
	}
	if err := cardstore.CheckRef(obs.Card); err != nil {
		problem := cardRefProblem(root, obs.Card, err)
		return &refusalError{Code: problem.Code, Message: problem.Message, Fix: problem.Fix}
	}
	cards, _, err := readStore(ReadDeps{Store: dirReadStore{root: root}})
	if err != nil {
		return &refusalError{
			Code: "store_unusable", Message: "observe cannot read the store: " + err.Error(),
			Fix: "run 'james init' first, or make the ~/.james store readable, then observe again",
		}
	}
	item, found := findCard(cards, obs.Card)
	if !found {
		return &refusalError{
			Code:    unresolvedCardCode,
			Message: fmt.Sprintf("reference %q resolves to no card: searched %s", obs.Card, cardDir(root)),
			Fix:     "check the card exists (james list), then run the observe command again",
		}
	}
	path, err := cardstore.CardPath(root, item.name)
	if err != nil {
		problem := cardRefProblem(root, obs.Card, err)
		return &refusalError{Code: problem.Code, Message: problem.Message, Fix: problem.Fix}
	}
	data, err := readCard(path)
	if err != nil {
		return &refusalError{
			Code: "unreadable_card", Message: err.Error(),
			Fix: "check the card path and permissions, then run the observe command again",
		}
	}

	var card model.Card
	body, strict := yamlio.Decode(item.name, data, &card)
	if len(strict) != 0 {
		f := strict[0]
		return &refusalError{Code: "invalid_card", Message: f.Message, Fix: f.Fix}
	}
	// Gate once more at the write boundary: the verb gates before calling the
	// sink, and the sink refuses to persist a card Apply rejected.
	if findings := Apply(&card, obs); len(findings) != 0 {
		f := findings[0]
		return &refusalError{Code: f.Code, Message: f.Message, Fix: f.Fix}
	}

	front, err := yaml.Marshal(&card)
	if err != nil {
		return &refusalError{
			Code: "write_failed", Message: fmt.Sprintf("cannot render card %q: %v", path, err),
			Fix: "fix the card content and run the observe command again",
		}
	}
	updated := make([]byte, 0, len(front)+len(body)+8)
	updated = append(updated, "---\n"...)
	updated = append(updated, front...)
	updated = append(updated, "---\n"...)
	updated = append(updated, body...)
	if err := writeCard(path, updated); err != nil {
		return &refusalError{
			Code: "write_failed", Message: err.Error(),
			Fix: "check the card directory is writable and run the observe command again",
		}
	}
	return nil
}
