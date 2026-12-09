// Batch write plumbing shared by the two field-writing verbs (R52/S16 §3-4).
// A batch is parsed, gated and reported as a list: one bad assignment refuses
// the whole call and is named, and a successful batch becomes one write and one
// change-log entry. The types here are pure data so `set` and `observe` cannot
// disagree about what a batch is or how it is named in a diagnostic.
package cmd

import (
	"fmt"
	"strings"

	"github.com/algoboy-kevin/go-james/internal/fields"
	"github.com/algoboy-kevin/go-james/internal/model"
)

// assignment is one `<field>=<value>` token of a batch.
type assignment struct {
	Name  string
	Value string
}

// assignmentRefusal is one refused assignment of a batch: the field it names,
// the stable code, the human message and the retry line.
type assignmentRefusal struct {
	Field   string
	Code    string
	Message string
	Fix     string
}

// assignmentList renders a batch the way the owner typed it: space-separated
// `field=value` tokens. One assignment renders exactly as it did before the
// batch existed, so the success line stays parse-compatible.
func assignmentList(assignments []assignment) string {
	parts := make([]string, 0, len(assignments))
	for _, a := range assignments {
		parts = append(parts, a.Name+"="+a.Value)
	}
	return strings.Join(parts, " ")
}

// assignmentFieldList is the change-log `field` of one batch: every assigned
// field, once, in the order it was written. A single assignment yields exactly
// its own name, so a pre-batch card's log shape does not change.
func assignmentFieldList(assignments []assignment) string {
	names := make([]string, 0, len(assignments))
	for _, a := range assignments {
		names = append(names, a.Name)
	}
	return joinFieldNames(names)
}

// joinFieldNames renders a change-log `field` for one batch: every name, once,
// in the order it was written. A single name is returned unchanged, so a
// pre-batch card's log shape does not change. (The card schema's `field` is a
// string, so the list is comma-joined rather than a second YAML member.)
func joinFieldNames(names []string) string {
	seen := make(map[string]bool, len(names))
	unique := make([]string, 0, len(names))
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		unique = append(unique, name)
	}
	return strings.Join(unique, ",")
}

// gateAssignments runs every pre-read field gate over a whole batch and
// returns one refusal per offending assignment, in batch order. It is the
// ownership rule (internal/fields) plus the two write-once rules `set` owns:
// a derived R22 value has no writer, and a card's scope is never rewritten
// after creation (v1.3.0 W-1/JMS-78). Nothing here reads or writes a file.
func gateAssignments(ref string, assignments []assignment) []assignmentRefusal {
	var out []assignmentRefusal
	for _, a := range assignments {
		if model.IsR22Derived(a.Name) {
			f := model.R22DerivedFinding(ref, a.Name, a.Name)
			out = append(out, assignmentRefusal{Field: a.Name, Code: f.Code, Message: f.Message, Fix: f.Fix})
			continue
		}
		if a.Name == "scope" || strings.HasPrefix(a.Name, "scope.") {
			out = append(out, assignmentRefusal{
				Field:   a.Name,
				Code:    scopeImmutableCode,
				Message: fmt.Sprintf("%s is written once when the card is created and is immutable; a card's scope is never rewritten", a.Name),
				Fix:     "create a new card with the account and region it lives in; fix a card once, at creation",
			})
			continue
		}
		if finding, refused := fields.CheckWrite(fields.Set, a.Name); refused {
			out = append(out, assignmentRefusal{
				Field: a.Name, Code: finding.Code, Message: finding.Message, Fix: finding.Fix,
			})
		}
	}
	return out
}
