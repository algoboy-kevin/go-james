package james

import (
	"bytes"
	"strings"
	"testing"
)

// TestNewIsReachableOnRoot proves new is registered on the root command, not
// merely constructible in its own package. A missing registration leaves the
// JMS-3 bootstrap stub answering "not_implemented".
func TestNewIsReachableOnRoot(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Execute([]string{"new"}, &stdout, &stderr)
	if code == ExitOK {
		t.Fatal("new with no title should refuse with a non-zero exit")
	}
	got := stderr.String()
	if !strings.Contains(got, "new needs exactly one title") {
		t.Fatalf("new is not the real verb on root; stdout=%q stderr=%q", stdout.String(), got)
	}
	if strings.Contains(got, "not_implemented") {
		t.Fatalf("bootstrap stub still registered: %q", got)
	}
}
