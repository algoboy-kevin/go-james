// Package gates state rules (ARCHITECTURE A6): one central, versioned table of
// stable finding codes and pure state-transition gates. Every row of the A6
// gate table has a function here; each function takes values and returns a
// model.Finding (or an unchanged value plus a warning). No file, network,
// clock or stdout I/O happens in this file.
//
// The rules that already live in merged waves are reused, not rewritten:
// ResolveEvidence (A5), fields.CheckWrite (A4), and status.Stale,
// status.MismatchFinding and status.RateSourceFinding (A5/read model).
package gates

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/algoboy-kevin/go-james/internal/fields"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/status"
)

// CodeTableVersion is the version of the A6 code table. Adding a code is a
// minor change; renaming or removing one is major (A6).
const CodeTableVersion = 1

// Code is a stable A6 finding code. Codes are the public surface of check, so
// they are named constants rather than literals at each call site.
type Code string

// The A6 gate-table codes, plus the five other stable codes A6 names. The
// rate and mismatch codes are aliases of the merged status package's codes so
// the two packages cannot spell them differently.
const (
	EvidenceMissing          Code = "evidence_missing"
	EvidenceFreeText         Code = "evidence_free_text"
	FieldOwnerViolation      Code = "field_owner_violation"
	RateSourceUnknown        Code = Code(status.RateSourceCode)
	PlanRequired             Code = "plan_required"
	DeniedRead               Code = "denied_read"
	DerivedFieldTyped        Code = "derived_field_typed"
	DeletedCard              Code = "deleted_card"
	Stale                    Code = "stale"
	Mismatch                 Code = Code(status.MismatchCode)
	DuplicateID              Code = "duplicate_id"
	UnresolvedRef            Code = "unresolved_ref"
	UnsupportedState         Code = "unsupported_state"
	SchemaVersionUnsupported Code = "schema_version_unsupported"
	IDFilenameMismatch       Code = "id_filename_mismatch"
)

// Rule is one row of the central code table: the default locating field, the
// severity and the fixed, actionable fix text. Fix text is part of the table,
// not generated prose; a gate may narrow Field to the exact offending entry.
type Rule struct {
	Code     Code
	Field    string
	Severity model.Severity
	Fix      string
}

// table is a function rather than a package variable: no caller can mutate
// the one rule set through a shared slice header.
func table() []Rule {
	return []Rule{
		{EvidenceMissing, "how", model.SeverityError, `pass --how "<command you ran or API you read>"`},
		{EvidenceFreeText, "how", model.SeverityError, `pass --how "<command you ran or API you read>"`},
		{FieldOwnerViolation, "declared", model.SeverityError, "use the owning verb named in the finding: set writes declared fields, observe writes observed fields"},
		{RateSourceUnknown, "declared.rate_source", model.SeverityError, "set declared.rate_source to api, catalog or manual"},
		{PlanRequired, "plan", model.SeverityError, "print the plan, then apply that exact plan with --yes --plan <id>"},
		{DeniedRead, "observed.state", model.SeverityWarning, "report the machine as UNKNOWN, name the denied call, and do not lower its state"},
		{DerivedFieldTyped, "declared", model.SeverityError, "remove the derived field from the card; it is computed at read time"},
		{DeletedCard, "observed.state", model.SeverityError, "keep the card, set observed.state to destroyed, record the reason and keep its change_log"},
		{Stale, "change_log", model.SeverityWarning, "refresh the observation with a named --how command or API read"},
		{Mismatch, "observed.running_build", model.SeverityWarning, "align declared.desired_build with the running build, or rebuild to the desired tag"},
		{DuplicateID, "id", model.SeverityError, "give each card a unique immutable id and rename its file to match"},
		{UnresolvedRef, "declared.key_pointer", model.SeverityError, "point the reference at an existing card id, or remove it"},
		{UnsupportedState, "observed.state", model.SeverityError, "use one of draft, active, stopped, destroyed"},
		{SchemaVersionUnsupported, "schema_version", model.SeverityError, "install a james build that supports this store schema_version"},
		{IDFilenameMismatch, "id", model.SeverityError, "rename the file to <id>.yaml or change id to the file stem"},
	}
}

// Rules returns the whole code table in declaration order as a fresh slice.
func Rules() []Rule { return append([]Rule(nil), table()...) }

// RuleOf returns the table row for one code.
func RuleOf(code Code) (Rule, bool) {
	for _, r := range table() {
		if r.Code == code {
			return r, true
		}
	}
	return Rule{}, false
}

// finding builds a locating finding whose severity and fix come from the code
// table. An empty field means "use the table's default field".
func finding(path string, code Code, field, message string) model.Finding {
	rule, ok := RuleOf(code)
	if !ok {
		// A code absent from the table is a programming error, not a finding
		// the owner can fix. Fail loudly rather than invent a rule.
		panic("gates: finding code " + string(code) + " is not in the A6 table")
	}
	if field == "" {
		field = rule.Field
	}
	return model.Finding{
		Code:     string(code),
		Severity: rule.Severity,
		Card:     path,
		Field:    field,
		Message:  message,
		Fix:      rule.Fix,
	}
}

// %sGate applies the A5 --how gate. The parser is the merged resolver, so a
// missing or free-text source has exactly one definition and one fix.
func EvidenceGate(path, field, how string) model.Finding {
	_, refused, ok := ResolveEvidence(path, field, how)
	if ok {
		return model.Finding{}
	}
	return refused
}

// FieldOwnerGate applies the A4 single-writer rule to one field write. The owner,
// severity, message and exact retry command come from internal/fields.
func FieldOwnerGate(path, field string, verb fields.Verb) model.Finding {
	refused, blocked := fields.CheckWrite(verb, bareField(field))
	if !blocked {
		return model.Finding{}
	}
	refused.Card = path
	refused.Field = field
	return refused
}

// DerivedFieldGate reports a typed derived value. A derived field has no writer
// for any verb; fields.CheckWrite supplies that stable refusal.
func DerivedFieldGate(path, field string) model.Finding {
	refused, blocked := fields.CheckWrite(fields.Set, bareField(field))
	if !blocked || refused.Code != string(DerivedFieldTyped) {
		return model.Finding{}
	}
	refused.Card = path
	refused.Field = field
	return refused
}

// RateSourceGate applies the A5 named-source rule. A named source may be api,
// catalog or manual; anything else is refused and any derived rate prints ?
// rather than a guessed number. The rule is the merged status rule.
func RateSourceGate(path, source string) model.Finding {
	refused := status.RateSourceFinding(path, source)
	if refused.Code == "" {
		return model.Finding{}
	}
	return refused
}

// PlanRequiredGate applies the A9 two-step rule to one billed action: printing a
// plan is free, but applying one needs the exact id printed by that step.
func PlanRequiredGate(path, action string, confirmed bool, planID string) model.Finding {
	if !confirmed || strings.TrimSpace(planID) != "" {
		return model.Finding{}
	}
	return finding(path, PlanRequired, "plan",
		fmt.Sprintf("billed action %s was confirmed without an exact --plan id", action))
}

// DeniedReadGate reports a denied cloud read as UNKNOWN and leaves the state
// untouched. It returns the state it was given, unchanged: a denial can never
// lower a machine to stopped or absent, and this function is the one place
// that rule is expressed. An empty call is not a denial and yields no finding.
func DeniedReadGate(path, state, call string) (string, model.Finding) {
	if strings.TrimSpace(call) == "" {
		return state, model.Finding{}
	}
	return state, finding(path, DeniedRead, "observed.state",
		fmt.Sprintf("cloud read %q was denied; the machine is UNKNOWN, not stopped or absent", call))
}

// StaleGate applies the merged read-model staleness rule. The caller supplies the
// clock and the last observation stamp, so the exact boundary is testable. A
// non-positive max age disables the check rather than flagging every card.
func StaleGate(path, lastObservedAt string, maxAge time.Duration, now time.Time) model.Finding {
	if maxAge <= 0 || !status.Stale(lastObservedAt, maxAge, now) {
		return model.Finding{}
	}
	shown := lastObservedAt
	if strings.TrimSpace(shown) == "" {
		shown = "never"
	}
	return finding(path, Stale, "change_log",
		fmt.Sprintf("last observation %q is older than %s", shown, maxAge))
}

// MismatchGate applies the merged declared-vs-running build rule. No expectation
// and no observation are not mismatches; staleness covers a missing read.
func MismatchGate(path, desired, running string) model.Finding {
	refused := status.MismatchFinding(path, desired, running)
	if refused.Code == "" {
		return model.Finding{}
	}
	return refused
}

// DeletedCardGate applies the A9/R16 no-delete rule. A machine that went away is
// represented by a terminal destroyed state, a reason and a kept change log;
// an absent/deleted/gone/removed state, or a destroyed state without a reason
// or log, is refused. The caller supplies the reason from the card body.
func DeletedCardGate(path, state, reason string, hasLog bool) model.Finding {
	removed := state == "absent" || state == "deleted" || state == "gone" || state == "removed"
	terminal := state == "destroyed"
	if !removed && !(terminal && (strings.TrimSpace(reason) == "" || !hasLog)) {
		return model.Finding{}
	}
	missing := "a reason and a change log"
	if strings.TrimSpace(reason) != "" && !hasLog {
		missing = "its change log"
	} else if hasLog && strings.TrimSpace(reason) == "" {
		missing = "a reason"
	}
	return finding(path, DeletedCard, "observed.state",
		fmt.Sprintf("machine state %q is not a terminal destroyed state with %s", state, missing))
}

// DuplicateIDGate reports two cards claiming the same immutable id.
func DuplicateIDGate(path, id, other string) model.Finding {
	return finding(path, DuplicateID, "id",
		fmt.Sprintf("id %q is already used by %q; ids are immutable and unique", id, other))
}

// UnresolvedRefGate reports a whole-store reference that names no card in the
// store. Refs use the explicit card:<id> form so a relative key path is never
// mistaken for a card link.
func UnresolvedRefGate(path, field, ref string) model.Finding {
	if strings.TrimSpace(ref) == "" {
		return model.Finding{}
	}
	return finding(path, UnresolvedRef, field,
		fmt.Sprintf("reference %q resolves to no card in the store", ref))
}

// UnsupportedStateGate reports an observed state outside the four A6 states. An
// empty state is not a state claim; staleness, not this gate, covers it.
func UnsupportedStateGate(path, state string) model.Finding {
	if strings.TrimSpace(state) == "" {
		return model.Finding{}
	}
	for _, allowed := range AllowedStates() {
		if state == allowed {
			return model.Finding{}
		}
	}
	return finding(path, UnsupportedState, "observed.state",
		fmt.Sprintf("observed state %q is not one of %s", state, strings.Join(AllowedStates(), ", ")))
}

// AllowedStates returns the four A6 states in declaration order.
func AllowedStates() []string { return []string{"draft", "active", "stopped", "destroyed"} }

// SchemaVersionUnsupportedGate refuses a store whose config version this build
// cannot read. Want is this build's supported version.
func SchemaVersionUnsupportedGate(path string, got, want int) model.Finding {
	if got == want {
		return model.Finding{}
	}
	return finding(path, SchemaVersionUnsupported, "schema_version",
		fmt.Sprintf("store schema_version %d is not supported (this build supports %d)", got, want))
}

// IDFilenameMismatchGate reports a card id that does not match its file stem. The
// filename is part of the immutable id contract (A3/A4).
func IDFilenameMismatchGate(path, id string) model.Finding {
	if id == "" {
		return model.Finding{}
	}
	stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if stem == id {
		return model.Finding{}
	}
	return finding(path, IDFilenameMismatch, "id",
		fmt.Sprintf("id %q does not match the file name %q", id, stem))
}

// bareField strips a dotted document path down to the owned field name, so an
// owner check works both with "state" and with "observed.state".
func bareField(field string) string {
	if i := strings.LastIndex(field, "."); i >= 0 {
		return field[i+1:]
	}
	return field
}
