// File stdout.go: the one gate every billed AWS call's response passes before
// james trusts it (R47, S13).
//
// A billed call is trusted only when three things hold at once: the process
// exited 0, stderr carries no error line, and stdout parses as JSON. rc alone
// describes the transport, not the instance: an intercepting proxy that answers
// 200 with an HTML page, a wrapper script and a truncated stream all exit 0
// while the EC2 API never ran. Trusting rc writes state=running onto a machine
// nobody touched, which is the one claim the store must never invent.
//
// The four AWS legs (describe-instances, start-instances, stop-instances,
// terminate-instances) call this helper, so the asymmetry that let start/stop
// believe rc for a whole release cannot come back one path at a time.
package adapter

import (
	"encoding/json"
	"strings"

	"github.com/algoboy-kevin/go-james/internal/awscli"
)

// stderrErrorLine preamble shapes the AWS CLI and a wrapping transport use for
// a failure they printed while still exiting 0. Matching is deliberately
// narrow: a warning (which the CLI also writes to stderr) must not refuse a
// successful call.
var stderrErrorLine = []string{
	"error",
	"an error occurred",
}

// validateStdout refuses a billed call whose response cannot be verified.
//
// rc and stderr are classified by the caller first (awscli.Classify), so a
// non-zero exit, a permission marker or a not-found marker already carries its
// own stable code before this gate runs. What is left here is the case no
// other code describes: a zero exit whose body james cannot read, or a zero
// exit that still printed an error line. Both refuse with bad_json, the code
// describe-instances and terminate-instances have always used, and the caller
// returns before it writes anything.
//
// The message says the machine's state is UNKNOWN and names the call to run by
// hand. It never says the instance failed to start: james did not observe a
// failure, it failed to observe. CurrentState from a transition reply is
// deliberately not read (S13 §3) — a start answers "pending", the card model
// has no transient state, and state stays an observation.
func validateStdout(call string, stdout, stderr []byte, rc int) error {
	if rc == 0 && !hasErrorLine(stderr) && json.Valid(stdout) {
		return nil
	}
	return badResponseRefusal(call)
}

// hasErrorLine reports whether stderr carries a line that begins like an error
// rather than a warning.
func hasErrorLine(stderr []byte) bool {
	for _, line := range strings.Split(string(stderr), "\n") {
		lower := strings.ToLower(strings.TrimSpace(line))
		for _, prefix := range stderrErrorLine {
			if strings.HasPrefix(lower, prefix) {
				return true
			}
		}
	}
	return false
}

// badResponseRefusal is the stable refusal for a billed call whose body could
// not be verified. Text is fixed: stderr, argv and the environment are never
// echoed, so no credential-shaped text can reach a card or a report.
func badResponseRefusal(call string) Refusal {
	return Refusal{
		Code:  awscli.CodeBadJSON,
		Field: "aws",
		Message: "the machine's state is unknown: the " + call +
			" response did not parse as JSON, so james cannot verify the call took effect",
		Fix: "run aws ec2 describe-instances --instance-ids <id> by hand, " +
			"then record what it shows with james observe",
	}
}
