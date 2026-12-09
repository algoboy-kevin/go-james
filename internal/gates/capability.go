// Package gates capability surface (R54, S17 §4).
//
// `james adapters <name>` answers two questions the binary already knows:
// which billed verbs james implements for that adapter, and which ones it
// knows by name but does not implement. It is not a new table: the supported
// verbs come from ImplementedVerbs(), the gaps from UnimplementedVerbs() — the
// same table CapabilityFinding reads to refuse a plan with
// CAPABILITY.NOT_SUPPORTED — and the actions each verb requires from the S10
// permission table. A test extends UnimplementedVerbs() and proves both
// surfaces move together (R54.2).
//
// The file is pure: names in, lines out, no file, clock or process.
package gates

import (
	"fmt"
	"strings"
)

// VerbActions is one implemented verb and the provider actions it requires, in
// probe order. Actions is empty for an adapter with no permission contract, so
// `adapters` never invents an action.
type VerbActions struct {
	Verb    string   `json:"verb"`
	Actions []string `json:"actions"`
}

// Capability is one adapter's answer: what it supports, what it does not, and
// what the gap would require. A planned-but-unbuilt verb appears only under
// NotImplemented, never mixed into Implemented (S17 §4 ruling).
type Capability struct {
	Adapter        string        `json:"adapter"`
	Implemented    []VerbActions `json:"implemented"`
	NotImplemented []string      `json:"unimplemented"`
	WouldRequire   []VerbActions `json:"would_require"`
}

// Capabilities returns the capability table for one adapter name. Every
// registered adapter shares the same billed verbs, so Implemented is the same
// list for each; only the AWS adapter has a permission contract, so another
// adapter's actions are empty rather than guessed.
func Capabilities(adapter string) Capability {
	name := strings.ToLower(strings.TrimSpace(adapter))
	capability := Capability{Adapter: name}

	implemented := ImplementedVerbs()
	capability.Implemented = make([]VerbActions, 0, len(implemented))
	for _, verb := range implemented {
		capability.Implemented = append(capability.Implemented, VerbActions{
			Verb:    verb,
			Actions: actionNames(requiredActionsFor(name, verb)),
		})
	}

	gaps := UnimplementedVerbs()
	capability.NotImplemented = make([]string, 0, len(gaps))
	capability.WouldRequire = make([]VerbActions, 0, len(gaps))
	for _, verb := range gaps {
		capability.NotImplemented = append(capability.NotImplemented, verb)
		// A gap with no recorded requirement contributes no would-require
		// line: an empty list would read as "needs nothing", which is a claim
		// the table does not make.
		if actions := actionNames(unimplementedRequirementsFor(name, verb)); len(actions) != 0 {
			capability.WouldRequire = append(capability.WouldRequire, VerbActions{Verb: verb, Actions: actions})
		}
	}
	return capability
}

// requiredActionsFor is the AWS policy set for an implemented verb, or none for
// an adapter with no permission contract.
func requiredActionsFor(adapter, verb string) []Permission {
	if adapter != PermissionAdapter {
		return nil
	}
	got, ok := Permissions(verb)
	if !ok {
		return nil
	}
	return got
}

// unimplementedRequirementsFor is what a capability gap would require, again
// only for the adapter the permission table describes.
func unimplementedRequirementsFor(adapter, verb string) []Permission {
	if adapter != PermissionAdapter {
		return nil
	}
	got, ok := UnimplementedRequirements(verb)
	if !ok {
		return nil
	}
	return got
}

// actionNames projects permissions onto the action spellings a reader can paste
// into a policy.
func actionNames(permissions []Permission) []string {
	out := make([]string, 0, len(permissions))
	for _, permission := range permissions {
		out = append(out, permission.Action)
	}
	return out
}

// Lines renders the text surface S17 §4 spells: the implemented verbs with the
// provider actions each requires, then one `not implemented: <verb>` line per
// gap, then one `would require: <actions>` line per gap the table can answer
// for. It is the single rendering both the verb and its tests use.
func (c Capability) Lines() []string {
	out := make([]string, 0, len(c.Implemented)+len(c.WouldRequire)+2)
	adapter := strings.TrimSpace(c.Adapter)
	if adapter == "" {
		adapter = "adapter"
	}
	out = append(out, adapter+":")
	for _, entry := range c.Implemented {
		actions := strings.Join(entry.Actions, ", ")
		if actions == "" {
			actions = "-"
		}
		out = append(out, fmt.Sprintf("  %s: %s", entry.Verb, actions))
	}
	for _, verb := range c.NotImplemented {
		out = append(out, "not implemented: "+verb)
	}
	for _, entry := range c.WouldRequire {
		out = append(out, fmt.Sprintf("would require: %s", strings.Join(entry.Actions, ", ")))
	}
	return out
}
