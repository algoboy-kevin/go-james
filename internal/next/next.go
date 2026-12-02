// Package next is the pure advice rule behind `james next` (ARCHITECTURE A7,
// PRD §13 req 14 / R14). One call turns a set of already-proved findings into
// exactly one action: why it was chosen, which files to read and the fixed
// steps to follow. It takes values only — no store, no file, no network, no
// clock of its own — and it writes nothing. The caller owns all I/O.
package next

import (
	"sort"
	"strings"

	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/status"
)

// Input is everything the rule reads. Findings are the values produced by
// gates.Check (or the dashboard); Cards is the store-relative card order used
// for the clean-store action. Neither field is modified by Next.
type Input struct {
	Findings []model.Finding
	Cards    []string
}

// Action is the single piece of advice `james next` prints. Code is a stable
// finding code from the A6 table; Reason explains why this action won; Files
// are store-relative paths to read before acting; Steps is fixed text pinned
// in this binary, never generated from a finding's free-form message.
type Action struct {
	Code   string   `json:"code"`
	Reason string   `json:"reason"`
	Files  []string `json:"files"`
	Steps  []string `json:"steps"`
}

// cleanCode is the code of the advice returned when there is nothing to fix.
const cleanCode = "clean"

// unmanagedCode is the doctor code for a Markdown file the store does not
// manage. It is named here so the step text cannot drift from the doctor verb.
const unmanagedCode = "unmanaged_markdown"

// priority is the fixed order in which findings compete to be the next action:
// refusal/error findings first, then warnings, then the code order below. A
// function, not a package variable, so no caller can mutate the rule.
func priority() []string {
	return []string{
		string(gates.SchemaVersionUnsupported),
		"invalid_yaml",
		string(gates.DuplicateID),
		string(gates.UnresolvedRef),
		string(gates.IDFilenameMismatch),
		string(gates.DeletedCard),
		string(gates.UnsupportedState),
		string(gates.DerivedFieldTyped),
		string(gates.FieldOwnerViolation),
		string(gates.EvidenceMissing),
		string(gates.EvidenceFreeText),
		string(gates.RateSourceUnknown),
		status.RateInvalidCode,
		string(gates.PlanRequired),
		unmanagedCode,
		string(gates.DeniedRead),
		string(gates.Stale),
		string(gates.Mismatch),
	}
}

// codes returns every code the rule has a pinned step for, in priority order.
// It is the table the tests enumerate so a new branch cannot be added without
// fixed steps.
func codes() []string { return priority() }

// Next returns exactly one action. It never returns an error: advice is not a
// failure, and A7 requires `next` to exit 0. Two calls with equal Input return
// equal Action values; no clock or environment value is read.
func Next(in Input) Action {
	best := pick(in.Findings)
	if best.Code == "" {
		return Action{
			Code:   cleanCode,
			Reason: "no findings: the store is clean; keep observing on a named source",
			Files:  uniqueStrings(in.Cards),
			Steps:  cleanSteps(),
		}
	}
	files := []string{}
	if strings.TrimSpace(best.Card) != "" {
		files = append(files, best.Card)
	}
	if best.Code == string(gates.SchemaVersionUnsupported) {
		files = append(files, "config.yaml")
	}
	reason := best.Message
	if strings.TrimSpace(reason) == "" {
		reason = best.Code
	}
	return Action{
		Code:   best.Code,
		Reason: reason,
		Files:  uniqueStrings(files),
		Steps:  stepsFor(best.Code),
	}
}

// pick chooses the winning finding without sorting the caller's slice. The
// priority list is authoritative; ties break on card, field, message and fix
// so the result is stable even when gates return findings in a different order.
func pick(findings []model.Finding) model.Finding {
	if len(findings) == 0 {
		return model.Finding{}
	}
	best := model.Finding{}
	bestRank := len(priority()) + 1
	for _, f := range findings {
		if f.Code == "" {
			continue
		}
		rank := len(priority()) + 1
		for i, code := range priority() {
			if f.Code == code {
				rank = i
				break
			}
		}
		if rank < bestRank || (rank == bestRank && less(f, best)) {
			best, bestRank = f, rank
		}
	}
	return best
}

func less(a, b model.Finding) bool {
	if a.Card != b.Card {
		return a.Card < b.Card
	}
	if a.Field != b.Field {
		return a.Field < b.Field
	}
	if a.Message != b.Message {
		return a.Message < b.Message
	}
	return a.Fix < b.Fix
}

// stepsFor is the one pinned-step table. Step text is chosen by code alone:
// a finding's free-form message never enters it. A code with no row is a
// programming error, so it falls back to the clean steps rather than inventing
// prose (the tests enumerate every known code).
func stepsFor(code string) []string {
	switch code {
	case string(gates.SchemaVersionUnsupported):
		return []string{
			"read config.yaml and note the reported schema_version",
			"install a james build that supports that schema_version",
			"run james doctor --json to confirm the store is readable again",
		}
	case "invalid_yaml":
		return []string{
			"open the card at the reported path and fix the YAML syntax",
			"run james validate --json on that card",
			"run james check --json to confirm the finding is gone",
		}
	case string(gates.DuplicateID):
		return []string{
			"read both cards named in the finding",
			"give one card a new immutable id and rename its file to match",
			"run james check --json to confirm the ids are unique",
		}
	case string(gates.UnresolvedRef):
		return []string{
			"read the card and the reference named in the finding",
			"point the reference at an existing card id, or remove it",
			"run james check --json to confirm the reference resolves",
		}
	case string(gates.IDFilenameMismatch):
		return []string{
			"read the card and its file name",
			"rename the file to <id>.yaml or change id to the file stem",
			"run james check --json to confirm the id and file name agree",
		}
	case string(gates.DeletedCard):
		return []string{
			"read the card's observed.state, body and change_log",
			"set observed.state to destroyed, record the reason in the body and keep the change_log",
			"run james check --json to confirm the terminal state is complete",
		}
	case string(gates.UnsupportedState):
		return []string{
			"read the card's observed.state",
			"set it to draft, active, stopped or destroyed with james observe --how",
			"run james check --json to confirm the state is supported",
		}
	case string(gates.DerivedFieldTyped):
		return []string{
			"read the card and remove the typed derived field",
			"leave cost, stale and mismatch to be computed at read time",
			"run james validate --json to confirm the card matches its schema",
		}
	case string(gates.FieldOwnerViolation):
		return []string{
			"read the card and the field named in the finding",
			"write it with the owning verb named in the finding's fix",
			"run james check --json to confirm the field owner is respected",
		}
	case string(gates.EvidenceMissing), string(gates.EvidenceFreeText):
		return []string{
			"read the card's change_log entry named in the finding",
			"re-run the observation with a truthful --how naming the command or API read",
			"run james check --json to confirm the evidence resolves",
		}
	case string(gates.RateSourceUnknown), status.RateInvalidCode:
		return []string{
			"read the card's declared.rate_source and rate fields",
			"set a named source (api, catalog or manual) and a non-negative decimal rate, or empty the rate to stay unpriced",
			"run james status --json to confirm cost/day is no longer ?",
		}
	case string(gates.PlanRequired):
		return []string{
			"read the printed plan id for this billed action",
			"apply that exact plan only after owner confirmation with --yes --plan <id>",
			"run james check --json to confirm the action is recorded",
		}
	case unmanagedCode:
		return []string{
			"read the unmanaged Markdown file and the front matter suggested by doctor",
			"add that front matter to a new card with james new, then copy the body by hand",
			"run james doctor --json to confirm no unmanaged Markdown remains",
		}
	case string(gates.DeniedRead):
		return []string{
			"read the card and the denied cloud call named in the finding",
			"report the machine as UNKNOWN without lowering its state",
			"retry the named read with an authorised profile and observe --how",
		}
	case string(gates.Stale):
		return []string{
			"read the card's newest change_log observation",
			"refresh it with james observe --how \"<command you ran or API you read>\"",
			"run james status --json to confirm the card is no longer stale",
		}
	case string(gates.Mismatch):
		return []string{
			"read declared.desired_build and observed.running_build on the card",
			"align the declared build with the running build, or rebuild to the desired tag",
			"run james status --json to confirm the mismatch is gone",
		}
	default:
		return cleanSteps()
	}
}

func cleanSteps() []string {
	return []string{
		"read the dashboard with james status --json",
		"keep observations current with a named --how source",
		"run james check --json before any billed action",
	}
}

// uniqueStrings returns the input in first-seen order with blanks and copies
// removed. It always returns a fresh slice, so the caller's slice is untouched.
func uniqueStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
