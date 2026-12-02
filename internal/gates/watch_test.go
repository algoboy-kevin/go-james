package gates_test

import (
	"strings"
	"testing"
	"time"

	"github.com/algoboy-kevin/go-james/internal/gates"
)

// TestR22TypedDerivedRefusal proves a hand-typed R22 derived value is refused
// by check with the stable code, while a declared watch block is accepted.
func TestR22TypedDerivedRefusal(t *testing.T) {
	const at = "2026-12-01T10:00:00Z"
	root := t.TempDir()
	typed := strings.Replace(cardYAML("web-1", "active", "v1", "v1", "manual", at, "", ""),
		`adapter: "aws"`,
		"adapter: \"aws\"\nliveness: live\nfreshness: fresh\nservice_set:\n  - nginx", 1)
	writeCard(t, root, "web-1.yaml", typed)

	watched := strings.Replace(cardYAML("web-2", "active", "v1", "v1", "manual", at, "", ""),
		`adapter: "aws"`,
		"adapter: \"aws\"\nwatch:\n  paths:\n    - /srv/app\n  processes:\n    - nginx\n  services:\n    - nginx\n  freshness: 30m", 1)
	writeCard(t, root, "web-2.yaml", watched)

	result := gates.Check(gates.Options{Store: tempStore{root}, Now: time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC)})
	if result.Err != nil {
		t.Fatalf("check error = %v", result.Err)
	}
	typedFindings := 0
	for _, f := range result.Findings {
		if f.Code == "derived_field_typed" {
			typedFindings++
			if f.Card != "machines/web-1.yaml" {
				t.Errorf("typed derived finding for %q, want only web-1", f.Card)
			}
		}
	}
	if typedFindings != 3 {
		t.Fatalf("derived_field_typed findings = %d, want 3: %+v", typedFindings, result.Findings)
	}
	for _, f := range result.Findings {
		if f.Card == "machines/web-2.yaml" && f.Severity == "error" {
			t.Errorf("valid watch card produced an error finding: %+v", f)
		}
	}
}
