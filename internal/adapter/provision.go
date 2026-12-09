// File provision.go: the provider-neutral provision-rendering contract
// (R58, S20).
//
// james never calls a provider's create API. An adapter renders the argv an
// operator copies to the provider side, and this file owns only the value
// types and the provider-neutral shell formatting. A provider's vocabulary
// (its subcommand, its flag names, its tag shape) lives in the adapter that
// owns it: aws_provision.go today, digitalocean.go's refusal for a provider
// this build cannot print.
//
// Nothing here executes a process, reads a file or reads a clock. Provision is
// pure string work, which is what lets `james new` print a command while
// keeping the package free of a provider path (A8, S20 §7).
package adapter

import (
	"regexp"
	"strings"
)

// ProvisionOpCreate is the operation the printed command performs today. The
// operation is a field, not a second method, so a provider that later prints a
// start or destroy command keeps the same interface (S20 §1).
const ProvisionOpCreate = "create"

// ProvisionInput is the resolution the CLI layer already performed. It exists
// because an adapter may not read a file (A8): the CLI resolves the image and
// the arch, and the adapter renders them in its own vocabulary (S20 §1).
type ProvisionInput struct {
	// Op is the operation the command performs; ProvisionOpCreate today.
	Op string
	// Image is the resolved image id or slug for the card scope and arch, or
	// "" when none is recorded. An empty value is never guessed.
	Image string
	// Arch is the architecture the image was resolved for.
	Arch string
}

// MissingInput is one input the adapter could not resolve. Field names the
// card field that would satisfy it; Fix is an exact `james` invocation that
// supplies it and must resolve in the command registry (R58.5).
type MissingInput struct {
	Field string
	Fix   string
}

// Provision is what running the printed command does: the operation, one
// pasteable shell command, the inputs that could not be resolved, and the
// assumptions the operator must see before running it.
//
// Command is "" if and only if Missing is non-empty: there is no degraded
// command and no fallback guess (S20 §4).
type Provision struct {
	Operation string
	Command   string
	Missing   []MissingInput
	Notes     []string
}

// shellSafe is the exact shape a token may have before it is printed without
// quotes: letters, digits and the punctuation a flag value never confuses the
// shell over. Everything else is single-quoted, so a tag list or an EBS mapping
// survives copy-paste.
var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=-]+$`)

// FormatProvisionCommand renders a provisioning argv as one copy-pasteable
// block: the first line carries the program, the global flags and the
// subcommand, then one continued line per flag. S19 §5 requires the `--`
// continuation so the block runs exactly as printed.
//
// It is the AWS provisioning formatter, so it knows the subcommand token
// (provisionHead). Everything after it groups by flag.
func FormatProvisionCommand(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	head := 0
	for i, token := range argv {
		if token == provisionHead {
			head = i + 1
			break
		}
	}
	if head == 0 {
		head = len(argv)
	}

	var lines []string
	var current []string
	flush := func() {
		if len(current) != 0 {
			lines = append(lines, strings.Join(quoteArgv(current), " "))
			current = nil
		}
	}
	for i, token := range argv {
		if i >= head && strings.HasPrefix(token, "--") {
			flush()
		}
		current = append(current, token)
	}
	flush()

	var b strings.Builder
	for i, line := range lines {
		if i == len(lines)-1 {
			b.WriteString(line)
			break
		}
		b.WriteString(line)
		b.WriteString(" \\\n    ")
	}
	return b.String()
}

// quoteArgv shell-quotes every token the shell would otherwise split or expand.
func quoteArgv(tokens []string) []string {
	out := make([]string, 0, len(tokens))
	for _, token := range tokens {
		out = append(out, quoteArg(token))
	}
	return out
}

func quoteArg(token string) string {
	if shellSafe.MatchString(token) {
		return token
	}
	return "'" + strings.ReplaceAll(token, "'", `'\''`) + "'"
}
