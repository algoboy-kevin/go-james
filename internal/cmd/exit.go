// Package cmd is the james command surface: cobra verb registration, exit-code
// mapping and the single versioned --json envelope. It performs no file,
// cloud or process I/O of its own; every writer is injected by the caller.
package cmd

import (
	"errors"
	"fmt"
	"io"
)

// A7 exit codes. 0 success (warnings allowed), 1 a finding or refusal, 2 the
// command cannot run (bad flags, unknown verb, missing store, denied auth).
const (
	ExitOK       = 0
	ExitFindings = 1
	ExitUsage    = 2
)

// cliError is an error carrying an explicit A7 exit code.
type cliError struct {
	Code int
	Msg  string
	Fix  string
}

func (e *cliError) Error() string { return e.Msg }

// refusalError carries a refusal's stable JSON finding code alongside its
// text. The JSON shape comes from output.Finding; this type only names the
// code so text and envelope cannot drift apart.
type refusalError struct {
	Code    string
	Message string
	Fix     string
}

func (e *refusalError) Error() string { return e.Message }

// exitStatus means diagnostics were already written to an injected writer
// (a JSON envelope on stdout, for instance); reportError prints nothing.
type exitStatus struct{ code int }

func (e *exitStatus) Error() string { return fmt.Sprintf("exit status %d", e.code) }

// verbError names the verb that produced an error so one printer can prefix
// diagnostics consistently.
type verbError struct {
	name string
	err  error
}

func (e *verbError) Error() string { return e.err.Error() }
func (e *verbError) Unwrap() error { return e.err }

// ExitCode is the only mapping from an error to an A7 exit code. Cobra's own
// parse and resolution errors are "cannot run" (2).
func ExitCode(err error) int {
	if err == nil {
		return ExitOK
	}
	var status *exitStatus
	if errors.As(err, &status) {
		return status.code
	}
	var refusal *refusalError
	if errors.As(err, &refusal) {
		return ExitFindings
	}
	var ce *cliError
	if errors.As(err, &ce) {
		return ce.Code
	}
	var action *actionRefusal
	if errors.As(err, &action) {
		return ExitFindings
	}
	var read *readExit
	if errors.As(err, &read) {
		return read.Code
	}
	return ExitUsage
}

// reportError prints an error exactly once to the injected stderr and returns
// its A7 code.
func reportError(stderr io.Writer, err error) int {
	if err == nil {
		return ExitOK
	}
	code := ExitCode(err)
	var status *exitStatus
	if errors.As(err, &status) {
		return status.code
	}
	name := ""
	var ve *verbError
	if errors.As(err, &ve) {
		name, err = ve.name, ve.err
	}
	prefix := "james"
	if name != "" {
		prefix += " " + name
	}
	var refusal *refusalError
	var ce *cliError
	var action *actionRefusal
	var read *readExit
	switch {
	case errors.As(err, &refusal):
		fmt.Fprintf(stderr, "%s: %s\n", prefix, refusal.Message)
		if refusal.Fix != "" {
			fmt.Fprintf(stderr, "fix: %s\n", refusal.Fix)
		}
	case errors.As(err, &action):
		fmt.Fprintf(stderr, "%s: %s\n", prefix, action.refusal.Message)
		if action.refusal.Fix != "" {
			fmt.Fprintf(stderr, "fix: %s\n", action.refusal.Fix)
		}
	case errors.As(err, &read):
		fmt.Fprintf(stderr, "%s: %s\n", prefix, read.Message)
		if read.Fix != "" {
			fmt.Fprintf(stderr, "fix: %s\n", read.Fix)
		}
	case errors.As(err, &ce):
		fmt.Fprintf(stderr, "%s: %s\n", prefix, ce.Msg)
		if ce.Fix != "" {
			fmt.Fprintf(stderr, "fix: %s\n", ce.Fix)
		}
	default:
		ce = rootError(err)
		fmt.Fprintf(stderr, "%s: %s\n", prefix, ce.Msg)
		if ce.Fix != "" {
			fmt.Fprintf(stderr, "fix: %s\n", ce.Fix)
		}
	}
	return code
}

// rootError translates cobra's root-level errors into a usage refusal. No
// legacy wording has to be preserved at bootstrap, so cobra's own message is
// kept and a fix line is added.
func rootError(err error) *cliError {
	return &cliError{
		Code: ExitUsage,
		Msg:  err.Error(),
		Fix:  "run 'james --help' for the list of commands",
	}
}

// Execute runs one command with explicit args and injected writers and
// returns its A7 exit code. An empty argv cannot run: print help to stderr
// and return 2, never a silent success.
func Execute(args []string, stdout, stderr io.Writer) int {
	root := NewRootCmd(stdout, stderr)
	if len(args) == 0 {
		root.SetOut(stderr)
		root.HelpFunc()(root, nil)
		return ExitUsage
	}
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		return reportError(stderr, err)
	}
	return ExitOK
}
