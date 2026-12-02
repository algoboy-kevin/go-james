package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// These are the front-door proofs for R29 (JMS-69): they build the shipped
// cmd/james binary, put a fake `ssh` first on PATH, and drive the real root
// command. The fake only logs when something actually executes it, so a
// runnerless registration fails before the first assertion: the build refuses
// with ssh_runner_unavailable and the log is never created.

// buildFrontDoorBinary builds cmd/james once into a throwaway directory.
func buildFrontDoorBinary(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not on PATH")
	}
	binary := filepath.Join(t.TempDir(), "james")
	build := exec.Command("go", "build", "-o", binary, "./cmd/james")
	build.Dir = "../.."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build james: %v\n%s", err, out)
	}
	return binary
}

// installFakeSSH writes a fake `ssh` that records every argv element on its own
// line and prints JAMES_TEST_SSH_STDOUT. It exits 0 without connecting.
func installFakeSSH(t *testing.T, work string) string {
	t.Helper()
	dir := filepath.Join(work, "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		"for arg in \"$@\"; do printf '%s\\n' \"$arg\" >> \"$JAMES_TEST_SSH_ARGV_LOG\"; done\n" +
		"printf '%s' \"$JAMES_TEST_SSH_STDOUT\"\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// frontDoorEnv is the child environment: a scratch HOME, the fake ssh first on
// PATH, and the fake's log/stdout sinks. No credential value is passed.
func frontDoorEnv(home, fakeDir, argvLog, childStdout string) []string {
	return append(os.Environ(),
		"HOME="+home,
		"PATH="+fakeDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"JAMES_TEST_SSH_ARGV_LOG="+argvLog,
		"JAMES_TEST_SSH_STDOUT="+childStdout,
	)
}

// readArgvLog reads the fake's one-argument-per-line log; a missing file means
// the shipped binary never invoked ssh at all.
func readArgvLog(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the fake ssh was never called: %v", err)
	}
	text := strings.TrimSuffix(string(raw), "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// TestBinarySSHFrontDoorRunsThroughRunner is R29.4: `james ssh` on the built
// binary returns the child's own output and hands the fake ssh the exact argv
// once. On the pre-fix binary this fails with ssh_runner_unavailable and an
// empty log.
func TestBinarySSHFrontDoorRunsThroughRunner(t *testing.T) {
	binary := buildFrontDoorBinary(t)
	work := t.TempDir()
	fakeDir := installFakeSSH(t, work)
	argvLog := filepath.Join(work, "ssh-argv.log")

	run := exec.Command(binary, "ssh", "--user", "ops", "203.0.113.10", "echo ok")
	run.Dir = work
	run.Env = frontDoorEnv(t.TempDir(), fakeDir, argvLog, "child-ok\n")
	var stdout, stderr strings.Builder
	run.Stdout, run.Stderr = &stdout, &stderr
	if err := run.Run(); err != nil {
		t.Fatalf("james ssh did not exit 0: %v\nstdout=%q\nstderr=%q", err, stdout.String(), stderr.String())
	}
	if got := stdout.String(); got != "child-ok\n" {
		t.Fatalf("stdout = %q, want the child's own output", got)
	}

	want := []string{
		"-o", "ConnectTimeout=10",
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=accept-new",
		"-p", "22",
		"ops@203.0.113.10",
		"echo ok",
	}
	if got := readArgvLog(t, argvLog); !reflect.DeepEqual(got, want) {
		t.Fatalf("fake ssh argv = %#v, want %#v", got, want)
	}
}

// TestBinaryTunnelFrontDoorRunsThroughRunner is R29.5: the built `james tunnel`
// invokes ssh with exactly one -N and one -L, the forward spec, and no remote
// command; --print still prints the same argv and starts nothing.
func TestBinaryTunnelFrontDoorRunsThroughRunner(t *testing.T) {
	binary := buildFrontDoorBinary(t)
	work := t.TempDir()
	fakeDir := installFakeSSH(t, work)
	home := t.TempDir()

	t.Run("one -N and one -L, no remote command", func(t *testing.T) {
		argvLog := filepath.Join(work, "tunnel-argv.log")
		run := exec.Command(binary, "tunnel", "203.0.113.10", "--local", "18080:127.0.0.1:3000")
		run.Dir = work
		run.Env = frontDoorEnv(home, fakeDir, argvLog, "")
		var stdout, stderr strings.Builder
		run.Stdout, run.Stderr = &stdout, &stderr
		if err := run.Run(); err != nil {
			t.Fatalf("james tunnel did not exit 0: %v\nstdout=%q\nstderr=%q", err, stdout.String(), stderr.String())
		}

		want := []string{
			"-o", "ConnectTimeout=10",
			"-o", "BatchMode=yes",
			"-o", "StrictHostKeyChecking=accept-new",
			"-N",
			"-L", "18080:127.0.0.1:3000",
			"-p", "22",
			"203.0.113.10",
		}
		got := readArgvLog(t, argvLog)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("fake ssh argv = %#v, want %#v (the last element must be the host, not a command)", got, want)
		}
		if n := countTunnelFlag(got, "-N"); n != 1 {
			t.Fatalf("-N occurs %d times, want exactly 1: %#v", n, got)
		}
		if n := countTunnelFlag(got, "-L"); n != 1 {
			t.Fatalf("-L occurs %d times, want exactly 1: %#v", n, got)
		}
	})

	t.Run("--print is unchanged and starts nothing", func(t *testing.T) {
		argvLog := filepath.Join(work, "tunnel-print-argv.log")
		run := exec.Command(binary, "tunnel", "203.0.113.10", "--local", "18080:127.0.0.1:3000", "--print")
		run.Dir = work
		run.Env = frontDoorEnv(home, fakeDir, argvLog, "")
		var stdout, stderr strings.Builder
		run.Stdout, run.Stderr = &stdout, &stderr
		if err := run.Run(); err != nil {
			t.Fatalf("james tunnel --print: %v\nstdout=%q\nstderr=%q", err, stdout.String(), stderr.String())
		}
		want := "ssh -o ConnectTimeout=10 -o BatchMode=yes -o StrictHostKeyChecking=accept-new " +
			"-N -L 18080:127.0.0.1:3000 -p 22 203.0.113.10\n"
		if got := stdout.String(); got != want {
			t.Fatalf("--print output = %q, want %q", got, want)
		}
		if _, err := os.Stat(argvLog); !os.IsNotExist(err) {
			t.Fatalf("--print invoked the runner: fake ssh log %s exists", argvLog)
		}
	})
}

// countTunnelFlag counts exact occurrences of want in args.
func countTunnelFlag(args []string, want string) int {
	n := 0
	for _, arg := range args {
		if arg == want {
			n++
		}
	}
	return n
}
