// Package fields is the single source of truth for machine-card field
// ownership (ARCHITECTURE A4). Declared fields are written only by `set`,
// observed fields only by `observe` with --how, and derived fields have no
// writer at all. Later verbs call CheckWrite/CheckWrites here instead of
// keeping a private copy of the rule, so they cannot disagree.
//
// This package is pure: names and findings in, names and findings out. No
// file, network, clock or stdout I/O and no package-level mutable state — the
// table is built by a function and returned as a fresh slice on every call.
// Field spellings are a design decision under the open D1 question: they carry
// the A4/ops semantics without ruling a new schema.
package fields

import (
	"strings"

	"github.com/algoboy-kevin/go-james/internal/model"
)

// Owner is one field class of the A4 table.
type Owner string

const (
	Declared Owner = "declared"
	Observed Owner = "observed"
	// Watch is the root-level `watch:` block (F9/R22). Its members are owner
	// declaration written only by `set`, like the declared class, but they sit
	// beside `declared:` rather than inside it (A4/R35). Giving the block its
	// own class keeps fields.Names(Declared) — and the A3 schema drift check
	// that compares it with the shipped schema — exact.
	Watch   Owner = "watch"
	Derived Owner = "derived"
)

// Verb is a field-writing verb. Only these two verbs write fields; `new`
// creates identity and `sync --apply` goes through the same gate at apply time.
type Verb string

const (
	Set     Verb = "set"
	Observe Verb = "observe"
)

// Field is one row of the A4 ownership table. Meaning records the carried
// semantics; it is documentation, not a new requirement.
type Field struct {
	Name    string
	Owner   Owner
	Meaning string
}

// table builds the canonical ownership table. A function (not a package
// variable) keeps this package free of mutable state and prevents a caller
// from editing the one table through a shared slice header.
func table() []Field {
	return []Field{
		// Declared: owner intent, `set` only.
		{"purpose", Declared, "why the machine exists"},
		{"notes", Declared, "owner notes, never a secret"},
		{"keep", Declared, "keep (true) or throwaway (false)"},
		{"key_pointer", Declared, "relative pointer to a key, never its content"},
		{"login_user", Declared, "login user for the machine"},
		{"port", Declared, "SSH/login port"},
		{"route", Declared, "route to reach the machine"},
		{"hourly_rate", Declared, "declared hourly cost rate from a named source"},
		{"monthly_rate", Declared, "declared monthly cost rate from a named source"},
		{"rate_source", Declared, "named source of the rates: api, catalog or manual"},
		{"desired_build", Declared, "desired build tag"},
		{"desired_builds", Declared, "per-workload desired version keyed by workload name (R38)"},
		{"storage_gb", Declared, "declared disk size in GB (R43)"},
		{"volume_type", Declared, "declared disk volume type as the provider spells it (R43)"},
		// The provider-side provisioning inputs (R59/S20 §3). They are declared
		// because the operator declares them, and adapter-neutral because each
		// adapter maps them to its own vocabulary; key_pointer stays the LOCAL
		// file and is never a source for provider_key.
		{"provider_key", Declared, "provider-side key identity the launch attaches (R59)"},
		{"network_group", Declared, "provider-side network group the instance joins (R59)"},
		{"network_subnet", Declared, "provider-side subnet the instance launches into (R59)"},
		// Watch: the root-level declared section, `set` only (F9/R22/R35).
		{"watch.paths", Watch, "remote paths whose newest mtime is watched"},
		{"watch.processes", Watch, "process matchers that must be seen running"},
		{"watch.services", Watch, "service names reported when seen running"},
		{"watch.freshness", Watch, "freshness window as a positive Go duration, e.g. 30m"},
		// Observed: what was seen, `observe` only, with --how.
		{"state", Observed, "observed machine state"},
		{"address", Observed, "observed address"},
		{"size", Observed, "observed size"},
		{"specs", Observed, "observed specs"},
		{"running_build", Observed, "build tag observed running"},
		{"workloads", Observed, "per-workload observed version keyed by workload name (R38)"},
		{"provider_id", Observed, "provider incarnation id"},
		// Derived: computed at read time; no writer, never typed on a card.
		{"cost_per_day", Derived, "cost/day from a named rate source"},
		{"stale", Derived, "last observation older than --max-age"},
		{"mismatch", Derived, "desired build differs from running build"},
		{"progress", Derived, "computed progress toward a declared goal"},
	}
}

// Table returns the whole ownership table in declaration order. The returned
// slice is a copy: editing it cannot change what CheckWrite enforces.
func Table() []Field {
	return append([]Field(nil), table()...)
}

// keyedMembers are the fields whose writer takes a key: "<member>.<name>" is
// one entry of that member (R38/S9 section 4). They are listed here rather than
// as a Field member so the ownership table's positional rows stay exact.
var keyedMembers = map[string]bool{
	"workloads":      true,
	"desired_builds": true,
}

// Keyed splits "<member>.<key>" into the member and the key. It reports false
// when the name is not a keyed write, so an unknown spelling keeps the ordinary
// unknown_field refusal instead of being read as a key.
func Keyed(name string) (member, key string, ok bool) {
	member, key, found := strings.Cut(name, ".")
	if !found || key == "" || !keyedMembers[member] {
		return "", "", false
	}
	return member, key, true
}

// Of looks up one field by its exact YAML spelling, or by the member half of a
// keyed spelling: "workloads.gms" resolves to the "workloads" row so ownership,
// the refusal text and the retry command keep one source (R38).
func Of(name string) (Field, bool) {
	lookup := name
	if member, _, ok := Keyed(name); ok {
		lookup = member
	}
	for _, f := range table() {
		if f.Name == lookup {
			return f, true
		}
	}
	return Field{}, false
}

// Names returns the exact spellings of the fields in one class, in table
// order. Derived() names exist so a validator can detect a typed derived
// value; they are never writable.
func Names(owner Owner) []string {
	out := make([]string, 0)
	for _, f := range table() {
		if f.Owner == owner {
			out = append(out, f.Name)
		}
	}
	return out
}

// Writer returns the sole writing verb of a field. It returns "" for a derived
// field (no writer at all) and for an unknown field.
func Writer(name string) Verb {
	f, ok := Of(name)
	if !ok || f.Owner == Derived {
		return ""
	}
	if f.Owner == Declared || f.Owner == Watch {
		return Set
	}
	return Observe
}

// RetryCommand is the exact command a refused caller must run instead. It is
// named for the owning verb, not the verb that was refused. A derived field
// has no retry command because no verb may write it.
func RetryCommand(verb Verb, name string) string {
	f, ok := Of(name)
	if !ok || f.Owner == Derived {
		return ""
	}
	switch verb {
	case Set:
		return "james set <card> " + name + "=<value>"
	case Observe:
		return "james observe <card> " + name + `=<value> --how "<command you ran or API you read>"`
	default:
		return ""
	}
}

// CheckWrite gates one field write. It returns (finding, true) when the write
// is refused: the finding names the field, the owning verb and the exact retry
// command, and the caller must write nothing. It returns (zero, false) when
// the verb owns the field. Derived fields are refused for every verb.
func CheckWrite(verb Verb, name string) (model.Finding, bool) {
	f, ok := Of(name)
	if !ok {
		return model.Finding{
			Code:     "unknown_field",
			Severity: model.SeverityError,
			Field:    name,
			Message:  string(verb) + " cannot write unknown field \"" + name + "\": no verb owns it",
			Fix:      "remove \"" + name + "\" or add it to the ownership table and the schema",
		}, true
	}
	if f.Owner == Derived {
		return model.Finding{
			Code:     "derived_field_typed",
			Severity: model.SeverityError,
			Field:    name,
			Message:  name + " is derived and has no writer: it is computed at read time, never typed",
			Fix:      "remove \"" + name + "\" from the card; computed values are not stored",
		}, true
	}
	owner := Writer(name)
	if verb == owner {
		return model.Finding{}, false
	}
	return model.Finding{
		Code:     "field_owner_violation",
		Severity: model.SeverityError,
		Field:    name,
		Message:  string(verb) + " may write " + string(f.Owner) + " fields only: \"" + name + "\" is written only by " + string(owner),
		Fix:      RetryCommand(owner, name),
	}, true
}

// CheckWrites gates a batch of writes and returns every refusal in the order
// supplied. One bad field never hides another, matching the yamlio finding
// style (A3/A4).
func CheckWrites(verb Verb, names ...string) []model.Finding {
	var out []model.Finding
	for _, name := range names {
		if finding, refused := CheckWrite(verb, name); refused {
			out = append(out, finding)
		}
	}
	return out
}
