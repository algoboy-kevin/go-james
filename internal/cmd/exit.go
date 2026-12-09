// Package cmd is the james command surface: cobra verb registration, exit-code
// mapping and the single versioned --json envelope. It performs no file,
// cloud or process I/O of its own; every writer is injected by the caller.
package cmd

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/output"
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
	var cli adapter.CLIError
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
	case errors.As(err, &cli):
		// A classified provider failure renders the same sentence the JSON
		// envelope carries, and the fix its cause implies, instead of the
		// generic help line (JMS-118, R64.2/R64.3).
		mapped, ok := cli.Refusal()
		if !ok {
			ce = rootError(err)
			fmt.Fprintf(stderr, "%s: %s\n", prefix, ce.Msg)
			if ce.Fix != "" {
				fmt.Fprintf(stderr, "fix: %s\n", ce.Fix)
			}
			break
		}
		fmt.Fprintf(stderr, "%s: %s\n", prefix, mapped.Message)
		if mapped.Fix != "" {
			fmt.Fprintf(stderr, "fix: %s\n", mapped.Fix)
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

// jsonFlagName is the flag every JSON-capable verb declares locally. The
// failure renderer reads it from the command cobra executed, so no verb has to
// re-read it to decide how a failure is printed (S12 §2).
const jsonFlagName = "json"

// envelopeEmittedAnnotation marks the command whose RunE already wrote the
// failure envelope. S12 requires exactly one document on stdout, so the
// renderer must never add a second one.
const envelopeEmittedAnnotation = "james.dev/envelope-emitted"

// markEnvelopeEmitted records that the command's own RunE wrote the failure
// envelope. The command object belongs to one invocation (NewRootCmd builds a
// fresh tree per Execute), so the mark carries no state between runs.
func markEnvelopeEmitted(c *cobra.Command) {
	if c == nil {
		return
	}
	if c.Annotations == nil {
		c.Annotations = map[string]string{}
	}
	c.Annotations[envelopeEmittedAnnotation] = "1"
}

// envelopeEmitted reports whether the command already wrote its envelope.
func envelopeEmitted(c *cobra.Command) bool {
	return c != nil && c.Annotations[envelopeEmittedAnnotation] == "1"
}

// jsonRequested reports whether the invocation cobra executed carried its
// --json flag. A command without the flag, or a flag that was never parsed, is
// not a JSON invocation.
func jsonRequested(c *cobra.Command) bool {
	if c == nil || c.Flags().Lookup(jsonFlagName) == nil {
		return false
	}
	on, err := c.Flags().GetBool(jsonFlagName)
	return err == nil && on
}

// failureCommandName is the envelope's command member: the verb the operator
// invoked without the program name. `james plan start <card>` names "plan" and
// `james catalog show` names "catalog show", which is how the frozen registry
// spells the surface (S12 §1).
func failureCommandName(c *cobra.Command) string {
	if c == nil {
		return ""
	}
	name := c.CommandPath()
	if root := c.Root(); root != nil && root.Name() != "" {
		name = strings.TrimPrefix(name, root.Name()+" ")
	}
	return strings.TrimSpace(name)
}

// failureEnvelopeNeeded decides text-vs-JSON for a failed invocation, keyed on
// the same --json flag the success path uses. An exitStatus means the verb
// already reported both the envelope and the exit status, so nothing is added.
func failureEnvelopeNeeded(c *cobra.Command, err error) bool {
	if !jsonRequested(c) || envelopeEmitted(c) {
		return false
	}
	var status *exitStatus
	return !errors.As(err, &status)
}

// writeFailureEnvelope writes the one JSON envelope a failing --json
// invocation owes its caller. It writes to stdout only; the james:/fix: text
// stays on stderr byte-identical to v1.5.0 (R46.4, R46.5), and the exit code is
// reportError's alone. A build failure leaves the text path untouched rather
// than turning a reporting bug into a different exit.
func writeFailureEnvelope(stdout io.Writer, c *cobra.Command, err error) {
	line, buildErr := output.BuildEnvelope(failureCommandName(c), false, failureFinding(c, err))
	if buildErr != nil {
		return
	}
	fmt.Fprintln(stdout, string(line))
}

// failureFinding names a failure in the envelope. It carries the code the
// error already holds and invents none (S12 §3). The one translation it adds
// is for a classified provider failure — the case R46 was opened for — which
// arrives as adapter.CLIError, carries its stable awscli code and the
// provider's own code and message, and is mapped through CLIError.Refusal —
// the package's existing code→message/fix table, cause included. That is what
// keeps the envelope's fix an action instead of the generic help line (R46.2),
// and keeps its message the same sentence the text surface prints (R64.3).
func failureFinding(c *cobra.Command, err error) output.Finding {
	var refusal *refusalError
	if errors.As(err, &refusal) {
		return output.Finding{Code: refusal.Code, Message: refusal.Message, Fix: refusal.Fix}
	}
	var action *actionRefusal
	if errors.As(err, &action) {
		return output.Finding{
			Code:    action.refusal.Code,
			Message: action.refusal.Message,
			Fix:     action.refusal.Fix,
		}
	}
	var cli adapter.CLIError
	if errors.As(err, &cli) && cli.Code != "" {
		// The refusal carries the provider's own code and message when the
		// call recorded them (JMS-118, R64), so the envelope's message is
		// the same sentence the text surface prints.
		if mapped, ok := cli.Refusal(); ok {
			return output.Finding{Code: mapped.Code, Message: mapped.Message, Fix: mapped.Fix}
		}
		return output.Finding{
			Code:    cli.Code,
			Message: "the provider call failed",
			Fix:     "read the provider's message and correct the request; no card was changed",
		}
	}
	// readExit is a read verb's exit-2 refusal: the store could not be read,
	// or the verb refused before printing anything. store_unusable is the
	// stable code the other store-refusing verbs already report.
	var read *readExit
	if errors.As(err, &read) {
		return output.Finding{Code: "store_unusable", Message: read.Message, Fix: read.Fix}
	}
	// A verb that wraps a failed path open (sync, for one) reports a cannot-run
	// error with no code of its own. That is a store problem, not a flag
	// problem, so the envelope names the action that creates the store instead
	// of pointing at the verb's help.
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return output.Finding{
			Code:    "store_unusable",
			Message: err.Error(),
			Fix:     "run 'james init' to create the store, or make it readable, then retry",
		}
	}
	// Everything left is a usage-class failure: cobra's own argument and flag
	// errors, or an unexpected cannot-run error. ExitCode maps these to 2, and
	// "usage" is the stable code the CLI already reports for that class. The
	// fix names the command's own help so it is not the generic root line.
	name := failureCommandName(c)
	help := newHint().withFlag("help", "")
	if name != "" {
		help = newHint(strings.Fields(name)...).withFlag("help", "")
	}
	return output.Finding{
		Code:    "usage",
		Message: err.Error(),
		Fix:     fmt.Sprintf("check the arguments against '%s', fix them, then retry", help.String()),
	}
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
	return execute(NewRootCmd(stdout, stderr), args, stdout, stderr)
}

// execute is Execute over a command tree the caller built. Tests inject the
// same renderer around verbs wired with fakes; production always passes
// NewRootCmd, so the decision below is the only one.
func execute(root *cobra.Command, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		root.SetOut(stderr)
		root.HelpFunc()(root, nil)
		return ExitUsage
	}
	root.SetArgs(args)
	executed, err := root.ExecuteC()
	if err == nil {
		return ExitOK
	}
	// S12: every failing --json invocation owes stdout exactly one envelope.
	// It is additive — reportError still writes the james:/fix: text to stderr
	// exactly as v1.5.0 did, and the exit code is unchanged.
	if failureEnvelopeNeeded(executed, err) {
		writeFailureEnvelope(stdout, executed, err)
	}
	return reportError(stderr, err)
}
