package james

import (
	"bytes"
	"strings"
	"testing"
)

// TestValidateIsReachableOnRoot proves the real verb is registered on the root
// command, not merely constructible in its own package. A missing registration
// leaves the JMS-3 bootstrap stub answering "not_implemented".
func TestValidateIsReachableOnRoot(t *testing.T) {
	var stdout, stderr bytes.Buffer
	root := NewRootCmd(&stdout, &stderr)
	root.SetArgs([]string{"validate", "--json"})

	err := root.Execute()
	if err == nil {
		t.Fatal("validate with no paths should refuse with a non-zero exit")
	}
	if !strings.Contains(stdout.String(), `"code":"no_paths"`) {
		t.Fatalf("validate is not the real verb on root; stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
	if strings.Contains(stdout.String(), "not_implemented") {
		t.Fatalf("bootstrap stub still registered: %q", stdout.String())
	}
}
