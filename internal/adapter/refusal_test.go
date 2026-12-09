package adapter_test

import (
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/awscli"
)

// This file is the JMS-44 acceptance suite for the one stable refusal mapping.
// It uses no runner, no process and no cloud: a denial is a value, and the
// mapping is a pure function of it.

// wantRefusals is the single fixed-text table: every stable denial code maps to
// exactly one Refusal. A change to a code, message or fix line fails here.
var wantRefusals = []struct {
	name   string
	denial awscli.Denial
	want   adapter.Refusal
}{
	{
		"permission",
		awscli.Denial{Code: awscli.CodePermission, Kind: awscli.DenialPermission},
		adapter.Refusal{
			Code:    awscli.CodePermission,
			Field:   adapter.AccountFlag,
			Message: "the AWS profile refused the billed action",
			Fix:     "grant the required ec2 rights to the default profile, or use an account that has them",
		},
	},
	{
		"timeout",
		awscli.Denial{Code: awscli.CodeTimeout, Kind: awscli.DenialTimeout},
		adapter.Refusal{
			Code:    awscli.CodeTimeout,
			Field:   "aws",
			Message: "the AWS CLI call exceeded its deadline",
			Fix:     "retry when the provider is reachable; no card was changed",
		},
	},
	{
		"spawn failed",
		awscli.Denial{Code: awscli.CodeSpawnFailed, Kind: awscli.DenialSpawn},
		adapter.Refusal{
			Code:    awscli.CodeSpawnFailed,
			Field:   "aws",
			Message: "the AWS CLI could not be started",
			Fix:     "install the AWS CLI on PATH; no card was changed",
		},
	},
	{
		"bad json",
		awscli.Denial{Code: awscli.CodeBadJSON, Kind: awscli.DenialBadJSON},
		adapter.Refusal{
			Code:    awscli.CodeBadJSON,
			Field:   "aws",
			Message: "the AWS CLI returned an unreadable response",
			Fix:     "run the same aws call by hand to see what the endpoint returned, then record it with james observe; no card was changed",
		},
	},
	{
		"not found",
		awscli.Denial{Code: awscli.CodeNotFound, Kind: awscli.DenialNotFound},
		adapter.Refusal{
			Code:    awscli.CodeNotFound,
			Field:   "observed.provider_id",
			Message: "the instance was not found in the configured regions",
			Fix:     "run 'james sync' to rediscover the instance, or record where it lives with 'james adopt --existing <provider-id> --account <profile> --region <region>'",
		},
	},
	{
		"generic",
		awscli.Denial{Code: awscli.CodeGeneric, Kind: awscli.DenialGeneric},
		adapter.Refusal{
			Code:    awscli.CodeGeneric,
			Field:   "aws",
			Message: "the AWS CLI call failed",
			Fix:     "read the provider's message and correct the request; if it named nothing, check the profile, region and provider id with 'james preflight <card>'; no card was changed",
		},
	},
}

// TestRefusalForDenialFixedText covers every stable denial code: the returned
// Refusal is the fixed table entry, the error text is code plus message, and
// the diagnostic Kind never changes the mapping. Editing a message in the
// table or in refusal.go makes this test go RED.
func TestRefusalForDenialFixedText(t *testing.T) {
	for _, tc := range wantRefusals {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := adapter.RefusalForDenial(tc.denial)
			if !ok {
				t.Fatalf("RefusalForDenial(%#v) reported no mapping", tc.denial)
			}
			if got != tc.want {
				t.Errorf("RefusalForDenial(%#v) = %#v, want %#v", tc.denial, got, tc.want)
			}
			if got.Error() != tc.want.Code+": "+tc.want.Message {
				t.Errorf("Error() = %q, want %q", got.Error(), tc.want.Code+": "+tc.want.Message)
			}

			// Kind is diagnostic: the same Code with a different Kind must map
			// identically, so a future classifier change cannot alter text.
			bare := awscli.Denial{Code: tc.denial.Code}
			gotBare, ok := adapter.RefusalForDenial(bare)
			if !ok || gotBare != got {
				t.Errorf("RefusalForDenial(%#v) = %#v, %v; want the same mapping as %#v", bare, gotBare, ok, got)
			}
		})
	}
}

// TestRefusalForDenialZeroIsNotAMapping proves a zero or unknown denial has no
// stable code: the mapping returns the zero Refusal and false rather than
// inventing a code or text.
func TestRefusalForDenialZeroIsNotAMapping(t *testing.T) {
	for _, denial := range []awscli.Denial{
		{},
		{Kind: awscli.DenialPermission},
		{Code: "aws_made_up"},
		{Code: "provider_permission_denied_v2"},
	} {
		got, ok := adapter.RefusalForDenial(denial)
		if ok {
			t.Errorf("RefusalForDenial(%#v) reported a mapping: %#v", denial, got)
		}
		if got != (adapter.Refusal{}) {
			t.Errorf("RefusalForDenial(%#v) = %#v, want the zero Refusal", denial, got)
		}
	}
}

// TestPermissionDeniedRefusalIsTheSharedValue proves the denied-read helper is
// the same single permission mapping, not a second text that can drift.
func TestPermissionDeniedRefusalIsTheSharedValue(t *testing.T) {
	got := adapter.PermissionDeniedRefusal()
	want, ok := adapter.RefusalForDenial(awscli.Denial{Code: awscli.CodePermission})
	if !ok {
		t.Fatal("RefusalForDenial(permission) reported no mapping")
	}
	if got != want {
		t.Errorf("PermissionDeniedRefusal() = %#v, want the shared %#v", got, want)
	}
	if got.Code != "provider_permission_denied" {
		t.Errorf("PermissionDeniedRefusal().Code = %q, want the stable provider_permission_denied", got.Code)
	}
	if strings.Contains(got.Error(), "awscli") || strings.Contains(got.Error(), "exec") {
		t.Errorf("PermissionDeniedRefusal().Error() = %q; it must not describe a process or a raw denial", got.Error())
	}
}

// TestRefusalNeverEchoesProviderText passes a secret-shaped stderr through the
// real classifier and then through the mapping: neither the credential nor the
// provider marker text may appear in the Refusal. RefusalForDenial takes a
// Denial, which carries no stderr, so the only text is the fixed table.
func TestRefusalNeverEchoesProviderText(t *testing.T) {
	const secret = "AKIAIOSFODNN7EXAMPLE/wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
	stderr := "An error occurred (UnauthorizedOperation) when calling the StartInstances " +
		"operation: --profile default --region us-east-1 aws_secret_access_key=" + secret

	denial := awscli.Classify(stderr, 255, false, false)
	if denial.Code != awscli.CodePermission {
		t.Fatalf("Classify(secret-shaped denial) = %#v, want the permission code", denial)
	}
	refusal, ok := adapter.RefusalForDenial(denial)
	if !ok {
		t.Fatal("RefusalForDenial(permission) reported no mapping")
	}
	for _, field := range []string{refusal.Code, refusal.Field, refusal.Message, refusal.Fix, refusal.Error()} {
		for _, leak := range []string{secret, "AKIA", "wJalr", "UnauthorizedOperation", "--region"} {
			if strings.Contains(field, leak) {
				t.Errorf("refusal text %q echoed provider text %q", field, leak)
			}
		}
	}
}

// TestRefusalCodesAreStable pins the wire strings and proves the stability
// predicate accepts every additive code and rejects a renamed or invented one.
func TestRefusalCodesAreStable(t *testing.T) {
	pinned := map[string]string{
		"permission":   awscli.CodePermission,
		"timeout":      awscli.CodeTimeout,
		"spawn failed": awscli.CodeSpawnFailed,
		"bad json":     awscli.CodeBadJSON,
		"not found":    awscli.CodeNotFound,
		"generic":      awscli.CodeGeneric,
	}
	want := map[string]string{
		"permission":   "provider_permission_denied",
		"timeout":      "aws_timeout",
		"spawn failed": "aws_spawn_failed",
		"bad json":     "bad_json",
		"not found":    "aws_not_found",
		"generic":      "aws_failed",
	}
	for name, code := range pinned {
		if code != want[name] {
			t.Errorf("%s code = %q; the stable contract string changed (want %q)", name, code, want[name])
		}
		if !adapter.RefusalCodeStable(code) {
			t.Errorf("RefusalCodeStable(%q) = false; a mapped code must stay stable", code)
		}
	}

	for _, code := range []string{
		adapter.LifecycleAmbiguousCode,
		adapter.ProfileUnsupportedCode,
		adapter.RegionRequiredCode,
		adapter.InvalidInstanceIDCode,
	} {
		if !adapter.RefusalCodeStable(code) {
			t.Errorf("RefusalCodeStable(%q) = false; the additive lifecycle code must stay stable", code)
		}
	}

	for _, code := range []string{"", "aws_made_up", "provider_permission_denied_v2", "aws_timeout_v2"} {
		if adapter.RefusalCodeStable(code) {
			t.Errorf("RefusalCodeStable(%q) = true; an unknown or renamed code is not stable", code)
		}
	}
}

// TestRefusalMappingIsExhaustive proves the table above covers every denial
// code awscli declares: adding a stable code without a mapping fails here
// instead of silently falling through to a generic text.
func TestRefusalMappingIsExhaustive(t *testing.T) {
	declared := []string{
		awscli.CodePermission,
		awscli.CodeTimeout,
		awscli.CodeSpawnFailed,
		awscli.CodeBadJSON,
		awscli.CodeNotFound,
		awscli.CodeGeneric,
	}
	covered := make(map[string]bool, len(wantRefusals))
	for _, tc := range wantRefusals {
		covered[tc.denial.Code] = true
	}
	if len(declared) != len(covered) {
		t.Fatalf("declared codes = %d, covered by the table = %d", len(declared), len(covered))
	}
	for _, code := range declared {
		if !covered[code] {
			t.Errorf("stable denial code %q has no fixed-text entry in the table", code)
		}
	}
}

// TestScopeRefusalCodesAreStable pins the two additive v1.3.0 scope codes
// (W-1, rulings D-4/D-5; JMS-79) to their exact wire strings and proves the
// stability predicate accepts them. A rename would silently change what a
// script or a viewer keys on, so the literals are asserted here, not derived.
func TestScopeRefusalCodesAreStable(t *testing.T) {
	pinned := map[string]string{
		"provider_scope_missing": adapter.ProviderScopeMissingCode,
		"scope_mismatch":         adapter.ScopeMismatchCode,
	}
	for wire, code := range pinned {
		if code != wire {
			t.Errorf("scope refusal code = %q; the stable contract string must stay %q", code, wire)
		}
		if !adapter.RefusalCodeStable(code) {
			t.Errorf("RefusalCodeStable(%q) = false; an additive scope code must be stable", code)
		}
	}
}
