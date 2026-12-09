package output

import "sort"

// ContractVersion is the version of the frozen --json surface. It is pinned to
// SchemaVersion: the surface is versioned, and moving either number is a
// breaking change to a public wire format (PRD §14). TestContractVersionPin
// fails if one moves and the other does not.
const ContractVersion = 1

// Verb is one JSON-capable verb on the root command: its name and the ordered
// names of the payload members BuildEnvelope writes after the shared header.
// The order is part of the contract, not a convenience: a viewer may rely on
// it, and a verb may not re-order its payload without a contract change.
type Verb struct {
	Name   string
	Fields []string
}

// Contract is a snapshot of the frozen surface: the version and every verb
// that carries --json on the root command, each with its payload field order.
type Contract struct {
	Version int
	Verbs   []Verb
}

// Registry returns a fresh Contract describing every verb on the root command
// that declares --json, each with the payload field order its emitEnvelope call
// sites use. The value is built on every call and the package holds no
// package-level state, so a caller may copy or reorder it freely.
//
// Field order is read from the output.Field{...} arguments at each
// emitEnvelope call site in internal/cmd; testdata/json/<verb>.json pins the
// result so a change cannot pass unnoticed.
//
// An entry describes a wire surface, so a verb that is not on the root command
// has none even when its code exists. JMS-80 opened the billed plan surface:
// plan, destroy, ssh and tunnel all carry --json on the root now, so each has
// an entry and a golden (the wave-14 exemptions in
// TestUnregisteredVerbsHaveNoContractEntry were lifted by that card). A verb
// added later without an entry still fails TestContractCoversAllJSONVerbs.
func Registry() Contract {
	verbs := []Verb{
		{Name: "adapters", Fields: []string{"providers", "flags", "capabilities"}},
		{Name: "catalog list", Fields: []string{"specs", "findings"}},
		{Name: "catalog refresh", Fields: []string{"specs", "source", "findings"}},
		{Name: "catalog show", Fields: []string{"spec", "source", "findings"}},
		{Name: "check", Fields: []string{"findings"}},
		{Name: "destroy", Fields: []string{
			"plan_id", "verb", "card", "scope", "adapter", "account", "regions",
			"instance_id", "changes", "cost_delta", "price_source", "expires_at",
			"requires_approval", "source", "summary",
		}},
		{Name: "doctor", Fields: []string{
			"store_ok", "card_count", "unmanaged_count", "schema_version",
			"unmanaged", "duplicate_ids", "findings", "health_findings",
		}},
		{Name: "list", Fields: []string{"cards", "findings"}},
		{Name: "next", Fields: []string{"action"}},
		{Name: "observe", Fields: []string{"card", "field", "how"}},
		{Name: "plan", Fields: []string{
			"plan_id", "verb", "card", "scope", "adapter", "account", "regions",
			"instance_id", "changes", "cost_delta", "price_source", "expires_at",
			"requires_approval", "source", "summary",
		}},
		{Name: "preflight", Fields: []string{"card", "adapter", "verdicts"}},
		{Name: "set", Fields: []string{"card", "field", "value"}},
		{Name: "show", Fields: []string{"card", "body", "section", "cost_per_day", "cost", "price_source", "findings", "derived"}},
		{Name: "ssh", Fields: []string{"argv", "host", "port", "user", "key_path"}},
		{Name: "status", Fields: []string{
			"total", "counts", "costs", "cost_total", "excluded_fixture", "stale", "mismatches",
			"findings", "derived_findings", "next", "derived",
		}},
		// One row per card, selected by the --by-card flag on `status`. The
		// registry names the wire surface, not the flag spelling: the envelope
		// header prints "status by-card". Fields lists the envelope's members
		// only; a row's members live inside `cards` and are pinned by
		// sampleStatusByCardRow and the golden instead of here, because they are
		// not payload members of this envelope. Since JMS-89 (R34.1) each row
		// carries: card, path, adapter, account, region, state, per_day, stale,
		// findings, name, mismatches, next, last_observed_at.
		{Name: "status by-card", Fields: []string{"cards", "findings", "next"}},
		{Name: "sync", Fields: []string{
			"adapter", "account", "regions", "max_age",
			"proposals", "skipped", "findings",
		}},
		{Name: "tunnel", Fields: []string{"argv", "host", "port", "user", "key_path", "forward"}},
		{Name: "validate", Fields: []string{"findings"}},
		{Name: "version", Fields: []string{"version"}},
	}
	sort.Slice(verbs, func(i, j int) bool { return verbs[i].Name < verbs[j].Name })
	return Contract{Version: ContractVersion, Verbs: verbs}
}

// Lookup returns the contract entry registered under name. The second result
// is false when no JSON-capable verb carries that name.
func (c Contract) Lookup(name string) (Verb, bool) {
	for _, verb := range c.Verbs {
		if verb.Name == name {
			return verb, true
		}
	}
	return Verb{}, false
}

// HasVerb reports whether name is a JSON-capable verb on the contract. It is
// the contains lookup a caller uses to check the registry against the root
// command without a second enumeration.
func (c Contract) HasVerb(name string) bool {
	_, ok := c.Lookup(name)
	return ok
}
