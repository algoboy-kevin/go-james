package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReadModelVerbsAreReachableOnRoot proves the five JMS-13 read verbs are
// registered on the root command, not the JMS-3 bootstrap stubs.
func TestReadModelVerbsAreReachableOnRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".james", "machines"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"list", "show", "status", "next", "doctor"} {
		var stdout, stderr bytes.Buffer
		code := Execute([]string{name, "--json"}, &stdout, &stderr)
		if code == 2 && strings.Contains(stderr.String(), "unknown command") {
			t.Errorf("%s --json: unknown command; stdout=%q stderr=%q", name, stdout.String(), stderr.String())
		}
		if strings.Contains(stdout.String()+stderr.String(), "not_implemented") {
			t.Errorf("%s --json: bootstrap stub still registered", name)
		}
		var env struct {
			Command string `json:"command"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
			t.Errorf("%s --json did not emit one envelope: %v; stdout=%q stderr=%q", name, err, stdout.String(), stderr.String())
			continue
		}
		if env.Command != name {
			t.Errorf("%s --json envelope command = %q", name, env.Command)
		}
	}
}
