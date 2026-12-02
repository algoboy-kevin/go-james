package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/model"
)

// countRootVerbs reports how many times name appears on the real root tree.
func countRootVerbs(name string) int {
	var out, errOut bytes.Buffer
	root := NewRootCmd(&out, &errOut)
	count := 0
	for _, command := range root.Commands() {
		if command.Name() == name {
			count++
		}
	}
	return count
}

// TestSSHFrontDoorReachable proves ssh is registered exactly once, answers
// --help through the real root and can print an argv without a runner or a
// store. No process is started: --print is the only run path used here.
func TestSSHFrontDoorReachable(t *testing.T) {
	if n := countRootVerbs("ssh"); n != 1 {
		t.Fatalf("ssh appears %d time(s) on the root; want exactly 1", n)
	}
	var stdout, stderr bytes.Buffer
	if code := Execute([]string{"ssh", "--help"}, &stdout, &stderr); code != ExitOK {
		t.Fatalf("ssh --help exit = %d; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "open an explicit ssh session") {
		t.Errorf("ssh --help lacks its short description: %q", stdout.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := Execute([]string{"ssh", "example.test", "--print"}, &stdout, &stderr); code != ExitOK {
		t.Fatalf("ssh --print exit = %d; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "ssh -o ConnectTimeout=10") || !strings.Contains(stdout.String(), "example.test") {
		t.Errorf("ssh --print did not print the argv: %q", stdout.String())
	}
}

// TestTunnelFrontDoorReachable proves the same three properties for tunnel.
func TestTunnelFrontDoorReachable(t *testing.T) {
	if n := countRootVerbs("tunnel"); n != 1 {
		t.Fatalf("tunnel appears %d time(s) on the root; want exactly 1", n)
	}
	var stdout, stderr bytes.Buffer
	if code := Execute([]string{"tunnel", "--help"}, &stdout, &stderr); code != ExitOK {
		t.Fatalf("tunnel --help exit = %d; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Forward a local port to a host") || !strings.Contains(stdout.String(), "-N -L <spec>") {
		t.Errorf("tunnel --help lacks its short description: %q", stdout.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := Execute([]string{"tunnel", "example.test", "--local", "15432:127.0.0.1:5432", "--print"}, &stdout, &stderr); code != ExitOK {
		t.Fatalf("tunnel --print exit = %d; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "-N -L 15432:127.0.0.1:5432") {
		t.Errorf("tunnel --print did not print the forward: %q", stdout.String())
	}
}

// destroyFrontDoorCard seeds a fake-provider card under a throwaway HOME so
// the production deps of NewDestroyVerb can read it. The DigitalOcean adapter
// returns canned facts: no AWS CLI, no network and no ~/.james is touched.
func destroyFrontDoorCard(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".james", "machines")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	card := model.Card{
		ID: "jms-1", Name: "front-door", Adapter: "digitalocean",
		Observed: model.ObservedFields{
			State: "active", Address: "198.51.100.10", Size: "s-1vcpu-1gb",
			Specs: "1 vCPU / 1 GiB", RunningBuild: "james-1.0.0", ProviderID: "do-1",
		},
	}
	writeCardFile(t, filepath.Join(dir, "jms-1.yaml"), card, "# front door\n")
}

// TestDestroyFrontDoorGate proves registration did not weaken the A9 gate:
// through the real root, a first step still prints a plan with zero writes,
// applying it without --reason is refused, and zero or several regions are
// refused before a plan exists. The fake adapter makes no live call.
func TestDestroyFrontDoorGate(t *testing.T) {
	destroyFrontDoorCard(t)
	const cardName = "machines/jms-1.yaml"
	base := []string{"destroy", cardName, "--account", "dev-profile", "--region", "test-region-1", "--how", "fake list droplets"}

	var stdout, stderr bytes.Buffer
	code := Execute(base, &stdout, &stderr)
	if code != ExitOK {
		t.Fatalf("destroy plan exit = %d; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	id := planIDFrom(t, stdout.String())
	if !strings.Contains(stdout.String(), "0 files written") {
		t.Errorf("plan step did not report zero writes: %q", stdout.String())
	}

	apply := append(append([]string(nil), base...), "--yes", "--plan", id)
	stdout.Reset()
	stderr.Reset()
	code = Execute(apply, &stdout, &stderr)
	if code != ExitFindings || !strings.Contains(stderr.String(), "a destroy must record why the machine was retired") {
		t.Errorf("apply without --reason: exit %d, stdout=%q stderr=%q; want a reason_required refusal", code, stdout.String(), stderr.String())
	}

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"no region", []string{"destroy", cardName, "--account", "dev-profile", "--how", "fake list droplets"}, "a destroy needs the one region the plan named"},
		{"two regions", []string{"destroy", cardName, "--account", "dev-profile", "--region", "test-region-1", "--region", "test-region-2", "--how", "fake list droplets"}, "a destroy targets exactly one region"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Execute(tc.args, &stdout, &stderr)
			if code != ExitFindings || !strings.Contains(stderr.String(), tc.want) {
				t.Errorf("exit %d, stdout=%q stderr=%q; want %q", code, stdout.String(), stderr.String(), tc.want)
			}
			if planIDPattern.MatchString(stdout.String()) {
				t.Errorf("a refused destroy printed a plan id: %q", stdout.String())
			}
		})
	}
}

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
