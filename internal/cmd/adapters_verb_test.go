// File adapters_verb_test.go: R54/S17 §4 through the real cobra verb.
//
// The surface must be the gates tables, not a second copy: these cases compare
// the printed text with gates.Capabilities(...).Lines() verbatim, compare the
// JSON action lists with the S10 permission table, and extend the table through
// the injected function to prove the printed list moves with it (R54.2).
package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/gates"
)

// TestAdaptersAWSListsImplementedAndNotImplemented is R54.1/R54.4: the text
// form lists the implemented verbs with the actions each requires, marks every
// unimplemented verb, and states what the gap would require — byte-identical to
// the gates rendering, so there is no second table.
func TestAdaptersAWSListsImplementedAndNotImplemented(t *testing.T) {
	verb := NewAdaptersVerb(defaultAdaptersDeps())
	out, err := runCommand(verb, "aws")
	if err != nil {
		t.Fatalf("adapters aws: %v (%q)", err, out)
	}
	want := strings.Join(gates.Capabilities("aws").Lines(), "\n") + "\n"
	if out != want {
		t.Fatalf("adapters aws = %q, want the capability table %q", out, want)
	}
	for _, needle := range []string{
		"start: ec2:StartInstances",
		"stop: ec2:StopInstances",
		"destroy: ec2:TerminateInstances",
		"not implemented: create",
		"would require: ec2:RunInstances",
	} {
		if !strings.Contains(out, needle) {
			t.Errorf("adapters aws does not print %q:\n%s", needle, out)
		}
	}
}

// TestAdaptersAWSJSONCarriesPerVerbActions is R54.3: one machine-readable
// envelope carrying the same structure, with the per-verb action list.
func TestAdaptersAWSJSONCarriesPerVerbActions(t *testing.T) {
	verb := NewAdaptersVerb(defaultAdaptersDeps())
	out, err := runCommand(verb, "aws", "--json")
	if err != nil {
		t.Fatalf("adapters aws --json: %v (%q)", err, out)
	}
	if strings.Count(strings.TrimSpace(out), "\n") != 0 {
		t.Fatalf("--json printed more than one envelope: %q", out)
	}
	var env struct {
		Schema       int                 `json:"schema"`
		Command      string              `json:"command"`
		OK           bool                `json:"ok"`
		Providers    []string            `json:"providers"`
		Flags        map[string][]string `json:"flags"`
		Capabilities []gates.Capability  `json:"capabilities"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("decode envelope: %v; raw=%q", err, out)
	}
	if env.Schema != 1 || env.Command != "adapters" || !env.OK {
		t.Fatalf("envelope header = %+v", env)
	}
	if len(env.Providers) != 1 || env.Providers[0] != "aws" {
		t.Fatalf("providers = %v, want [aws]", env.Providers)
	}
	if len(env.Flags["aws"]) == 0 {
		t.Error("the envelope dropped the adapter's flags")
	}
	if len(env.Capabilities) != 1 || env.Capabilities[0].Adapter != "aws" {
		t.Fatalf("capabilities = %+v, want the aws table", env.Capabilities)
	}
	capability := env.Capabilities[0]
	if len(capability.Implemented) != len(gates.ImplementedVerbs()) {
		t.Fatalf("implemented = %+v, want %v", capability.Implemented, gates.ImplementedVerbs())
	}
	for _, entry := range capability.Implemented {
		// R54.4: the action list is the S10 permission table verbatim.
		permissions, ok := gates.Permissions(entry.Verb)
		if !ok {
			t.Fatalf("implemented verb %q has no permission contract", entry.Verb)
		}
		want := make([]string, 0, len(permissions))
		for _, permission := range permissions {
			want = append(want, permission.Action)
		}
		if strings.Join(entry.Actions, ",") != strings.Join(want, ",") {
			t.Errorf("%s actions = %v, want %v", entry.Verb, entry.Actions, want)
		}
	}
	if len(capability.NotImplemented) != 1 || capability.NotImplemented[0] != "create" {
		t.Errorf("unimplemented = %v, want [create]", capability.NotImplemented)
	}
	if len(capability.WouldRequire) != 1 || capability.WouldRequire[0].Verb != "create" {
		t.Fatalf("would_require = %+v, want one entry for create", capability.WouldRequire)
	}
	if !containsString(capability.WouldRequire[0].Actions, "ec2:RunInstances") {
		t.Errorf("would_require actions = %v, want ec2:RunInstances", capability.WouldRequire[0].Actions)
	}
}

// TestAdaptersUnknownNameRefuses is S17 §4's refusal: an unknown name lists the
// ones that exist, on both surfaces.
func TestAdaptersUnknownNameRefuses(t *testing.T) {
	out, err := runCommand(NewAdaptersVerb(defaultAdaptersDeps()), "nope")
	if err == nil {
		t.Fatalf("an unknown adapter was accepted: %q", out)
	}
	var refusal *refusalError
	if !errors.As(err, &refusal) || refusal.Code != unknownAdapterCode {
		t.Fatalf("refusal = %#v, want code %q", err, unknownAdapterCode)
	}
	for _, want := range []string{"aws", "digitalocean"} {
		if !strings.Contains(refusal.Fix, want) {
			t.Errorf("fix %q does not list %q", refusal.Fix, want)
		}
	}
	if code := ExitCode(err); code != ExitFindings {
		t.Errorf("exit = %d, want %d", code, ExitFindings)
	}

	var stdout, stderr bytes.Buffer
	if code := Execute([]string{"adapters", "nope", "--json"}, &stdout, &stderr); code != ExitFindings {
		t.Fatalf("adapters nope --json exit = %d, want %d", code, ExitFindings)
	}
	var env struct {
		Command string `json:"command"`
		OK      bool   `json:"ok"`
		Error   struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("failure envelope: %v; raw=%q", err, stdout.String())
	}
	if env.Command != "adapters" || env.OK || env.Error.Code != unknownAdapterCode {
		t.Fatalf("failure envelope = %+v", env)
	}
}

// TestAdaptersSurfaceFollowsTheTable is R54.2's printed half: extending the
// table the verb reads changes what it prints, so the surface cannot be a
// hand-written list. The verdict half (CAPABILITY.NOT_SUPPORTED) is proven in
// internal/gates, where the table can be extended for the whole package.
func TestAdaptersSurfaceFollowsTheTable(t *testing.T) {
	baseline, err := runCommand(NewAdaptersVerb(defaultAdaptersDeps()), "aws")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(baseline, "not implemented: resize") {
		t.Fatal("the baseline surface already lists resize; the test would prove nothing")
	}

	deps := defaultAdaptersDeps()
	deps.Capabilities = func(name string) gates.Capability {
		capability := gates.Capabilities(name)
		capability.NotImplemented = append(capability.NotImplemented, "resize")
		return capability
	}
	extended, err := runCommand(NewAdaptersVerb(deps), "aws")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(extended, "not implemented: resize") {
		t.Fatalf("the printed list did not change with the table:\n%s", extended)
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
