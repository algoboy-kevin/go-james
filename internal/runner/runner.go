// Package runner is the single process boundary in go-james.
//
// It is the only production package that imports os/exec. Callers supply a
// fixed program literal and an argv list: no shell is involved, and caller
// text can never choose the binary. Tests inject FakeRunner instead of
// starting a child. There is no package-level runner state.
package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	// defaultTimeout applies when Invocation.Timeout is zero or negative.
	defaultTimeout = 60 * time.Second
	// waitDelay bounds how long Wait keeps reading a pipe after the direct
	// child exits, so a surviving descendant cannot hang the caller.
	waitDelay = 5 * time.Second
)

// ProgramNotAllowedError reports a rejected Program. It is a value type with
// no fields so the error can never echo caller text or environment values.
type ProgramNotAllowedError struct{}

func (ProgramNotAllowedError) Error() string {
	return "runner: program is not allowlisted (only aws, ssh and sqlite3 are permitted)"
}

// Invocation describes one process to run. Program must be a fixed literal
// ("aws", "ssh" or "sqlite3"); Args is an argv list, never a shell string. A
// Timeout <= 0 means 60s, and a nil Stdin means /dev/null.
type Invocation struct {
	Program string
	Args    []string
	Timeout time.Duration
	Stdin   io.Reader
}

// Result holds the child's exit status and captured streams. RC comes from
// the exit status (a signal-killed child reports -1); Stdout and Stderr are
// captured even when the child exits non-zero.
type Result struct {
	RC     int
	Stdout []byte
	Stderr []byte
}

// Runner is the seam every process caller uses. A nil error means the process
// ran to completion; a non-zero exit code is reported in Result.RC, not as a
// Go error.
type Runner interface {
	Run(context.Context, Invocation) (Result, error)
}

// checkProgram is the pure pre-exec gate. Keeping it pure lets unit tests
// prove that caller text cannot select a binary without starting a process.
func checkProgram(program string) error {
	switch program {
	case "aws", "ssh", "sqlite3":
		return nil
	default:
		return ProgramNotAllowedError{}
	}
}

// effectiveTimeout applies the per-call default.
func effectiveTimeout(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		return defaultTimeout
	}
	return timeout
}

// commandContext applies the effective timeout as a context deadline.
func commandContext(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, effectiveTimeout(timeout))
}

// cleanEnv inherits env minus every PYTHON* variable and VIRTUAL_ENV: the
// Homebrew aws CLI is a Python program and must not import the caller's
// interpreter packages. PATH, HOME, AWS_* and the rest are kept unchanged.
// Malformed entries without '=' are dropped. The input slice is not mutated.
func cleanEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		name, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if name == "VIRTUAL_ENV" || strings.HasPrefix(name, "PYTHON") {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// ExecRunner is the only production Runner that starts a process.
type ExecRunner struct{}

var _ Runner = ExecRunner{}

// Run executes one allowlisted program. It never retries and never echoes
// environment values or arguments: errors name only the fixed program.
func (ExecRunner) Run(parent context.Context, inv Invocation) (Result, error) {
	if err := checkProgram(inv.Program); err != nil {
		return Result{}, err
	}

	ctx, cancel := commandContext(parent, inv.Timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, inv.Program, inv.Args...) // argv list only; no shell
	cmd.Env = cleanEnv(os.Environ())
	cmd.WaitDelay = waitDelay

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if inv.Stdin == nil {
		devNull, err := os.Open(os.DevNull)
		if err != nil {
			return Result{}, fmt.Errorf("runner: open null device: %w", err)
		}
		defer devNull.Close()
		cmd.Stdin = devNull
	} else {
		cmd.Stdin = inv.Stdin
	}

	err := cmd.Run()
	res := Result{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}
	if err != nil {
		// A deadline or cancellation is a failure to run, not an exit code.
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return res, fmt.Errorf("runner: execution stopped: %w", err)
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.RC = exitErr.ExitCode()
			return res, nil
		}
		return res, fmt.Errorf("runner: cannot execute %s: %w", inv.Program, err)
	}
	return res, nil
}
