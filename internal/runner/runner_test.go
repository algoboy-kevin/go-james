package runner

// These tests start no process and import no execution package. The pure
// helpers are the seams under test; FakeRunner records invocations in memory.

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// FakeRunner is an in-memory Runner for callers' tests. Results are returned
// in order and exhausted with a zero Result; Calls records every invocation.
// Err is returned with every call. It is deliberately test-only and not safe
// for concurrent use.
type FakeRunner struct {
	Results []Result
	Err     error
	Calls   []Invocation
}

var _ Runner = (*FakeRunner)(nil)

// Run records inv and returns the next queued result without starting a
// process.
func (f *FakeRunner) Run(_ context.Context, inv Invocation) (Result, error) {
	f.Calls = append(f.Calls, inv)
	i := len(f.Calls) - 1
	if i >= len(f.Results) {
		return Result{}, f.Err
	}
	return f.Results[i], f.Err
}

func TestCheckProgramAllowlist(t *testing.T) {
	tests := []struct {
		name    string
		program string
		allowed bool
	}{
		{"aws literal", "aws", true},
		{"ssh literal", "ssh", true},
		{"sqlite3 literal", "sqlite3", true},
		{"empty", "", false},
		{"shell", "sh", false},
		{"bash", "bash", false},
		{"absolute shell", "/bin/sh", false},
		{"python", "python3", false},
		{"env", "env", false},
		{"curl", "curl", false},
		{"sudo", "sudo", false},
		{"argv in program", "aws --profile default", false},
		{"ssh options in program", "ssh -oProxyCommand=sh", false},
		{"relative path", "./aws", false},
		{"case variant", "AWS", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := checkProgram(tc.program)
			if tc.allowed && err != nil {
				t.Fatalf("checkProgram(%q) = %v; want allowed", tc.program, err)
			}
			if !tc.allowed {
				var denied ProgramNotAllowedError
				if !errors.As(err, &denied) {
					t.Fatalf("checkProgram(%q) = %v; want ProgramNotAllowedError", tc.program, err)
				}
			}
		})
	}
}

// TestRejectionMessageNamesEveryProgram keeps the refusal text in step with
// the allowlist: a user who is refused must see every program that would have
// been accepted, and a program that was never added must not be advertised.
func TestRejectionMessageNamesEveryProgram(t *testing.T) {
	err := checkProgram("sh")
	var denied ProgramNotAllowedError
	if !errors.As(err, &denied) {
		t.Fatalf("checkProgram(sh) = %v; want ProgramNotAllowedError", err)
	}
	for _, want := range []string{"aws", "ssh", "sqlite3"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("rejection message %q does not name %q", err.Error(), want)
		}
	}
	if strings.Contains(err.Error(), "python") {
		t.Errorf("rejection message %q advertises a program that is not allowlisted", err.Error())
	}
}

// TestFakeRunnerProcessBombGuard is the process-bomb guard: a caller must not
// be able to smuggle a shell or another binary through Program. FakeRunner
// records each bomb instead of executing it, then the pre-exec gate is
// asserted to refuse it. Nothing here can start a process.
func TestFakeRunnerProcessBombGuard(t *testing.T) {
	fake := &FakeRunner{}
	bombs := []string{
		"sh", "bash", "/bin/sh", "python3", "env", "curl", "sudo",
		"aws --profile default", "ssh -oProxyCommand=sh",
	}
	inertArgv := []string{"-c", "echo jms39-process-bomb-never-executed"}
	for _, program := range bombs {
		inv := Invocation{Program: program, Args: inertArgv}
		if _, err := fake.Run(context.Background(), inv); err != nil {
			t.Fatalf("FakeRunner.Run(%q): %v", program, err)
		}
		recorded := fake.Calls[len(fake.Calls)-1]
		if recorded.Program != program || !reflect.DeepEqual(recorded.Args, inertArgv) {
			t.Fatalf("recorded %+v; want program %q and argv %v", recorded, program, inertArgv)
		}
		var denied ProgramNotAllowedError
		if err := checkProgram(recorded.Program); !errors.As(err, &denied) {
			t.Errorf("checkProgram(%q) = %v; want the process refused before exec", program, err)
		}
	}
	if len(fake.Calls) != len(bombs) {
		t.Fatalf("recorded %d calls; want %d", len(fake.Calls), len(bombs))
	}
}

func TestTimeoutDefault(t *testing.T) {
	for _, tc := range []struct {
		name    string
		timeout time.Duration
		want    time.Duration
	}{
		{"zero uses default", 0, defaultTimeout},
		{"negative uses default", -time.Second, defaultTimeout},
		{"explicit is kept", 2 * time.Second, 2 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := effectiveTimeout(tc.timeout); got != tc.want {
				t.Fatalf("effectiveTimeout(%v) = %v; want %v", tc.timeout, got, tc.want)
			}
			start := time.Now()
			ctx, cancel := commandContext(context.Background(), tc.timeout)
			defer cancel()
			deadline, ok := ctx.Deadline()
			if !ok {
				t.Fatal("commandContext has no deadline")
			}
			lo := start.Add(tc.want - time.Second)
			hi := time.Now().Add(tc.want + time.Second)
			if deadline.Before(lo) || deadline.After(hi) {
				t.Fatalf("deadline %v outside [%v, %v]", deadline, lo, hi)
			}
		})
	}
}

func TestCleanEnv(t *testing.T) {
	in := []string{
		"PATH=/usr/bin:/bin",
		"PYTHONPATH=/hermes/site-packages",
		"PYTHONHOME=/hermes/python",
		"PYTHONHASHSEED=0",
		"PYTHONUNBUFFERED=1",
		"VIRTUAL_ENV=/hermes/venv",
		"AWS_PROFILE=default",
		"HOME=/Users/kevin",
		"MALFORMED_NO_EQUALS",
		"MYVIRTUAL_ENV=kept",
	}
	want := []string{
		"PATH=/usr/bin:/bin",
		"AWS_PROFILE=default",
		"HOME=/Users/kevin",
		"MYVIRTUAL_ENV=kept",
	}
	original := append([]string(nil), in...)
	got := cleanEnv(in)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("cleanEnv() = %v; want %v", got, want)
	}
	if !reflect.DeepEqual(in, original) {
		t.Fatalf("cleanEnv mutated its input: %v", in)
	}
	for _, entry := range got {
		if strings.HasPrefix(entry, "PYTHON") || strings.HasPrefix(entry, "VIRTUAL_ENV=") {
			t.Errorf("cleanEnv kept %q", entry)
		}
	}
	if len(cleanEnv(nil)) != 0 {
		t.Error("cleanEnv(nil) is not empty")
	}
}

func TestFakeRunnerQueuesResultsAndRecordsCalls(t *testing.T) {
	fake := &FakeRunner{Results: []Result{
		{RC: 0, Stdout: []byte("first")},
		{RC: 2, Stderr: []byte("second")},
	}}
	invocations := []Invocation{
		{Program: "aws", Args: []string{"--profile", "default", "ec2", "describe-instances"}},
		{Program: "ssh", Args: []string{"-o", "BatchMode=yes", "host"}},
	}
	for i, inv := range invocations {
		got, err := fake.Run(context.Background(), inv)
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		if !reflect.DeepEqual(got, fake.Results[i]) {
			t.Fatalf("call %d result = %+v; want %+v", i, got, fake.Results[i])
		}
	}
	if !reflect.DeepEqual(fake.Calls, invocations) {
		t.Fatalf("Calls = %+v; want %+v", fake.Calls, invocations)
	}
	got, err := fake.Run(context.Background(), Invocation{Program: "aws"})
	if err != nil || !reflect.DeepEqual(got, Result{}) {
		t.Fatalf("exhausted call = (%+v, %v); want zero Result and nil error", got, err)
	}

	withErr := &FakeRunner{Err: errors.New("jms39-sentinel")}
	if _, err := withErr.Run(context.Background(), Invocation{Program: "aws"}); !errors.Is(err, withErr.Err) {
		t.Fatalf("error call = %v; want sentinel", err)
	}
}

func TestNoSecretInArgvOrErrors(t *testing.T) {
	secret := "jms39-never-echo-this-value"
	fake := &FakeRunner{}
	inv := Invocation{Program: "aws", Args: []string{"--profile", "default", secret}}
	if _, err := fake.Run(context.Background(), inv); err != nil {
		t.Fatalf("FakeRunner.Run: %v", err)
	}
	if !reflect.DeepEqual(fake.Calls[0].Args, inv.Args) {
		t.Fatal("FakeRunner changed the argv")
	}
	err := checkProgram("sh " + secret)
	var denied ProgramNotAllowedError
	if !errors.As(err, &denied) {
		t.Fatalf("checkProgram = %v; want ProgramNotAllowedError", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("rejection error echoed the secret: %v", err)
	}
}
