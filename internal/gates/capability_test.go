// File capability_test.go: the R54 capability surface, proven against the one
// table that also produces CAPABILITY.NOT_SUPPORTED. The package is `gates`
// (not gates_test) on purpose: R54.2 requires a test that EXTENDS the
// unimplemented-verb table and sees both surfaces move, which is only possible
// from inside the package that owns it.
package gates

import (
	"strings"
	"testing"
)

// TestUnimplementedVerbsDrivesCapabilityLinesAndVerdict is R54.2. It extends
// the one table and proves:
//
//  1. the printed `adapters` surface gains `not implemented: resize`;
//  2. IsUnimplementedVerb starts answering yes for the new verb, which is the
//     verdict the plan gate refuses with CAPABILITY.NOT_SUPPORTED.
//
// Neither surface is allowed to keep its own copy of the list: if they did, the
// extension would move one and not the other.
func TestUnimplementedVerbsDrivesCapabilityLinesAndVerdict(t *testing.T) {
	original := append([]string(nil), unimplementedVerbs...)
	t.Cleanup(func() { unimplementedVerbs = original })

	before := Capabilities(PermissionAdapter)
	if !hasLine(before.Lines(), "not implemented: create") {
		t.Fatalf("baseline surface does not list create: %v", before.Lines())
	}
	if hasLine(before.Lines(), "not implemented: resize") {
		t.Fatal("baseline surface already lists resize; the test would prove nothing")
	}
	if IsUnimplementedVerb("resize") {
		t.Fatal("resize is already a capability gap before the table is extended")
	}

	unimplementedVerbs = append(append([]string(nil), original...), "resize")

	after := Capabilities(PermissionAdapter)
	if !hasLine(after.Lines(), "not implemented: resize") {
		t.Fatalf("printed surface did not change with the table: %v", after.Lines())
	}
	if !IsUnimplementedVerb("resize") {
		t.Fatal("the verdict did not change with the table: resize is not a capability gap")
	}
	if got := CapabilityFinding("web-1", "resize").Code; got != CapabilityNotSupportedCode {
		t.Fatalf("finding code = %q, want %q", got, CapabilityNotSupportedCode)
	}
	// The extended verb has no recorded requirement, so the surface must not
	// invent a `would require` line for it.
	for _, entry := range after.WouldRequire {
		if entry.Verb == "resize" {
			t.Fatalf("would_require invented actions for resize: %v", entry.Actions)
		}
	}
}

// TestCapabilityActionsMatchPermissionTable is R54.4: every implemented verb's
// action list is the S10 permission table verbatim and in probe order, and the
// unimplemented verb's would-require list is the launch set. A hand-copied
// second table would drift here.
func TestCapabilityActionsMatchPermissionTable(t *testing.T) {
	capability := Capabilities(PermissionAdapter)
	if len(capability.Implemented) != len(ImplementedVerbs()) {
		t.Fatalf("implemented = %v, want %v", capability.Implemented, ImplementedVerbs())
	}
	for _, entry := range capability.Implemented {
		want, ok := Permissions(entry.Verb)
		if !ok {
			t.Fatalf("implemented verb %q has no permission contract", entry.Verb)
		}
		if got, wantNames := entry.Actions, actionNames(want); !sameActions(got, wantNames) {
			t.Errorf("%s actions = %v, want %v", entry.Verb, got, wantNames)
		}
	}
	if len(capability.NotImplemented) != len(UnimplementedVerbs()) {
		t.Fatalf("unimplemented = %v, want %v", capability.NotImplemented, UnimplementedVerbs())
	}
	for _, entry := range capability.WouldRequire {
		want, ok := UnimplementedRequirements(entry.Verb)
		if !ok {
			t.Fatalf("would-require verb %q has no requirements entry", entry.Verb)
		}
		if got, wantNames := entry.Actions, actionNames(want); !sameActions(got, wantNames) {
			t.Errorf("%s would require %v, want %v", entry.Verb, got, wantNames)
		}
	}
}

// TestCapabilityOtherAdapterHasNoActions keeps the surface honest for an
// adapter with no provider-permission contract: the verbs are still listed but
// no action is invented for them.
func TestCapabilityOtherAdapterHasNoActions(t *testing.T) {
	capability := Capabilities("digitalocean")
	for _, entry := range capability.Implemented {
		if len(entry.Actions) != 0 {
			t.Errorf("%s actions = %v, want none for an adapter with no permission contract",
				entry.Verb, entry.Actions)
		}
	}
	if len(capability.WouldRequire) != 0 {
		t.Errorf("would_require = %v, want none", capability.WouldRequire)
	}
	// The gap itself is adapter-independent: james does not implement `create`
	// for any provider.
	if !hasLine(capability.Lines(), "not implemented: create") {
		t.Errorf("digitalocean surface lost the create gap: %v", capability.Lines())
	}
}

func hasLine(lines []string, want string) bool {
	for _, line := range lines {
		if strings.TrimSpace(line) == want {
			return true
		}
	}
	return false
}

func sameActions(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
