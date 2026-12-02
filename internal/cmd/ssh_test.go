package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

// sshRecordingRunner is the local fake seam: it records every invocation and
// answers from fixed values. It never starts a process, so these tests cannot
// reach a real ssh or a live host.
type sshRecordingRunner struct {
	calls  []runner.Invocation
	result runner.Result
	err    error
}

func (f *sshRecordingRunner) Run(_ context.Context, inv runner.Invocation) (runner.Result, error) {
	f.calls = append(f.calls, inv)
	return f.result, f.err
}

// runSSH executes the ssh verb the way the front door does: explicit args,
// injected writers, and reportError printing any refusal text exactly once.
func runSSH(t *testing.T, r runner.Runner, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := newSSHVerbWith(r)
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

// sshRefusal asserts err carries the shared refusal shape with code wantCode.
func sshRefusal(t *testing.T, err error, wantCode string) *refusalError {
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

// TestNewSSHVerbPrintWithoutRunner proves --print is the non-interactive front
// door: NewSSHVerb() carries no runner, and the exact argv still prints with
// nothing spawned and no store read.
func TestNewSSHVerbPrintWithoutRunner(t *testing.T) {
	var out, errOut bytes.Buffer
	cmd := NewSSHVerb()
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{
		"--print",
		"--user", "ops",
		"--port", "2222",
		"--key", "/home/tester/.ssh/id_ed25519",
		"203.0.113.10",
		"echo hi",
	})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("ssh --print without a runner: %v (stderr %q)", err, errOut.String())
	}
	want := "ssh -o ConnectTimeout=10 -o BatchMode=yes -o StrictHostKeyChecking=accept-new " +
		"-p 2222 -i /home/tester/.ssh/id_ed25519 ops@203.0.113.10 'echo hi'\n"
	if got := out.String(); got != want {
		t.Fatalf("--print argv =\n  %q\nwant\n  %q", got, want)
	}
	if errOut.String() != "" {
		t.Fatalf("--print wrote to stderr: %q", errOut.String())
	}
	if strings.Contains(out.String(), "-t") {
		t.Fatal("--print added -t; a TTY must be explicit")
	}
}

// TestNewSSHVerbRunsExactArgv proves the run path hands the runner the design
// T7 argv exactly once, with the fixed program literal, one command element,
// no stdin and the 60s default timeout.
func TestNewSSHVerbRunsExactArgv(t *testing.T) {
	fake := &sshRecordingRunner{result: runner.Result{RC: 0, Stdout: []byte("ok\n")}}
	out, errOut, err := runSSH(t, fake,
		"--user", "ops",
		"--port", "2200",
		"--key", "/home/tester/.ssh/id_ed25519",
		"203.0.113.10",
		"uptime | tr -d '\\n'",
	)
	if err != nil {
		t.Fatalf("ssh run: %v (stderr %q)", err, errOut)
	}
	if got := out; got != "ok\n" {
		t.Fatalf("stdout = %q, want the child's own output", got)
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
		"-p", "2200",
		"-i", "/home/tester/.ssh/id_ed25519",
		"ops@203.0.113.10",
		"uptime | tr -d '\\n'",
	}
	if !reflect.DeepEqual(inv.Args, wantArgs) {
		t.Fatalf("inv.Args =\n  %#v\nwant\n  %#v", inv.Args, wantArgs)
	}
	// The displayed argv is the program plus exactly these args.
	if got, want := append([]string{inv.Program}, inv.Args...), sshArgv(sshOptions{
		Host: "203.0.113.10", User: "ops", Port: 2200,
		KeyPointer: "/home/tester/.ssh/id_ed25519", KeyIsFile: true,
		Command: "uptime | tr -d '\\n'", HasCommand: true,
	}); !reflect.DeepEqual(got, want) {
		t.Fatalf("program+args = %#v, want %#v", got, want)
	}
	if inv.Stdin != nil {
		t.Fatalf("Stdin = %#v, want nil (the runner supplies /dev/null)", inv.Stdin)
	}
	if inv.Timeout != 60*time.Second || sshDefaultTimeout != 60*time.Second {
		t.Fatalf("Timeout = %s, want the 60s default", inv.Timeout)
	}
}

// TestNewSSHVerbTTYIsExplicit proves -t appears only on request, in the design's
// position (after the -o options, before -p).
func TestNewSSHVerbTTYIsExplicit(t *testing.T) {
	fake := &sshRecordingRunner{result: runner.Result{RC: 0}}
	if _, _, err := runSSH(t, fake, "-t", "203.0.113.10", "tmux ls"); err != nil {
		t.Fatalf("ssh -t: %v", err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("runner calls = %d, want 1", len(fake.calls))
	}
	want := []string{
		"-o", "ConnectTimeout=10", "-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=accept-new",
		"-t", "-p", "22", "203.0.113.10", "tmux ls",
	}
	if got := fake.calls[0].Args; !reflect.DeepEqual(got, want) {
		t.Fatalf("-t argv = %#v, want %#v", got, want)
	}
}

// TestNewSSHVerbNoSecretInArgv proves R29.3: a key pointer is a path or a key
// NAME, never key material, and a secret-shaped value never reaches argv or an
// error. A provider key name is resolved by ssh itself, so no -i is passed at
// all (the authoritative plugin's rule, sshrun.py:103-104).
func TestNewSSHVerbNoSecretInArgv(t *testing.T) {
	const secret = "«redacted:sk-…»"

	t.Run("secret-shaped key name stays out of argv", func(t *testing.T) {
		fake := &sshRecordingRunner{result: runner.Result{RC: 0}}
		out, errOut, err := runSSH(t, fake, "--key", secret, "--user", "ops", "203.0.113.10", "uptime")
		if err != nil {
			t.Fatalf("ssh run: %v", err)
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

		fake := &sshRecordingRunner{result: runner.Result{RC: 0}}
		_, errOut, err := runSSH(t, fake, "--key", pem, "203.0.113.10", "uptime")
		sshRefusal(t, err, sshCodeInvalidTarget)
		if len(fake.calls) != 0 {
			t.Fatalf("runner calls = %d, want 0: a refused argv never runs", len(fake.calls))
		}
		if strings.Contains(errOut, body) || strings.Contains(errOut, "PRIVATE KEY") {
			t.Fatalf("refusal echoes key contents: %q", errOut)
		}
	})

	t.Run("key path appears once and never in a denial", func(t *testing.T) {
		const keyPath = "/home/tester/.ssh/id_ed25519"
		fake := &sshRecordingRunner{result: runner.Result{
			RC: 255, Stderr: []byte("Permission denied (publickey).\n"),
		}}
		_, errOut, err := runSSH(t, fake, "--key", keyPath, "203.0.113.10", "uptime")
		sshRefusal(t, err, sshCodePermissionDenied)
		if got := countArg(fake.calls[0].Args, keyPath); got != 1 {
			t.Fatalf("key path occurs %d times in argv, want 1: %#v", got, fake.calls[0].Args)
		}
		if strings.Contains(errOut, keyPath) {
			t.Fatalf("denial echoes the key path: %q", errOut)
		}
	})
}

// countArg counts exact occurrences of want in args.
func countArg(args []string, want string) int {
	n := 0
	for _, arg := range args {
		if arg == want {
			n++
		}
	}
	return n
}

// TestNewSSHVerbDenialIsRefusal covers the four run-path refusals: no runner,
// a runner error, a denied login, a generic non-zero exit and a changed host
// key. Each is a stable refusal with no panic and no store write.
func TestNewSSHVerbDenialIsRefusal(t *testing.T) {
	t.Run("nil runner refuses without running", func(t *testing.T) {
		_, errOut, err := runSSH(t, nil, "203.0.113.10", "uptime")
		refusal := sshRefusal(t, err, sshCodeRunnerUnavailable)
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
		fake := &sshRecordingRunner{err: errors.New("runner: cannot execute ssh: fork/exec /secret/path: denied")}
		_, errOut, err := runSSH(t, fake, "203.0.113.10", "uptime")
		sshRefusal(t, err, sshCodeExecFailed)
		if strings.Contains(errOut, "/secret/path") {
			t.Fatalf("refusal echoes the runner error: %q", errOut)
		}
		if !strings.Contains(errOut, "ssh") {
			t.Fatalf("refusal does not name the program: %q", errOut)
		}
	})

	t.Run("permission denied is a stable refusal", func(t *testing.T) {
		fake := &sshRecordingRunner{result: runner.Result{
			RC: 255, Stderr: []byte("ops@203.0.113.10: Permission denied (publickey).\n"),
		}}
		_, errOut, err := runSSH(t, fake, "--user", "ops", "203.0.113.10", "uptime")
		refusal := sshRefusal(t, err, sshCodePermissionDenied)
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

	t.Run("generic non-zero exit reports rc and stderr", func(t *testing.T) {
		fake := &sshRecordingRunner{result: runner.Result{
			RC: 255, Stderr: []byte("kex_exchange_identification: Connection closed by remote host\n"),
		}}
		_, _, err := runSSH(t, fake, "203.0.113.10", "uptime")
		refusal := sshRefusal(t, err, sshCodeFailed)
		if !strings.Contains(refusal.Message, "rc 255") {
			t.Fatalf("message = %q, want the exit code", refusal.Message)
		}
		if !strings.Contains(refusal.Message, "kex_exchange_identification") {
			t.Fatalf("message = %q, want the sanitized stderr", refusal.Message)
		}
	})

	t.Run("changed host key refuses with the ssh-keygen fix", func(t *testing.T) {
		fake := &sshRecordingRunner{result: runner.Result{
			RC: 255, Stderr: []byte("@@@@@@@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @@@@@@@\r\n"),
		}}
		_, _, err := runSSH(t, fake, "203.0.113.10", "uptime")
		refusal := sshRefusal(t, err, sshCodeHostKeyChanged)
		if !strings.Contains(refusal.Fix, "ssh-keygen -R 203.0.113.10") {
			t.Fatalf("fix = %q, want the ssh-keygen -R command", refusal.Fix)
		}
	})
}

// TestNewSSHVerbJSON proves both JSON surfaces: --print returns the same argv
// as the text path, and every refusal is a Finding with the same stable code.
func TestNewSSHVerbJSON(t *testing.T) {
	const printArgs = "-p 22 ops@203.0.113.10 'echo hi'"

	out, errOut, err := runSSH(t, nil, "--json", "--print", "--user", "ops", "203.0.113.10", "echo hi")
	if err != nil {
		t.Fatalf("ssh --json --print: %v (stderr %q)", err, errOut)
	}
	header, fields, decErr := output.DecodeEnvelope([]byte(strings.TrimSuffix(out, "\n")))
	if decErr != nil {
		t.Fatalf("decode envelope %q: %v", out, decErr)
	}
	if header.Schema != output.SchemaVersion || header.Command != sshName || !header.OK {
		t.Fatalf("header = %+v, want schema %d command %q ok", header, output.SchemaVersion, sshName)
	}
	var argv string
	if err := json.Unmarshal(fields["argv"], &argv); err != nil {
		t.Fatalf("decode argv field %q: %v", fields["argv"], err)
	}
	if !strings.HasSuffix(argv, printArgs) {
		t.Fatalf("envelope argv = %q, want it to end with %q", argv, printArgs)
	}

	// The text surface prints the same bytes.
	textOut, _, textErr := runSSH(t, nil, "--print", "--user", "ops", "203.0.113.10", "echo hi")
	if textErr != nil {
		t.Fatalf("ssh --print: %v", textErr)
	}
	if strings.TrimSuffix(textOut, "\n") != argv {
		t.Fatalf("text argv = %q, JSON argv = %q; the surfaces must agree", strings.TrimSuffix(textOut, "\n"), argv)
	}

	t.Run("denial is a Finding, not a raw error", func(t *testing.T) {
		out, errOut, err := runSSH(t, nil, "--json", "203.0.113.10", "uptime")
		if err == nil {
			t.Fatal("want a refusal, got nil")
		}
		if code := ExitCode(err); code != ExitFindings {
			t.Fatalf("exit code = %d, want %d", code, ExitFindings)
		}
		if errOut != "" {
			t.Fatalf("--json wrote diagnostics to stderr: %q", errOut)
		}
		header, fields, decErr := output.DecodeEnvelope([]byte(strings.TrimSuffix(out, "\n")))
		if decErr != nil {
			t.Fatalf("decode envelope %q: %v", out, decErr)
		}
		if header.OK || header.Command != sshName {
			t.Fatalf("header = %+v, want ok=false command %q", header, sshName)
		}
		var finding output.Finding
		if err := json.Unmarshal(fields["error"], &finding); err != nil {
			t.Fatalf("decode error field %q: %v", fields["error"], err)
		}
		if finding.Code != sshCodeRunnerUnavailable {
			t.Fatalf("finding code = %q, want %q (text path uses the same code)", finding.Code, sshCodeRunnerUnavailable)
		}
	})

	t.Run("non-zero exit uses the same code on both surfaces", func(t *testing.T) {
		denied := runner.Result{RC: 255, Stderr: []byte("boom\n")}

		_, _, textErr := runSSH(t, &sshRecordingRunner{result: denied}, "203.0.113.10", "uptime")
		refusal := sshRefusal(t, textErr, sshCodeFailed)
		if !strings.Contains(refusal.Message, "rc 255") {
			t.Fatalf("text message = %q, want the exit code", refusal.Message)
		}

		jsonOut, _, jsonErr := runSSH(t, &sshRecordingRunner{result: denied}, "--json", "203.0.113.10", "uptime")
		if code := ExitCode(jsonErr); code != ExitFindings {
			t.Fatalf("json exit code = %d, want %d", code, ExitFindings)
		}
		_, fields, decErr := output.DecodeEnvelope([]byte(strings.TrimSuffix(jsonOut, "\n")))
		if decErr != nil {
			t.Fatalf("decode envelope %q: %v", jsonOut, decErr)
		}
		var finding output.Finding
		if err := json.Unmarshal(fields["error"], &finding); err != nil {
			t.Fatalf("decode error field: %v", err)
		}
		if finding.Code != refusal.Code {
			t.Fatalf("text code %q != JSON code %q", refusal.Code, finding.Code)
		}
		if finding.Message != refusal.Message {
			t.Fatalf("text message %q != JSON message %q", refusal.Message, finding.Message)
		}
	})
}

// TestSSHArgvNeverSplitsACommand proves the remote command stays one argv
// element and that no shell is introduced anywhere in the line.
func TestSSHArgvNeverSplitsACommand(t *testing.T) {
	command := "sudo systemctl restart app && tail -n 5 /var/log/app.log"
	argv := sshArgv(sshOptions{
		Host: "app.internal", User: "ops", Port: 22,
		Command: command, HasCommand: true,
	})
	if argv[len(argv)-1] != command {
		t.Fatalf("last argv element = %q, want the whole command", argv[len(argv)-1])
	}
	if countArg(argv, command) != 1 {
		t.Fatalf("command appears %d times, want 1: %#v", countArg(argv, command), argv)
	}
	for _, arg := range argv {
		if arg == "sh" || arg == "bash" || arg == "-c" {
			t.Fatalf("argv contains a shell: %#v", argv)
		}
	}
	if argv[0] != "ssh" {
		t.Fatalf("argv[0] = %q, want the fixed literal", argv[0])
	}
}
