package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSyncIsReachableOnRoot proves the real sync verb, not the JMS-3 bootstrap
// stub, is registered on the root command. With an empty store and no
// --account the verb resolves the default profile (JMS-68) and prints one
// successful JSON envelope instead of the bootstrap refusal.
func TestSyncIsReachableOnRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".james", "machines"), 0o755); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := Execute([]string{"sync", "--json"}, &stdout, &stderr)
	if code != ExitOK {
		t.Fatalf("sync --json on an empty store: exit %d, want %d; stdout=%q stderr=%q", code, ExitOK, stdout.String(), stderr.String())
	}
	if strings.Contains(stdout.String(), "not_implemented") {
		t.Fatalf("bootstrap stub still registered: %q", stdout.String())
	}
	if stderr.String() != "" {
		t.Fatalf("JSON success wrote to stderr: %q", stderr.String())
	}
	var env struct {
		Command string `json:"command"`
		OK      bool   `json:"ok"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("sync --json is not one envelope: %v; stdout=%q", err, stdout.String())
	}
	if env.Command != "sync" || !env.OK {
		t.Fatalf("unexpected envelope: command=%q ok=%v stdout=%q", env.Command, env.OK, stdout.String())
	}
}
