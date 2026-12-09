// File ssh_host_test.go: R63 / S21 §4 — the host position of an ssh command is
// an address a card observed, never the card reference the operator typed.
//
// Every case seeds a throwaway ~/.james store through HOME and drives the real
// cobra verb with injected writers and a fake runner: no case reads the
// owner's store, starts a process or contacts a host.

package cmd

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/ids"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

const (
	sshHostTestAddress = "1.2.3.4"
	sshHostTestID      = "aws-sweep-card-3"
	sshHostTestName    = "sweep card three"
	sshHostTestRegion  = "region-token-eu"
	sshHostTestAccount = "account-token-ops"
)

// seedSSHHostCard writes one card into a throwaway store, points HOME at it
// and returns the card, so the verb's resolver reads exactly this file.
func seedSSHHostCard(t *testing.T, address string) model.Card {
	t.Helper()
	card := model.Card{
		ID: sshHostTestID, Name: sshHostTestName, Adapter: "aws",
		Scope:    &model.Scope{Account: sshHostTestAccount, Region: sshHostTestRegion},
		Observed: model.ObservedFields{State: "running", Address: address},
	}
	store := newTestStore(t)
	writeCardFile(t, filepath.Join(store, ids.MachinesDir, sshHostTestID+".yaml"), card, "")
	return card
}

// sshPrintLine runs `ssh --print` with args plus the card reference and
// returns the one line it printed.
func sshPrintLine(t *testing.T, ref string, args ...string) string {
	t.Helper()
	full := append([]string{"--print"}, args...)
	full = append(full, ref)
	out, errOut, err := runSSH(t, nil, full...)
	if err != nil {
		t.Fatalf("ssh --print %s: %v (stderr %q)", ref, err, errOut)
	}
	line := strings.TrimSpace(out)
	if strings.Contains(line, "\n") {
		t.Fatalf("ssh --print %s printed more than one line: %q", ref, out)
	}
	return line
}

// sshTargetArgv is the target element of a rendered argv: the element before
// the remote command when there is one, otherwise the last element.
func sshTargetArgv(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	return argv[len(argv)-1]
}

// TestSSHCardRendersObservedAddressAsHost is R63.1: with an address observed,
// every rendering path this verb owns — the printed line, the printed line
// with a remote command, the JSON envelope and the argv a run hands the
// runner — puts that address in the host position.
func TestSSHCardRendersObservedAddressAsHost(t *testing.T) {
	seedSSHHostCard(t, sshHostTestAddress)

	t.Run("--print", func(t *testing.T) {
		line := sshPrintLine(t, sshHostTestID)
		if !strings.HasSuffix(line, " "+sshHostTestAddress) {
			t.Fatalf("--print host position = %q, want the observed address %s", line, sshHostTestAddress)
		}
	})

	t.Run("--print with a remote command", func(t *testing.T) {
		out, errOut, err := runSSH(t, nil, "--print", "--user", "ops", sshHostTestID, "uptime")
		if err != nil {
			t.Fatalf("ssh --print with command: %v (stderr %q)", err, errOut)
		}
		argv := strings.Fields(strings.TrimSpace(out))
		if got, want := sshTargetArgv(argv[:len(argv)-1]), "ops@"+sshHostTestAddress; got != want {
			t.Fatalf("--print target with command = %q, want %q", got, want)
		}
		if got := argv[len(argv)-1]; got != "uptime" {
			t.Fatalf("remote command = %q, want uptime", got)
		}
	})

	t.Run("--print --json", func(t *testing.T) {
		out, errOut, err := runSSH(t, nil, "--print", "--json", sshHostTestID)
		if err != nil {
			t.Fatalf("ssh --print --json: %v (stderr %q)", err, errOut)
		}
		var env struct {
			Argv []string `json:"argv"`
			Host string   `json:"host"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &env); err != nil {
			t.Fatalf("decode envelope %q: %v", out, err)
		}
		if env.Host != sshHostTestAddress {
			t.Fatalf("envelope host = %q, want the observed address %q", env.Host, sshHostTestAddress)
		}
		if got := sshTargetArgv(env.Argv); got != sshHostTestAddress {
			t.Fatalf("envelope argv target = %q, want %q", got, sshHostTestAddress)
		}
	})

	t.Run("run path", func(t *testing.T) {
		fake := &sshRecordingRunner{result: runner.Result{RC: 0}}
		if _, errOut, err := runSSH(t, fake, "--user", "ops", sshHostTestID); err != nil {
			t.Fatalf("ssh run: %v (stderr %q)", err, errOut)
		}
		if len(fake.calls) != 1 {
			t.Fatalf("runner calls = %d, want exactly 1", len(fake.calls))
		}
		if got, want := sshTargetArgv(fake.calls[0].Args), "ops@"+sshHostTestAddress; got != want {
			t.Fatalf("run argv target = %q, want %q", got, want)
		}
	})

	t.Run("changed host key names the address", func(t *testing.T) {
		fake := &sshRecordingRunner{result: runner.Result{
			RC: 255, Stderr: []byte("@@@@@@@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @@@@@@@\r\n"),
		}}
		_, _, err := runSSH(t, fake, sshHostTestID)
		refusal := sshRefusal(t, err, sshCodeHostKeyChanged)
		if !strings.Contains(refusal.Fix, "ssh-keygen -R "+sshHostTestAddress) {
			t.Fatalf("host-key fix = %q, want the observed address %s in it", refusal.Fix, sshHostTestAddress)
		}
	})

	t.Run("a literal host stays a literal host", func(t *testing.T) {
		line := sshPrintLine(t, "203.0.113.10")
		if !strings.HasSuffix(line, " 203.0.113.10") {
			t.Fatalf("literal host printed %q, want the host unchanged", line)
		}
	})
}

// TestSSHCardWithoutAddressRefuses is R63.2: a card that has observed no
// address is a refusal on both the print and the run path — non-zero, no
// command on stdout, no process — and the fix names the observation command.
func TestSSHCardWithoutAddressRefuses(t *testing.T) {
	seedSSHHostCard(t, "")

	t.Run("--print", func(t *testing.T) {
		out, errOut, err := runSSH(t, nil, "--print", sshHostTestID)
		refusal := sshRefusal(t, err, sshCodeNoAddress)
		if strings.Contains(out, "ssh ") || strings.TrimSpace(out) != "" {
			t.Fatalf("a refused print still printed a command: %q", out)
		}
		if code := ExitCode(err); code == ExitOK {
			t.Fatalf("exit code = %d, want non-zero", code)
		}
		if !strings.Contains(refusal.Fix, "james observe "+sshHostTestID+" address=") {
			t.Fatalf("fix = %q, want it to name james observe with the card id and address=value", refusal.Fix)
		}
		if strings.Contains(errOut+refusal.Fix, sshHostTestName) {
			t.Fatalf("refusal fell back to the card's display name: %q", errOut)
		}
	})

	t.Run("run path", func(t *testing.T) {
		fake := &sshRecordingRunner{result: runner.Result{RC: 0}}
		out, errOut, err := runSSH(t, fake, sshHostTestID, "uptime")
		sshRefusal(t, err, sshCodeNoAddress)
		if len(fake.calls) != 0 {
			t.Fatalf("runner calls = %d, want 0: a card with no address never starts ssh", len(fake.calls))
		}
		if strings.TrimSpace(out) != "" {
			t.Fatalf("a refused run wrote to stdout: %q", out)
		}
		if code := ExitCode(err); code == ExitOK {
			t.Fatalf("exit code = %d, want non-zero: %q", code, errOut)
		}
	})
}

// TestSSHHostPositionIsNeverTheCardReference is R63.3: every spelling the one
// card resolver accepts resolves to the observed address, and no rendering
// path carries the card id, file name, display name, scope region or scope
// account in the host position.
func TestSSHHostPositionIsNeverTheCardReference(t *testing.T) {
	seedSSHHostCard(t, sshHostTestAddress)

	spellings := []string{
		sshHostTestID,
		sshHostTestID + ".yaml",
		ids.MachinesDir + "/" + sshHostTestID + ".yaml",
		sshHostTestName,
	}
	for _, ref := range spellings {
		line := sshPrintLine(t, ref)
		if got := sshTargetArgv(strings.Fields(line)); got != sshHostTestAddress {
			t.Fatalf("%q rendered host %q, want the observed address %q", ref, got, sshHostTestAddress)
		}
	}

	jsonOut, _, err := runSSH(t, nil, "--print", "--json", sshHostTestID)
	if err != nil {
		t.Fatalf("ssh --print --json: %v", err)
	}
	fake := &sshRecordingRunner{result: runner.Result{
		RC: 255, Stderr: []byte("REMOTE HOST IDENTIFICATION HAS CHANGED\r\n"),
	}}
	_, _, runErr := runSSH(t, fake, sshHostTestID)
	keyRefusal := sshRefusal(t, runErr, sshCodeHostKeyChanged)
	runArgv := ""
	if len(fake.calls) == 1 {
		runArgv = strings.Join(append([]string{fake.calls[0].Program}, fake.calls[0].Args...), " ")
	}

	renderings := map[string]string{
		"printed line":      sshPrintLine(t, sshHostTestID),
		"printed with user": sshPrintLine(t, sshHostTestID, "--user", "ops"),
		"json envelope":     strings.TrimSpace(jsonOut),
		"run argv":          runArgv,
		"host-key refusal":  keyRefusal.Message + " " + keyRefusal.Fix,
	}
	fallbacks := []string{sshHostTestID, sshHostTestID + ".yaml", sshHostTestName, sshHostTestRegion, sshHostTestAccount}
	for path, rendered := range renderings {
		for _, bad := range fallbacks {
			if strings.Contains(rendered, bad) {
				t.Fatalf("%s fell back to %q: %s", path, bad, rendered)
			}
		}
		if !strings.Contains(rendered, sshHostTestAddress) {
			t.Fatalf("%s does not carry the observed address %s: %s", path, sshHostTestAddress, rendered)
		}
	}
}
