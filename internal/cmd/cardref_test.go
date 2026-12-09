package cmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// R49 / S14 §2: a card reference resolves against the store root, so set and
// observe work from any working directory, a miss names the reference and the
// directory searched, and a reference that leaves machines/ is refused before
// any write. Every case below drives the real verb with the real store sink.

// runObserveStore runs one observe argv through a cobra root carrying the real
// file sink, with the shared exit-code mapping.
func runObserveStore(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	var out, errOut bytes.Buffer
	root := &cobra.Command{Use: "james", SilenceErrors: true, SilenceUsage: true}
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetIn(strings.NewReader(""))
	root.AddCommand(NewObserveVerb(NewFileObserveSink()))
	root.SetArgs(append([]string{observeName}, args...))
	if err := root.Execute(); err != nil {
		code = reportError(&errOut, err)
	}
	return out.String(), errOut.String(), code
}

// fixtureStoreDir is the machines/ directory newFixture's HOME points at.
func fixtureStoreDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(os.Getenv("HOME"), ".james", "machines")
}

// TestR49SetWritesFromOutsideTheStore is R49.1: the same argv the owner runs
// from the store directory also writes when the shell stands anywhere else.
func TestR49SetWritesFromOutsideTheStore(t *testing.T) {
	path, _ := newFixture(t)
	outside := t.TempDir()
	t.Chdir(outside)

	stdout, stderr, code := runSet(t, "machines/jms-1.yaml", "storage_gb=10")
	if code != ExitOK || stderr != "" {
		t.Fatalf("exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "set: machines/jms-1.yaml storage_gb=10") {
		t.Errorf("stdout=%q, want the reference as typed", stdout)
	}
	card, _ := decodeCard(t, path)
	if card.Declared.StorageGB != 10 {
		t.Errorf("storage_gb=%d, want 10 written into %s", card.Declared.StorageGB, path)
	}
	// The write landed in the store, never beside the shell.
	if _, err := os.Stat(filepath.Join(outside, "machines")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the write created a store beside the shell: %v", err)
	}
}

// TestR49ObserveWritesFromOutsideTheStore is R49.2: observe records the
// observation through the real sink with the shell outside the store.
func TestR49ObserveWritesFromOutsideTheStore(t *testing.T) {
	path, _ := newFixture(t)
	t.Chdir(t.TempDir())

	stdout, stderr, code := runObserveStore(t, "machines/jms-1.yaml", "state=active",
		"--how", "aws ec2 describe-instances --instance-ids i-1")
	if code != ExitOK || stderr != "" {
		t.Fatalf("exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "observe: machines/jms-1.yaml state=active") {
		t.Errorf("stdout=%q, want the reference as typed", stdout)
	}
	card, _ := decodeCard(t, path)
	if card.Observed.State != "active" {
		t.Errorf("observed.state=%q, want active written into %s", card.Observed.State, path)
	}
}

// TestR49MissNamesTheReferenceAndTheStoreRoot is R49.3: a reference that
// resolves to no card is refused naming the reference exactly as typed and the
// directory that was searched - never a bare lstat path.
func TestR49MissNamesTheReferenceAndTheStoreRoot(t *testing.T) {
	newFixture(t)
	dir := fixtureStoreDir(t)
	t.Chdir(t.TempDir())

	const ref = "machines/aws-not-here.yaml"
	cases := []struct {
		verb string
		run  func(*testing.T, ...string) (string, string, int)
		args []string
	}{
		{"set", runSet, []string{ref, "storage_gb=10"}},
		{"observe", runObserveStore, []string{ref, "state=active", "--how", "aws ec2 describe-instances"}},
	}
	for _, tc := range cases {
		t.Run(tc.verb, func(t *testing.T) {
			stdout, stderr, code := tc.run(t, tc.args...)
			if code != ExitFindings {
				t.Fatalf("exit=%d, want %d; stdout=%q stderr=%q", code, ExitFindings, stdout, stderr)
			}
			message := stdout + stderr
			if !strings.Contains(message, `"`+ref+`"`) {
				t.Errorf("refusal %q does not name %q as typed", message, ref)
			}
			if !strings.Contains(message, dir) {
				t.Errorf("refusal %q does not name the store root searched (%s)", message, dir)
			}
			if strings.Contains(message, "lstat") {
				t.Errorf("refusal %q leaks a bare lstat path", message)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
				t.Errorf("refused %s left %d entries in %s (err=%v), want 1", tc.verb, len(entries), dir, err)
			}
		})
	}
}

// TestR49RefusesReferencesThatLeaveTheStore is R49.4: an absolute path and a
// `..` segment are refused before any write, and the file they name is left
// byte-identical, so the fix never widens what a write verb may touch.
func TestR49RefusesReferencesThatLeaveTheStore(t *testing.T) {
	cardPath, original := newFixture(t)
	dir := fixtureStoreDir(t)
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "outside.yaml")
	if err := os.WriteFile(outside, original, 0o600); err != nil {
		t.Fatalf("write outside card: %v", err)
	}
	t.Chdir(t.TempDir())

	for _, ref := range []string{outside, "../outside.yaml", "machines/../../outside.yaml"} {
		t.Run("set_"+ref, func(t *testing.T) {
			stdout, stderr, code := runSet(t, ref, "storage_gb=10")
			if code != ExitFindings {
				t.Fatalf("exit=%d, want %d; stdout=%q stderr=%q", code, ExitFindings, stdout, stderr)
			}
			message := stdout + stderr
			if !strings.Contains(message, ref) || !strings.Contains(message, dir) {
				t.Errorf("refusal %q must name %q and the store root %s", message, ref, dir)
			}
			if strings.Contains(message, "lstat") {
				t.Errorf("refusal %q leaks a bare lstat path", message)
			}
			if got, err := os.ReadFile(outside); err != nil || !bytes.Equal(got, original) {
				t.Errorf("a refused write changed %s: err=%v equal=%v", outside, err, bytes.Equal(got, original))
			}
			if got, err := os.ReadFile(cardPath); err != nil || !bytes.Equal(got, original) {
				t.Errorf("a refused write changed the store card: err=%v equal=%v", err, bytes.Equal(got, original))
			}
		})
	}

	for _, ref := range []string{outside, "../outside.yaml"} {
		t.Run("observe_"+ref, func(t *testing.T) {
			stdout, stderr, code := runObserveStore(t, ref, "state=active",
				"--how", "aws ec2 describe-instances")
			if code != ExitFindings {
				t.Fatalf("exit=%d, want %d; stdout=%q stderr=%q", code, ExitFindings, stdout, stderr)
			}
			message := stdout + stderr
			if !strings.Contains(message, ref) || !strings.Contains(message, dir) {
				t.Errorf("refusal %q must name %q and the store root %s", message, ref, dir)
			}
			if got, err := os.ReadFile(outside); err != nil || !bytes.Equal(got, original) {
				t.Errorf("a refused observation changed %s: err=%v equal=%v", outside, err, bytes.Equal(got, original))
			}
		})
	}
}
