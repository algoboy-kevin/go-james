package cmd

import (
	"bytes"
	"strings"
	"testing"
)

// TestBilledVerbsAreReachableOnRoot proves start, stop and sync --apply are
// the real A9 verbs, not the JMS-3 bootstrap stubs. A missing card is refused
// before any store or provider is touched.
func TestBilledVerbsAreReachableOnRoot(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []struct {
		args    []string
		message string
	}{
		{[]string{"start"}, "accepts 1 arg(s)"},
		{[]string{"stop"}, "accepts 1 arg(s)"},
		{[]string{"sync", "--apply"}, "sync --apply names exactly one card"},
	} {
		var stdout, stderr bytes.Buffer
		code := Execute(tc.args, &stdout, &stderr)
		if code != ExitFindings && code != ExitUsage {
			t.Errorf("%v: exit %d, want a refusal (1 or 2); stdout=%q stderr=%q", tc.args, code, stdout.String(), stderr.String())
		}
		if strings.Contains(stdout.String()+stderr.String(), "not_implemented") {
			t.Errorf("%v: bootstrap stub still registered", tc.args)
		}
		if !strings.Contains(stdout.String()+stderr.String(), tc.message) {
			t.Errorf("%v: refusal lacks %q; stdout=%q stderr=%q", tc.args, tc.message, stdout.String(), stderr.String())
		}
	}
}
