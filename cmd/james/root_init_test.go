package james

import (
	"bytes"
	"strings"
	"testing"
)

// TestInitIsReachableOnRoot proves init is registered on the root command,
// not merely constructible in its own package. A missing registration leaves
// the JMS-3 bootstrap stub answering "not_implemented".
func TestInitIsReachableOnRoot(t *testing.T) {
	var stdout, stderr bytes.Buffer
	root := NewRootCmd(&stdout, &stderr)
	root.SetArgs([]string{"init", "--dry-run", "--store", t.TempDir()})

	if err := root.Execute(); err != nil {
		t.Fatalf("init --dry-run should preview without error: %v", err)
	}
	got := stdout.String()
	if !strings.Contains(got, "init: would create") {
		t.Fatalf("init is not the real verb on root; stdout=%q stderr=%q", got, stderr.String())
	}
	if strings.Contains(got, "not_implemented") {
		t.Fatalf("bootstrap stub still registered: %q", got)
	}
}
