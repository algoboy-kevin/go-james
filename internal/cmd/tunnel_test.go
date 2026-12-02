package cmd

import (
	"bytes"
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/algoboy-kevin/go-james/internal/runner"
)

// tunnelRecordingRunner is the local fake seam for the tunnel verb: it records
// every invocation and answers from fixed values. It never starts a process,
// so these tests cannot reach a real ssh, a real host or a bound port.
type tunnelRecordingRunner struct {
	calls  []runner.Invocation
	result runner.Result
	err    error
}

func (f *tunnelRecordingRunner) Run(_ context.Context, inv runner.Invocation) (runner.Result, error) {
	f.calls = append(f.calls, inv)
	return f.result, f.err
}

// runTunnel executes the tunnel verb the way a front door would: explicit
// args, injected writers, and reportError printing any refusal text once.
func runTunnel(t *testing.T, r runner.Runner, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := newTunnelVerbWith(r)
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(args)
	err = cmd.Execute()
	if err != nil {
		reportError(&errOut, err)
	}
	return out.String(), errOut.String(), err
}

// tunnelRefusal asserts err carries the shared refusal shape with wantCode.
func tunnelRefusal(t *testing.T, err error, wantCode string) *refusalError {
	t.Helper()
	if err == nil {
		t.Fatalf("want a %q refusal, got nil", wantCode)
	}
	var refusal *refusalError
	if !errors.As(err, &refusal) {
		t.Fatalf("want a *refusalError, got %T: %v", err, err)
	}
	if refusal.Code != wantCode {
		t.Fatalf("refusal code = %q, want %q (message %q)", refusal.Code, wantCode, refusal.Message)
	}
	if refusal.Message == "" {
		t.Fatal("refusal message is empty")
	}
	return refusal
}

// countTunnelArg counts exact occurrences of want in args.
func countTunnelArg(args []string, want string) int {
	n := 0
	for _, arg := range args {
		if arg == want {
			n++
		}
	}
	return n
}

// TestNewTunnelVerbPrintWithoutRunner proves --print is the non-interactive
// front door: NewTunnelVerb() carries no runner, and the exact argv still
// prints with nothing spawned.
func TestNewTunnelVerbPrintWithoutRunner(t *testing.T) {
	var out, errOut bytes.Buffer
	cmd := NewTunnelVerb()
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{
		"--print",
		"--local", "15432:127.0.0.1:5432",
		"--user", "ops",
		"--key", "/home/tester/.ssh/id_ed25519",
		"203.0.113.10",
	})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("tunnel --print without a runner: %v (stderr %q)", err, errOut.String())
	}
	want := "ssh -o ConnectTimeout=10 -o BatchMode=yes -o StrictHostKeyChecking=accept-new " +
		"-N -L 15432:127.0.0.1:5432 -p 22 -i /home/tester/.ssh/id_ed25519 ops@203.0.113.10\n"
	if got := out.String(); got != want {
		t.Fatalf("--print argv =\n  %q\nwant\n  %q", got, want)
	}
	if errOut.String() != "" {
		t.Fatalf("--print wrote to stderr: %q", errOut.String())
	}
}

// TestNewTunnelVerbRunsExactArgv proves the run path hands the runner the
// design T8 argv exactly once: fixed program literal, -N, exactly one -L whose
// spec is one element, then -p/-i/target, with no remote command and no shell.
func TestNewTunnelVerbRunsExactArgv(t *testing.T) {
	keyPath, fake := fixtureKeyFile(t), &tunnelRecordingRunner{result: runner.Result{RC: 0, Stdout: []byte("forwarding\n")}}
	out, errOut, err := runTunnel(t, fake,
		"--local", "15432:127.0.0.1:5432",
		"--user", "ops",
		"--port", "2200",
		"--key", keyPath,
		"203.0.113.10",
	)
	if err != nil {
		t.Fatalf("tunnel run: %v (stderr %q)", err, errOut)
	}
	if out != "forwarding\n" {
		t.Fatalf("stdout = %q, want the child's own output", out)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("runner calls = %d, want exactly 1", len(fake.calls))
	}
	inv := fake.calls[0]
	if inv.Program != "ssh" {
		t.Fatalf("Program = %q, want the fixed literal \"ssh\"", inv.Program)
	}
	wantArgs := []string{
		"-o", "ConnectTimeout=10",
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=accept-new",
		"-N",
		"-L", "15432:127.0.0.1:5432",
		"-p", "2200",
		"-i", keyPath,
		"ops@203.0.113.10",
	}
	if !reflect.DeepEqual(inv.Args, wantArgs) {
		t.Fatalf("inv.Args =\n  %#v\nwant\n  %#v", inv.Args, wantArgs)
	}
	if got := countTunnelArg(inv.Args, "-L"); got != 1 {
		t.Fatalf("-L occurs %d times, want exactly 1: %#v", got, inv.Args)
	}
	if got := countTunnelArg(inv.Args, "-N"); got != 1 {
		t.Fatalf("-N occurs %d times, want exactly 1: %#v", got, inv.Args)
	}
	// The tunnel is not a shell: no shell program, no -c, and the only element
	// after the target would be a remote command, which this argv has none of.
	if inv.Args[len(inv.Args)-1] != "ops@203.0.113.10" {
		t.Fatalf("last argv element = %q, want the target (no remote command)", inv.Args[len(inv.Args)-1])
	}
	for _, arg := range inv.Args {
		if arg == "sh" || arg == "bash" || arg == "-c" {
			t.Fatalf("argv contains a shell: %#v", inv.Args)
		}
	}
	if inv.Stdin != nil {
		t.Fatalf("Stdin = %#v, want nil (the runner supplies /dev/null)", inv.Stdin)
	}
	if inv.Timeout != 60*time.Second {
		t.Fatalf("Timeout = %s, want the 60s default", inv.Timeout)
	}
}

// TestNewTunnelVerbRemoteOverride proves the documented --remote mapping: with
// --remote the --local value is the listen side alone and composes into one
// spec, and a --local that already carries a target is refused rather than
// silently overridden.
func TestNewTunnelVerbRemoteOverride(t *testing.T) {
	fake := &tunnelRecordingRunner{result: runner.Result{RC: 0}}
	if _, _, err := runTunnel(t, fake,
		"--local", "127.0.0.1:15432",
		"--remote", "db.internal:5432",
		"203.0.113.10",
	); err != nil {
		t.Fatalf("tunnel --remote: %v", err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("runner calls = %d, want 1", len(fake.calls))
	}
	want := []string{
		"-o", "ConnectTimeout=10", "-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=accept-new",
		"-N", "-L", "127.0.0.1:15432:db.internal:5432", "-p", "22", "203.0.113.10",
	}
	if got := fake.calls[0].Args; !reflect.DeepEqual(got, want) {
		t.Fatalf("--remote argv = %#v, want %#v", got, want)
	}

	t.Run("a full --local and --remote refuse", func(t *testing.T) {
		fake := &tunnelRecordingRunner{result: runner.Result{RC: 0}}
		_, _, err := runTunnel(t, fake, "--local", "15432:db:5432", "--remote", "db:5432", "203.0.113.10")
		tunnelRefusal(t, err, tunnelCodeInvalidSpec)
		if len(fake.calls) != 0 {
			t.Fatalf("runner calls = %d, want 0: a refused spec never runs", len(fake.calls))
		}
	})
}

// TestNewTunnelVerbNoSecretInArgv proves R29.3: a key pointer is a path or a key
// NAME, never key material, and a secret-shaped value never reaches argv or an
// error. A provider key name stays out of argv entirely (sshrun.py:102-104).
func TestNewTunnelVerbNoSecretInArgv(t *testing.T) {
	const secret = "«redacted:sk-…»"

	t.Run("secret-shaped key name stays out of argv", func(t *testing.T) {
		fake := &tunnelRecordingRunner{result: runner.Result{RC: 0}}
		out, errOut, err := runTunnel(t, fake,
			"--local", "15432:127.0.0.1:5432",
			"--key", secret,
			"203.0.113.10",
		)
		if err != nil {
			t.Fatalf("tunnel run: %v", err)
		}
		if len(fake.calls) != 1 {
			t.Fatalf("runner calls = %d, want 1", len(fake.calls))
		}
		inv := fake.calls[0]
		for _, arg := range append([]string{inv.Program}, inv.Args...) {
			if strings.Contains(arg, secret) {
				t.Fatalf("argv leaks the secret: %q", arg)
			}
		}
		for _, arg := range inv.Args {
			if arg == "-i" {
				t.Fatalf("argv has -i for a key NAME: %#v", inv.Args)
			}
		}
		if strings.Contains(out+errOut, secret) {
			t.Fatalf("output leaks the secret: stdout %q stderr %q", out, errOut)
		}
	})

	t.Run("key contents are refused and not echoed", func(t *testing.T) {
		// Assembled at run time on purpose: this test must never carry a
		// private-key literal in the source tree, not even a fake one.
		dasher := strings.Repeat("-", 5)
		begin := dasher + "BEGIN " + "OPENSSH PRIVATE KEY" + dasher
		end := dasher + "END " + "OPENSSH PRIVATE KEY" + dasher
		body := "b3BlbnNzaC1rZXktdjEAAAAA"
		pem := strings.Join([]string{begin, body, end}, "\n")

		fake := &tunnelRecordingRunner{result: runner.Result{RC: 0}}
		_, errOut, err := runTunnel(t, fake, "--local", "15432:127.0.0.1:5432", "--key", pem, "203.0.113.10")
		tunnelRefusal(t, err, tunnelCodeInvalidTarget)
		if len(fake.calls) != 0 {
			t.Fatalf("runner calls = %d, want 0: a refused argv never runs", len(fake.calls))
		}
		if strings.Contains(errOut, body) || strings.Contains(errOut, "PRIVATE KEY") {
			t.Fatalf("refusal echoes key contents: %q", errOut)
		}
	})

	t.Run("key path appears once and never in a denial", func(t *testing.T) {
		keyPath := fixtureKeyFile(t)
		fake := &tunnelRecordingRunner{result: runner.Result{
			RC: 255, Stderr: []byte("Permission denied (publickey).\n"),
		}}
		_, errOut, err := runTunnel(t, fake, "--local", "15432:127.0.0.1:5432", "--key", keyPath, "203.0.113.10")
		tunnelRefusal(t, err, sshCodePermissionDenied)
		if got := countTunnelArg(fake.calls[0].Args, keyPath); got != 1 {
			t.Fatalf("key path occurs %d times in argv, want 1: %#v", got, fake.calls[0].Args)
		}
		if strings.Contains(errOut, keyPath) {
			t.Fatalf("denial echoes the key path: %q", errOut)
		}
	})
}

// TestNewTunnelVerbRefusals covers the refusal surface: a missing --local is a
// usage refusal before any argv exists, a nil runner and a runner error are
// stable codes naming only ssh, and non-zero exits map to the ssh denial codes
// without touching a store.
func TestNewTunnelVerbRefusals(t *testing.T) {
	t.Run("missing --local refuses before the runner", func(t *testing.T) {
		fake := &tunnelRecordingRunner{result: runner.Result{RC: 0}}
		_, _, err := runTunnel(t, fake, "203.0.113.10")
		tunnelRefusal(t, err, sshCodeUsage)
		if len(fake.calls) != 0 {
			t.Fatalf("runner calls = %d, want 0: no --local means no argv", len(fake.calls))
		}
	})

	t.Run("nil runner refuses without running", func(t *testing.T) {
		_, errOut, err := runTunnel(t, nil, "--local", "15432:127.0.0.1:5432", "203.0.113.10")
		refusal := tunnelRefusal(t, err, sshCodeRunnerUnavailable)
		if strings.Contains(errOut, "203.0.113.10") {
			t.Fatalf("refusal echoes the target: %q", errOut)
		}
		if refusal.Fix == "" {
			t.Fatal("refusal has no fix line")
		}
		if code := ExitCode(err); code != ExitFindings {
			t.Fatalf("exit code = %d, want %d", code, ExitFindings)
		}
	})

	t.Run("runner error names only the fixed program", func(t *testing.T) {
		fake := &tunnelRecordingRunner{err: errors.New("runner: cannot execute ssh: fork/exec /secret/path: denied")}
		_, errOut, err := runTunnel(t, fake, "--local", "15432:127.0.0.1:5432", "203.0.113.10")
		tunnelRefusal(t, err, sshCodeExecFailed)
		if strings.Contains(errOut, "/secret/path") {
			t.Fatalf("refusal echoes the runner error: %q", errOut)
		}
		if !strings.Contains(errOut, "ssh") {
			t.Fatalf("refusal does not name the program: %q", errOut)
		}
	})

	t.Run("permission denied is a stable refusal", func(t *testing.T) {
		fake := &tunnelRecordingRunner{result: runner.Result{
			RC: 255, Stderr: []byte("ops@203.0.113.10: Permission denied (publickey).\n"),
		}}
		_, errOut, err := runTunnel(t, fake, "--local", "15432:127.0.0.1:5432", "--user", "ops", "203.0.113.10")
		refusal := tunnelRefusal(t, err, sshCodePermissionDenied)
		if !strings.Contains(refusal.Message, "Permission denied") {
			t.Fatalf("message = %q, want the sanitized stderr", refusal.Message)
		}
		if strings.ContainsAny(refusal.Message, "\n\r") {
			t.Fatalf("message is not one line: %q", refusal.Message)
		}
		if !strings.Contains(errOut, "fix: ") {
			t.Fatalf("text surface has no fix line: %q", errOut)
		}
	})

	t.Run("changed host key refuses with the ssh-keygen fix", func(t *testing.T) {
		fake := &tunnelRecordingRunner{result: runner.Result{
			RC: 255, Stderr: []byte("@@@@@@@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @@@@@@@\r\n"),
		}}
		_, _, err := runTunnel(t, fake, "--local", "15432:127.0.0.1:5432", "203.0.113.10")
		refusal := tunnelRefusal(t, err, sshCodeHostKeyChanged)
		if !strings.Contains(refusal.Fix, "ssh-keygen -R 203.0.113.10") {
			t.Fatalf("fix = %q, want the ssh-keygen -R command", refusal.Fix)
		}
	})

	t.Run("generic non-zero exit reports rc and stderr", func(t *testing.T) {
		fake := &tunnelRecordingRunner{result: runner.Result{
			RC: 255, Stderr: []byte("Error: remote port forwarding failed for listen port 15432\n"),
		}}
		_, _, err := runTunnel(t, fake, "--local", "15432:127.0.0.1:5432", "203.0.113.10")
		refusal := tunnelRefusal(t, err, sshCodeFailed)
		if !strings.Contains(refusal.Message, "rc 255") {
			t.Fatalf("message = %q, want the exit code", refusal.Message)
		}
		if !strings.Contains(refusal.Message, "remote port forwarding failed") {
			t.Fatalf("message = %q, want the sanitized stderr", refusal.Message)
		}
	})

	t.Run("a malformed spec is refused before the runner", func(t *testing.T) {
		for _, spec := range []string{
			"15432",                  // no target
			"15432:db:99999",         // port out of range
			"-L 0:db:5432",           // option-shaped
			"15432:db:5432 -oProxy",  // second assignment
			"15432:db:5432\n-oX=yes", // newline
		} {
			fake := &tunnelRecordingRunner{result: runner.Result{RC: 0}}
			_, _, err := runTunnel(t, fake, "--local", spec, "203.0.113.10")
			tunnelRefusal(t, err, tunnelCodeInvalidSpec)
			if len(fake.calls) != 0 {
				t.Fatalf("spec %q: runner calls = %d, want 0", spec, len(fake.calls))
			}
		}
	})

	t.Run("a second positional is a remote command and is refused", func(t *testing.T) {
		fake := &tunnelRecordingRunner{result: runner.Result{RC: 0}}
		_, _, err := runTunnel(t, fake, "--local", "15432:127.0.0.1:5432", "203.0.113.10", "uptime")
		tunnelRefusal(t, err, sshCodeUsage)
		if len(fake.calls) != 0 {
			t.Fatalf("runner calls = %d, want 0", len(fake.calls))
		}
	})
}

// TestTunnelKeyPointerTildeExpandsAtArgv proves the tunnel verb expands a
// `~/…` pointer at argv-build time exactly as the ssh verb does (one resolver,
// one rule): ssh receives the absolute path, and the card keeps its portable
// spelling. HOME is a temp directory, never the owner's.
func TestTunnelKeyPointerTildeExpandsAtArgv(t *testing.T) {
	home, pointer := fixtureHomeWithKey(t)
	t.Setenv("HOME", home)
	expanded := home + strings.TrimPrefix(pointer, "~")

	fake := &tunnelRecordingRunner{result: runner.Result{RC: 0}}
	if _, errOut, err := runTunnel(t, fake,
		"--local", "15432:127.0.0.1:5432",
		"--key", pointer,
		"203.0.113.10",
	); err != nil {
		t.Fatalf("tunnel run with a tilde pointer: %v (stderr %q)", err, errOut)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("runner calls = %d, want 1", len(fake.calls))
	}
	argv := append([]string{fake.calls[0].Program}, fake.calls[0].Args...)
	t.Logf("observed tunnel argv: %s", strings.Join(argv, " "))
	if got := countTunnelArg(argv, expanded); got != 1 {
		t.Fatalf("expanded path %q appears %d times in argv, want 1: %#v", expanded, got, argv)
	}
	for _, arg := range argv {
		if strings.Contains(arg, "~") {
			t.Fatalf("argv carries an unexpanded tilde: %q in %#v", arg, argv)
		}
	}
}

// TestTunnelKeyPointerMissingRefusesBeforeRunner proves the tunnel verb refuses
// a pointer file that is not there with the same stable code as ssh, before
// the runner is called, and never echoes the path.
func TestTunnelKeyPointerMissingRefusesBeforeRunner(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	pointer := "~/.ssh/absent.pem"

	fake := &tunnelRecordingRunner{result: runner.Result{RC: 0}}
	_, errOut, err := runTunnel(t, fake, "--local", "15432:127.0.0.1:5432", "--key", pointer, "203.0.113.10")
	tunnelRefusal(t, err, sshCodeKeyPointerMissing)
	if len(fake.calls) != 0 {
		t.Fatalf("runner calls = %d, want 0: a missing pointer never starts ssh", len(fake.calls))
	}
	if strings.Contains(errOut, pointer) {
		t.Fatalf("refusal echoes the pointer: %q", errOut)
	}
}

// fixtureKeyFile writes a throwaway file that stands in for a private key and
// returns its absolute path. The ssh and tunnel verbs check that a file pointer
// exists before running, so both tests need a real file; nothing reads it as
// key material and the fake runner never starts a process.
func fixtureKeyFile(t *testing.T) string {
	t.Helper()
	path := t.TempDir() + string(os.PathSeparator) + "jms-64-key.pem"
	if err := os.WriteFile(path, []byte("not key material: a fixture\n"), 0o600); err != nil {
		t.Fatalf("write fixture key: %v", err)
	}
	return path
}

// fixtureHomeWithKey is fixtureKeyFile's home-relative sibling: it returns a
// temp home containing one key file and the `~/…` pointer a card would store
// for it, so the tests exercise exactly the form the owner's inventory uses.
func fixtureHomeWithKey(t *testing.T) (home, pointer string) {
	t.Helper()
	home = t.TempDir()
	if err := os.WriteFile(home+string(os.PathSeparator)+"key.pem", []byte("not key material: a fixture\n"), 0o600); err != nil {
		t.Fatalf("write fixture key: %v", err)
	}
	return home, "~/key.pem"
}

// TestNewTunnelVerbTextOnly proves the verb is text-only: it declares no
// --json flag, and its source emits no output.Field payload, so
// TestContractFieldsMatchSource has nothing new to register. The JSON envelope
// for this verb is JMS-48's card, not this one.
func TestNewTunnelVerbTextOnly(t *testing.T) {
	cmd := NewTunnelVerb()
	if flag := cmd.Flags().Lookup("json"); flag != nil {
		t.Fatalf("tunnel declares --json; this verb is text-only until JMS-48")
	}
	src, err := os.ReadFile("tunnel.go")
	if err != nil {
		t.Fatalf("read tunnel.go: %v", err)
	}
	if strings.Contains(string(src), "output.Field") {
		t.Fatal("tunnel.go emits an output.Field payload; that is JMS-48's contract")
	}
	if strings.Contains(string(src), `"json"`) {
		t.Fatal("tunnel.go references a json flag or payload")
	}
}
