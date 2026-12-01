package cmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// TestAdaptersIsReachableOnRoot proves the real adapters verb, not the JMS-3
// bootstrap stub, is registered and that the registry lists both fakes.
func TestAdaptersIsReachableOnRoot(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var stdout, stderr bytes.Buffer
	code := Execute([]string{"adapters", "--json"}, &stdout, &stderr)
	if code != ExitOK {
		t.Fatalf("adapters --json: exit %d, stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if strings.Contains(stdout.String(), "not_implemented") {
		t.Fatalf("bootstrap stub still registered: %q", stdout.String())
	}
	var env struct {
		Command   string              `json:"command"`
		OK        bool                `json:"ok"`
		Providers []string            `json:"providers"`
		Flags     map[string][]string `json:"flags"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("adapters --json is not one envelope: %v; stdout=%q", err, stdout.String())
	}
	if env.Command != "adapters" || !env.OK {
		t.Fatalf("unexpected envelope: command=%q ok=%v stdout=%q", env.Command, env.OK, stdout.String())
	}
	want := map[string]bool{"aws": true, "digitalocean": true}
	for _, name := range env.Providers {
		delete(want, name)
		if len(env.Flags[name]) == 0 {
			t.Errorf("provider %q has no flags in the envelope", name)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing registered providers %v; providers=%v", want, env.Providers)
	}
}
