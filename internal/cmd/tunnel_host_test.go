// File tunnel_host_test.go: R63.3 / S21 §4 — the target position of a tunnel
// command is a card's observed address, never the card reference, the same rule
// ssh follows. Both verbs share one resolver, so the two paths cannot drift.

package cmd

import (
	"strings"
	"testing"
)

// TestTunnelRendersTheObservedAddressNotTheCardID is R63.3 for the tunnel path:
// a card reference is resolved to the address the card observed.
func TestTunnelRendersTheObservedAddressNotTheCardID(t *testing.T) {
	seedSSHHostCard(t, sshHostTestAddress)
	out, errOut, err := runTunnel(t, nil, "--print", "--local", "15432:127.0.0.1:5432", sshHostTestID)
	if err != nil {
		t.Fatalf("tunnel --print with a card reference: %v (stderr %q)", err, errOut)
	}
	line := strings.TrimSpace(out)
	if !strings.HasSuffix(line, " "+sshHostTestAddress) {
		t.Fatalf("tunnel printed %q, want the observed address %q in the host position", line, sshHostTestAddress)
	}
	if strings.Contains(line, sshHostTestID) {
		t.Fatalf("tunnel rendered the card id where a host belongs: %q", line)
	}
}

// TestTunnelKeepsALiteralHost is the other half of R63.3: a reference the store
// does not list is still a host, so `james tunnel 203.0.113.10` keeps working.
func TestTunnelKeepsALiteralHost(t *testing.T) {
	seedSSHHostCard(t, sshHostTestAddress)
	out, errOut, err := runTunnel(t, nil, "--print", "--local", "15432:127.0.0.1:5432", "203.0.113.10")
	if err != nil {
		t.Fatalf("tunnel --print with a literal host: %v (stderr %q)", err, errOut)
	}
	if line := strings.TrimSpace(out); !strings.HasSuffix(line, " 203.0.113.10") {
		t.Fatalf("tunnel printed %q, want the literal host unchanged", line)
	}
}

// TestTunnelRefusesACardWithNoAddress is R63.3's refusal arm: a card that has
// observed no address has no host, so the verb refuses instead of rendering the
// card id.
func TestTunnelRefusesACardWithNoAddress(t *testing.T) {
	seedSSHHostCard(t, "")
	out, _, err := runTunnel(t, nil, "--print", "--local", "15432:127.0.0.1:5432", sshHostTestID)
	if err == nil {
		t.Fatalf("tunnel --print on a card with no address succeeded, printing %q", out)
	}
	if strings.TrimSpace(out) != "" {
		t.Fatalf("a refused tunnel still printed a command: %q", out)
	}
	if !strings.Contains(err.Error(), "no address") {
		t.Fatalf("refusal = %v, want it to say the card has recorded no address", err)
	}
}
