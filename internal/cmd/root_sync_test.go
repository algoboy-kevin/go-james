package cmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// TestSyncIsReachableOnRoot proves the real sync verb, not the JMS-3 bootstrap
// stub, is registered on the root command. With no --account the verb refuses
// through its JSON envelope (A7 exit 1) before touching any store.
func TestSyncIsReachableOnRoot(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var stdout, stderr bytes.Buffer
	code := Execute([]string{"sync", "--json"}, &stdout, &stderr)
	if code != ExitFindings {
		t.Fatalf("sync --json with no account: exit %d, want %d; stdout=%q stderr=%q", code, ExitFindings, stdout.String(), stderr.String())
	}
	if strings.Contains(stdout.String(), "not_implemented") {
		t.Fatalf("bootstrap stub still registered: %q", stdout.String())
	}
	if stderr.String() != "" {
		t.Fatalf("JSON refusal wrote to stderr: %q", stderr.String())
	}
	var env struct {
		Command string `json:"command"`
		OK      bool   `json:"ok"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("sync --json is not one envelope: %v; stdout=%q", err, stdout.String())
	}
	if env.Command != "sync" || env.OK {
		t.Fatalf("unexpected envelope: command=%q ok=%v stdout=%q", env.Command, env.OK, stdout.String())
	}
	if !strings.Contains(stdout.String(), "sync:") {
		t.Fatalf("refusal message does not name the verb: %q", stdout.String())
	}
}
