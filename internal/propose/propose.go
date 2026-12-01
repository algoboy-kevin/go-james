// Package propose is the pure diff of cloud facts against the values a card
// currently carries (ARCHITECTURE A8; PRD §§1, 6, 8). It takes values from
// its caller and returns values: no file, network, clock or stdout I/O, no
// package-level mutable state, and no write back to a store. Applying a
// change is a separate, later step that must go through the owning writer in
// internal/fields (A4).
package propose

import "sort"

// Values is one set of facts keyed by the exact card field spelling. Either
// side may omit a field; an omitted current value means the card has no such
// value yet, and an omitted observed value is never proposed as a change.
type Values map[string]string

// Change is one proposed field change. From is the current card value, To is
// the observed value, and How names the command or API that observed To. How
// is a name of a read, never a credential value (A9).
type Change struct {
	Field string
	From  string
	To    string
	How   string
}

// Diff returns the changed fields in stable field-name order. A field is a
// change only when it appears in observed and its value differs from the
// corresponding current value; unchanged and unobserved fields produce no
// change. The returned slice is fresh, so editing it cannot affect the
// inputs or any later call.
func Diff(current, observed Values, how string) []Change {
	fields := make([]string, 0, len(observed))
	for field := range observed {
		fields = append(fields, field)
	}
	sort.Strings(fields)

	out := make([]Change, 0, len(fields))
	for _, field := range fields {
		to := observed[field]
		from, present := current[field]
		if present && from == to {
			continue
		}
		out = append(out, Change{Field: field, From: from, To: to, How: how})
	}
	return out
}
