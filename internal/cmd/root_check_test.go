package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCheckIsReachableOnRoot proves the real check verb, not the JMS-3 bootstrap
// stub, is registered on the root command. Removing the registration makes
// this test fail with "not_implemented". HOME is redirected to a temp dir so
// no real ~/.james store is read.
func TestCheckIsReachableOnRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".james", "machines"), 0o755); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := Execute([]string{"check", "--json"}, &stdout, &stderr)
	if code != ExitOK {
		t.Fatalf("check on an empty store: exit %d, stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if strings.Contains(stdout.String(), "not_implemented") {
		t.Fatalf("bootstrap stub still registered: %q", stdout.String())
	}
	var env struct {
		Command string `json:"command"`
		OK      bool   `json:"ok"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("check --json is not one envelope: %v; stdout=%q", err, stdout.String())
	}
	if env.Command != "check" || !env.OK {
		t.Fatalf("unexpected envelope: command=%q ok=%v stdout=%q", env.Command, env.OK, stdout.String())
	}
}

// TestCheckFindingsMapToExitOne proves the real exitStatus wiring: an
// error-severity finding from gates must reach the process as A7 exit 1.
func TestCheckFindingsMapToExitOne(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	machines := filepath.Join(home, ".james", "machines")
	if err := os.MkdirAll(machines, 0o755); err != nil {
		t.Fatal(err)
	}
	bad := "---\nid: bad-card\nstate: unsupported\n---\n"
	if err := os.WriteFile(filepath.Join(machines, "bad.yaml"), []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := Execute([]string{"check", "--json"}, &stdout, &stderr)
	if code != ExitFindings {
		t.Fatalf("check with an error finding: exit %d, want %d; stdout=%q stderr=%q", code, ExitFindings, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), `"ok":false`) {
		t.Fatalf("check --json did not report failure: %q", stdout.String())
	}
}
