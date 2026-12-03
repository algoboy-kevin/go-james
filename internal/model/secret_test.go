package model_test

import (
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/model"
)

// TestCredentialShaped pins the one composed predicate `set` refuses with and
// `validate` reports with: key material, inline assignments, provider tokens
// and an inline user@host login are caught, while every shape a pointer is
// allowed to be stays clean.
func TestCredentialShaped(t *testing.T) {
	yes := []string{
		"-----BEGIN OPENSSH PRIVATE KEY-----",
		"AKIAIOSFODNN7EXAMPLE",
		"password=hunter2-not-a-path",
		"ops@203.0.113.10",
		"api_key=abcd",
		"ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQC7EXAMPLE",
		"aB3dE5fG7hJ9kL1mN3pQ5rS7",
	}
	no := []string{
		"", "keys/id_ed25519", "./keys/web.pem", "~/.ssh/web.pem",
		"prod-profile", "us-east-1",
	}
	for _, value := range yes {
		if !model.CredentialShaped(value) {
			t.Errorf("CredentialShaped(%q) = false; want true", value)
		}
	}
	for _, value := range no {
		if model.CredentialShaped(value) {
			t.Errorf("CredentialShaped(%q) = true; want false", value)
		}
	}
}

// TestSecretShapedStaysNarrow proves the base rule did not widen while it was
// moved: a long mixed token is still caught, and a path keeps every separator
// the composed rule would otherwise trip on.
func TestSecretShapedStaysNarrow(t *testing.T) {
	opaque := strings.Repeat("aB3", 10)
	if !model.SecretShaped(opaque) {
		t.Fatalf("SecretShaped(%q) = false; a long mixed token must be caught", opaque)
	}
	for _, path := range []string{
		"keys/id_ed25519", "./keys/web.pem", "~/.ssh/web.pem",
		"user=ops", "host:22", "prod-profile", "us-east-1",
	} {
		if model.SecretShaped(path) {
			t.Errorf("SecretShaped(%q) = true; the base rule must accept paths", path)
		}
	}
}

// TestCredentialMaterialShapedOmitsUserHost separates the two arms the port
// field relies on: the material rule refuses key material but not a lone
// "user@host" login.
func TestCredentialMaterialShapedOmitsUserHost(t *testing.T) {
	if model.CredentialMaterialShaped("ops@203.0.113.10") {
		t.Error("CredentialMaterialShaped(\"ops@203.0.113.10\") = true; the user@host arm belongs to CredentialShaped")
	}
	if !model.CredentialMaterialShaped("password=hunter2") {
		t.Error("CredentialMaterialShaped(\"password=hunter2\") = false; want true")
	}
}
