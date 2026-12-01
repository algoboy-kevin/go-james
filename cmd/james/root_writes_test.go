package james

import (
	"bytes"
	"strings"
	"testing"
)

// TestWriteVerbsAreReachableOnRoot proves set and observe are registered on
// the root command, not merely constructible in their own package. A missing
// registration leaves the JMS-3 bootstrap stub answering "not_implemented".
func TestWriteVerbsAreReachableOnRoot(t *testing.T) {
	cases := []struct {
		args []string
		code string
	}{
		{args: []string{"set", "--json"}, code: `"code":"usage"`},
		{args: []string{"observe", "--json"}, code: `"code":"no_card"`},
	}
	for _, tc := range cases {
		var stdout, stderr bytes.Buffer
		root := NewRootCmd(&stdout, &stderr)
		root.SetArgs(tc.args)
		if err := root.Execute(); err == nil {
			t.Fatalf("%v should refuse with a non-zero exit", tc.args)
		}
		got := stdout.String()
		if !strings.Contains(got, tc.code) {
			t.Fatalf("%v: expected real refusal %s, stdout=%q stderr=%q", tc.args, tc.code, got, stderr.String())
		}
		if strings.Contains(got, "not_implemented") {
			t.Fatalf("%v: bootstrap stub still registered: %q", tc.args, got)
		}
	}
}
