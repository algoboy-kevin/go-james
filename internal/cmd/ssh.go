package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/cmd/resolve"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/runner"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// sshName is the verb name used in envelopes and diagnostics.
const sshName = "ssh"

// sshProgram is the only program this verb asks the runner for. It is a fixed
// literal: no flag and no argument can choose the binary (R19.1, design
// Decision 7). The runner's allowlist refuses anything else anyway.
const sshProgram = "ssh"

const (
	// sshConnectTimeoutSeconds is the TCP connect deadline handed to ssh
	// itself, which is deliberately shorter than the whole-call timeout
	// (sshrun.py:16).
	sshConnectTimeoutSeconds = 10
	// sshDefaultPort is the port used when --port is absent.
	sshDefaultPort = 22
	// sshDefaultTimeout bounds the whole call; the design pins 60s
	// (sshrun.py:17).
	sshDefaultTimeout = 60 * time.Second
	// sshStderrLimit caps the sanitized stderr copied into a refusal so a
	// child cannot flood the terminal.
	sshStderrLimit = 200
	// sshHostPrintLimit bounds the host echoed in the host-key fix line.
	sshHostPrintLimit = 64
)

// Stable refusal codes. They are reported to the owner and must not change.
const (
	sshCodeUsage             = "usage"
	sshCodeInvalidTarget     = "ssh_invalid_target"
	sshCodeRunnerUnavailable = "ssh_runner_unavailable"
	sshCodeExecFailed        = "ssh_exec_failed"
	sshCodeFailed            = "ssh_failed"
	sshCodePermissionDenied  = "ssh_permission_denied"
	sshCodeHostKeyChanged    = "ssh_host_key_changed"
	// sshCodeJSONRequiresPrint refuses --json on a run: the envelope describes
	// the invocation --print would show, and a JSON request must never become
	// a reason to start a process (JMS-80).
	sshCodeJSONRequiresPrint = "json_requires_print"
	// sshCodeNoAddress refuses a card reference whose card has recorded no
	// observed address: ssh needs a host, and a card id is not one (R63/S21 §4).
	sshCodeNoAddress = "ssh_no_address"
	// sshCodeKeyPointerMissing is the use-time pointer rule: a file pointer
	// that is not on this machine never reaches ssh. It is model's stable
	// code, spelled once there so `set`, validate and both verbs agree.
	sshCodeKeyPointerMissing = model.KeyPointerMissingCode
)

// The one refusal both ssh and tunnel use when a file pointer is not on this
// machine (model.KeyPointerMissingCode). It runs before the runner, so ssh is
// never handed an -i that cannot work, and it echoes no value: a refusal never
// repeats a flag value (R29.3).
const (
	sshKeyPointerMissingMessage = "the key pointer names a file that is not on this machine"
	sshKeyPointerMissingFix     = "check the pointer path: a leading ~ expands to your home directory and a relative path is resolved under the ~/.james store"
)

// sshCodeKeyPointerNotAPath is the shape rule, the same stable code `set` and
// validate report: a --key value that R23 refuses never becomes an argv, and
// is never silently dropped either.
const sshCodeKeyPointerNotAPath = model.KeyPointerPathCode

// Character sets a target may use. Anything else is refused before an argv is
// built, so no flag value can smuggle an option or a second argv element into
// the command line.
const (
	sshHostCharset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-_:[]%"
	sshUserCharset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-"
)

// sshOptions is the validated input to one ssh argv. It never holds key
// contents: KeyPointer is the resolved path of the one key file the verb was
// given, and an empty KeyPointer means no `-i`.
type sshOptions struct {
	Host       string
	User       string
	Port       int
	KeyPointer string
	Command    string
	HasCommand bool
	TTY        bool
}

// sshArgv builds the exact argv from design.md Decision 7 (T7):
//
//	ssh -o ConnectTimeout=10 -o BatchMode=yes -o StrictHostKeyChecking=accept-new
//	    [-t] -p <port> [-i <key-pointer>] <user>@<host> [command]
//
// Element zero is the fixed program literal. The remote command, when present,
// is one argv element: no shell, no `sh -c` and no string that can be re-split.
func sshArgv(o sshOptions) []string {
	argv := []string{
		sshProgram,
		"-o", "ConnectTimeout=" + strconv.Itoa(sshConnectTimeoutSeconds),
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=accept-new",
	}
	if o.TTY {
		argv = append(argv, "-t")
	}
	argv = append(argv, "-p", strconv.Itoa(o.Port))
	if o.KeyPointer != "" {
		argv = append(argv, "-i", o.KeyPointer)
	}
	target := o.Host
	if o.User != "" {
		target = o.User + "@" + o.Host
	}
	argv = append(argv, target)
	if o.HasCommand {
		argv = append(argv, o.Command)
	}
	return argv
}

// sshDisplayArgv renders an argv as one copyable shell-quoted line: what
// --print shows and what a refusal quotes. Quoting changes nothing about the
// argv that runs; it makes the same bytes re-runnable by a human.
func sshDisplayArgv(argv []string) string {
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		quoted[i] = shellQuote(arg)
	}
	return strings.Join(quoted, " ")
}

// sshEnvelopeFields is the --print --json payload: the exact argv plus the
// resolved target. key_path is the resolved path, never key contents; an empty
// value is the card's "no -i" state.
func sshEnvelopeFields(o sshOptions, argv []string) []output.Field {
	return []output.Field{
		output.Field{Name: "argv", Value: append([]string{}, argv...)},
		output.Field{Name: "host", Value: o.Host},
		output.Field{Name: "port", Value: o.Port},
		output.Field{Name: "user", Value: o.User},
		output.Field{Name: "key_path", Value: o.KeyPointer},
	}
}

// shellQuote wraps an argument in single quotes unless every byte is safe to
// paste unquoted. The single-quote escape is the POSIX `'\”` form, so the
// quoted text always re-splits to exactly one argument.
func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for _, r := range s {
		if !isShellSafe(r) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// isShellSafe reports whether a rune survives a shell word unquoted. `~` and
// `*` are excluded on purpose: unquoted they would be expanded, not passed on.
func isShellSafe(r rune) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		return true
	}
	return strings.ContainsRune("@%+=:,./_-", r)
}

// validIn reports whether s is non-empty and drawn only from charset.
func validIn(s, charset string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !strings.ContainsRune(charset, r) {
			return false
		}
	}
	return true
}

// validHost refuses anything ssh would read as an option, a second argument or
// a shell word.
func validHost(host string) bool {
	return validIn(host, sshHostCharset) && !strings.HasPrefix(host, "-") && len(host) <= 255
}

// validUser keeps the user inside the `user@host` element.
func validUser(user string) bool {
	return validIn(user, sshUserCharset) && !strings.HasPrefix(user, "-") && len(user) <= 64
}

// sshHostForRef resolves the positional host argument (R63/S21 §4). A
// reference the store lists is a card, and a card's host is the address it
// observed — never the reference the operator typed, the file stem, the
// display name or a scope value, because ssh would resolve any of those as a
// hostname and connect somewhere unintended. A reference the store does not
// list is a literal host, which is how `james ssh 203.0.113.10` keeps working.
//
// found reports whether ref named a card; host is "" when it did and the card
// records no usable address, which the caller refuses rather than filling in.
// A store that cannot be listed and a reference spread over two cards are
// refusals: both mean the verb cannot tell a host from a card id, and guessing
// is the defect this rule removes.
func sshHostForRef(ref string) (host, cardID string, found bool, refusal *refusalError) {
	home, err := os.UserHomeDir()
	if err != nil {
		// No home, so no store to read: ref can only be a literal host.
		return "", "", false, nil
	}
	root := filepath.Join(home, model.StoreDirName)
	cards, problem := indexStoreCards(root)
	if problem != nil {
		return "", "", true, &refusalError{Code: problem.Code, Message: problem.Message, Fix: problem.Fix}
	}
	hit, _, err := resolve.CardRef(ref, cards)
	if err != nil {
		var ambiguous *resolve.AmbiguousError
		if errors.As(err, &ambiguous) {
			return "", "", true, &refusalError{
				Code:    ambiguousCardCode,
				Message: ambiguous.Error(),
				Fix:     "address the card by its immutable id (james list --json), then run the command again",
			}
		}
		return "", "", false, nil
	}
	cardID = strings.TrimSpace(hit.ID)
	if cardID == "" {
		cardID = strings.TrimSuffix(filepath.Base(hit.Path), filepath.Ext(hit.Path))
	}
	data, readErr := os.ReadFile(filepath.Join(root, filepath.FromSlash(hit.Path)))
	if readErr != nil {
		return "", cardID, true, nil
	}
	var card model.Card
	if _, findings := yamlio.Decode(hit.Path, data, &card); len(findings) != 0 {
		// A card that does not decode cannot say where the machine is.
		return "", cardID, true, nil
	}
	return strings.TrimSpace(card.Observed.Address), cardID, true, nil
}

// keyPointerForArgv turns one --key value into the exact argv element it must
// become, and asks the one R23 rule whether it may become one at all.
// `model.IsKeyPointerPath` is that rule: a value it refuses is not a key pointer
// (the caller refuses it), and a value it accepts is always a file reference.
// That is the whole invariant — the accepted set and the `-i` set are the same
// set — so a shape cannot pass the validator and then vanish from the argv.
//
// Resolution happens here, at argv-build time. A home-relative pointer expands
// to the owner's home because exec runs no shell (ssh would otherwise receive a
// literal `~`); a relative pointer resolves under the store root, never the
// process working directory, so one card names the same file wherever the CLI
// is run. Nothing is stored expanded, so the card keeps its portable spelling.
//
// present reports whether the resolved file is a regular file on this machine.
// Existence is checked here, at use, and never in `set`: a pointer may name a
// key that arrives later or lives on the remote host.
func keyPointerForArgv(pointer string) (resolved string, accepted, present bool) {
	if pointer == "" {
		// No --key: no -i, and nothing to resolve.
		return "", true, true
	}
	if !model.IsKeyPointerPath(pointer) {
		return "", false, false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	resolved = model.KeyPointerArgv(pointer, home)
	if resolved == "" {
		// No home to resolve against. Never fall back to the working
		// directory: the caller refuses this as a missing pointer.
		return "", true, false
	}
	info, err := os.Stat(resolved)
	return resolved, true, err == nil && info.Mode().IsRegular()
}

// sanitizeSSHStderr reduces a child's stderr to one printable, bounded line.
// It never invents text and never reads a key: ssh reports paths, not key
// contents.
func sanitizeSSHStderr(raw []byte) string {
	text := strings.Map(func(r rune) rune {
		switch r {
		case '\n', '\r', '\t':
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, string(raw))
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return ""
	}
	if runes := []rune(text); len(runes) > sshStderrLimit {
		text = strings.TrimSpace(string(runes[:sshStderrLimit])) + "..."
	}
	return text
}

// sshDenialKind classifies non-zero-exit stderr into one stable refusal code.
// Transport failures never come through here: the runner reports those as an
// error before any exit status exists.
func sshDenialKind(stderr string) string {
	lower := strings.ToLower(stderr)
	switch {
	case strings.Contains(stderr, "REMOTE HOST IDENTIFICATION HAS CHANGED"),
		strings.Contains(lower, "host key verification failed"),
		strings.Contains(lower, "no matching host key"):
		return sshCodeHostKeyChanged
	case strings.Contains(lower, "permission denied"),
		strings.Contains(lower, "too many authentication failures"):
		return sshCodePermissionDenied
	}
	return sshCodeFailed
}

// frontDoorRunner is the one production process seam the ssh and tunnel verbs
// are registered with. It lives beside the verbs rather than as an ExecRunner
// literal in root.go so root.go keeps the line R17's evidence cites.
func frontDoorRunner() runner.Runner {
	return runner.ExecRunner{}
}

// NewSSHVerb builds the verb as the front door registers it: it carries the
// production runner, so a run executes instead of refusing with
// ssh_runner_unavailable. --print still starts nothing because it returns
// before the runner is consulted.
func NewSSHVerb() *cobra.Command {
	return newSSHVerbWith(frontDoorRunner())
}

// newSSHVerbWith builds the verb around an injected runner seam, so tests can
// prove the exact invocation without starting a process. A nil runner is a
// legal value: it makes the verb print-only.
func newSSHVerbWith(r runner.Runner) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ssh [host] [command]",
		Short: "open an explicit ssh session to a host through the system ssh binary",
		// The verb decides what to print: refusals go through the shared
		// printer (one message plus one fix line), never cobra's own dump.
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	cmd.Flags().String("user", "", "remote user (default: ssh's own default)")
	cmd.Flags().String("key", "", "key path (~/… or relative to ~/.james); never key contents")
	cmd.Flags().Int("port", sshDefaultPort, "remote port")
	cmd.Flags().Bool("print", false, "print the exact argv and run nothing")
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope instead of the argv line; requires --print")
	cmd.Flags().Duration("timeout", sshDefaultTimeout, "whole-call timeout")
	cmd.Flags().BoolP("tty", "t", false, "request a TTY (-t); never set by default")

	cmd.RunE = func(c *cobra.Command, args []string) error {
		user, err := c.Flags().GetString("user")
		if err != nil {
			return &verbError{name: sshName, err: err}
		}
		key, err := c.Flags().GetString("key")
		if err != nil {
			return &verbError{name: sshName, err: err}
		}
		port, err := c.Flags().GetInt("port")
		if err != nil {
			return &verbError{name: sshName, err: err}
		}
		printOnly, err := c.Flags().GetBool("print")
		if err != nil {
			return &verbError{name: sshName, err: err}
		}
		jsonOut, err := c.Flags().GetBool("json")
		if err != nil {
			return &verbError{name: sshName, err: err}
		}
		tty, err := c.Flags().GetBool("tty")
		if err != nil {
			return &verbError{name: sshName, err: err}
		}
		timeout, err := c.Flags().GetDuration("timeout")
		if err != nil {
			return &verbError{name: sshName, err: err}
		}

		// One refusal path for this text-only verb: the shared refusalError, so a
		// refused run never looks like a successful run.
		refuse := func(code, message, fix string) error {
			return &verbError{name: sshName, err: &refusalError{Code: code, Message: message, Fix: fix}}
		}

		// A JSON envelope exists only for the invocation --print shows. A
		// --json run refuses here, before any argv is built or key is
		// stat'ed, so the flag can never turn into a process start.
		if jsonOut && !printOnly {
			return refuse(sshCodeJSONRequiresPrint,
				"--json prints the resolved invocation; it does not run ssh",
				"add --print to print the envelope, or drop --json to run ssh")
		}

		// Refusal text never echoes a flag value: a user-supplied token in
		// --key, --user or the command must not reappear in a report
		// (R29.3, assert:no_secret_in_argv).
		if len(args) == 0 || len(args) > 2 {
			return refuse(sshCodeUsage,
				"ssh needs a host and at most one remote command",
				"run 'james ssh [host] [command]'")
		}
		// The host position is a card's observed address, or a literal host.
		// A card reference is resolved here, before any argv exists, so the
		// card id can never be rendered where ssh expects a host (R63/S21 §4).
		cardHost, cardID, isCard, cardRefusal := sshHostForRef(args[0])
		if cardRefusal != nil {
			return &verbError{name: sshName, err: cardRefusal}
		}
		host := args[0]
		if isCard {
			host = cardHost
		}
		if isCard && host == "" {
			return refuse(sshCodeNoAddress,
				fmt.Sprintf("card %q has recorded no address, so ssh has no host to connect to", cardID),
				"run 'james observe "+cardID+" address=<value>' with the machine's address, then retry")
		}

		opts := sshOptions{Host: host, User: user, Port: port, KeyPointer: key, TTY: tty}
		if len(args) == 2 {
			opts.Command, opts.HasCommand = args[1], true
		}

		if !validHost(opts.Host) {
			if isCard {
				return refuse(sshCodeInvalidTarget,
					fmt.Sprintf("card %q records an address ssh cannot use as a host", cardID),
					"run 'james observe "+cardID+" address=<value>' with the machine's address, then retry")
			}
			return refuse(sshCodeInvalidTarget,
				"ssh needs a plain host name or address",
				"pass the host as it appears in the card, with no flags, spaces or leading '-'")
		}
		if user != "" && !validUser(user) {
			return refuse(sshCodeInvalidTarget,
				"ssh --user needs a plain user name",
				"pass the remote user without spaces, '@' or a leading '-'")
		}
		if port < 1 || port > 65535 {
			return refuse(sshCodeUsage,
				"ssh --port must be between 1 and 65535",
				"run 'james ssh <host> --port <port>' with a valid port")
		}
		if timeout <= 0 {
			return refuse(sshCodeUsage,
				"ssh --timeout must be a positive duration",
				"run 'james ssh <host> --timeout 60s'")
		}
		if strings.ContainsRune(opts.Command, 0) {
			return refuse(sshCodeInvalidTarget,
				"ssh command cannot contain a NUL byte",
				"quote the remote command as one shell word and retry")
		}
		// A key pointer is a path, never key contents: a newline or NUL
		// means somebody passed key material, and a credential-shaped value
		// is refused by the same guard `set` uses (R23.3, R29.3). Neither is
		// echoed.
		if strings.ContainsAny(key, "\x00\n\r") || adapter.SecretShaped(key) {
			return refuse(sshCodeInvalidTarget,
				"ssh --key takes a key path, never key contents",
				"pass the path to the private key, such as ~/.ssh/id_ed25519")
		}

		// The pointer becomes an argv element here, through the one R23
		// rule: every accepted shape becomes `-i` with the resolved path.
		// A value that rule refuses is refused here, never dropped, because
		// an ssh that silently runs without -i is the bug this closes.
		resolved, keyAccepted, keyPresent := keyPointerForArgv(key)
		if !keyAccepted {
			return refuse(sshCodeKeyPointerNotAPath,
				"ssh --key must be a relative or ~/-relative key path",
				"pass keys/<name>.pem (resolved under ~/.james) or ~/.ssh/<name>; an absolute path and key contents are refused")
		}
		opts.KeyPointer = resolved
		argv := sshArgv(opts)
		display := sshDisplayArgv(argv)

		// --print is the non-interactive front door: it shows the exact argv
		// and never calls the runner, so it works with a nil runner and with
		// no card behind the argument. It prints the expanded path, because
		// that is what would run, and it stats no key file: a printed plan is
		// not a run. The card read above is the only store access, and it is
		// what keeps a card id out of the host position.
		if printOnly {
			if jsonOut {
				return emitEnvelope(c, sshName, true, nil, ExitOK, sshEnvelopeFields(opts, argv)...)
			}
			fmt.Fprintln(c.OutOrStdout(), display)
			return nil
		}

		// A run refuses a pointer file that is not there before any process
		// starts: ssh with a bad -i would fail with a message that blames the
		// login, not the path.
		if opts.KeyPointer != "" && !keyPresent {
			return refuse(sshCodeKeyPointerMissing,
				sshKeyPointerMissingMessage, sshKeyPointerMissingFix)
		}

		if r == nil {
			return refuse(sshCodeRunnerUnavailable,
				"ssh is not wired to a runner in this build",
				"run 'james ssh --print' to show the argv, or use a build that registers the ssh runner")
		}

		res, runErr := r.Run(context.Background(), runner.Invocation{
			Program: sshProgram,
			// Args is the argv after the program: the runner supplies
			// element zero itself, and it is the fixed literal above.
			Args:    argv[1:],
			Timeout: timeout,
		})
		if runErr != nil {
			// The runner error is not echoed: it can name environment or
			// filesystem detail. Only the fixed program is named.
			return refuse(sshCodeExecFailed,
				"ssh could not start through the runner",
				"check that the system ssh binary is installed and on PATH")
		}
		if res.RC != 0 {
			stderr := sanitizeSSHStderr(res.Stderr)
			switch sshDenialKind(stderr) {
			case sshCodeHostKeyChanged:
				host := opts.Host
				if len(host) > sshHostPrintLimit {
					host = "the target host"
				}
				return refuse(sshCodeHostKeyChanged,
					"ssh refused the host key for "+host,
					"verify the host, then run 'ssh-keygen -R "+host+"' and connect again")
			case sshCodePermissionDenied:
				return refuse(sshCodePermissionDenied,
					"ssh was denied by the remote host: "+stderr,
					"check the key or agent that ssh offers, then retry")
			}
			message := fmt.Sprintf("ssh exited with rc %d", res.RC)
			if stderr != "" {
				message += ": " + stderr
			}
			return refuse(sshCodeFailed, message,
				"run 'james ssh --print' to inspect the exact argv")
		}

		// Success passes the child's streams through unchanged: ssh's
		// output is the answer, so the verb adds no wrapper of its own.
		if len(res.Stdout) > 0 {
			if _, err := c.OutOrStdout().Write(res.Stdout); err != nil {
				return &verbError{name: sshName, err: err}
			}
		}
		if len(res.Stderr) > 0 {
			if _, err := c.ErrOrStderr().Write(res.Stderr); err != nil {
				return &verbError{name: sshName, err: err}
			}
		}
		return nil
	}
	return cmd
}
