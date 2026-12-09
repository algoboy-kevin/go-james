package cmd

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

// tunnelName is the verb name used in diagnostics.
const tunnelName = "tunnel"

// tunnelProgram is the only program this verb asks the runner for, and it is a
// fixed literal: no flag and no argument can choose the binary. The runner's
// allowlist refuses anything else anyway.
const tunnelProgram = "ssh"

// Stable refusal codes. The denial and runner codes are the ssh verb's, on
// purpose: one seam, one vocabulary (ssh.go:41-49). The spec codes are
// tunnel-specific so a refused forward is distinguishable from a refused
// login.
const (
	tunnelCodeInvalidSpec   = "tunnel_invalid_spec"
	tunnelCodeInvalidTarget = "tunnel_invalid_target"
)

// tunnelForwardPattern is the authoritative plugin's SPEC_PATTERN verbatim
// (access.py:19-24): one forward `[BIND:]PORT:HOST:PORT`, where the optional
// bind side is a hostname or address and both ports are 1-5 digits. Go's `$`
// matches end of text only, so a trailing newline cannot slip through the way
// it can with Python's `$` (access.py:41 checks end() separately).
var tunnelForwardPattern = regexp.MustCompile(
	`^([A-Za-z0-9][A-Za-z0-9.-]*:)?[0-9]{1,5}:[A-Za-z0-9][A-Za-z0-9._-]*:[0-9]{1,5}$`,
)

// tunnelLocalPartPattern is the local listen side alone: `[BIND:]PORT`, used
// only when --remote supplies the forward's target.
var tunnelLocalPartPattern = regexp.MustCompile(
	`^([A-Za-z0-9][A-Za-z0-9.-]*:)?[0-9]{1,5}$`,
)

// tunnelRemotePattern is the forward target alone: `HOST:PORT`.
var tunnelRemotePattern = regexp.MustCompile(
	`^[A-Za-z0-9][A-Za-z0-9._-]*:[0-9]{1,5}$`,
)

// tunnelOptions is the validated input to one tunnel argv. It never holds key
// contents: KeyPointer is the resolved path of the one key file the verb was
// given, and an empty KeyPointer means no `-i`.
type tunnelOptions struct {
	Host       string
	User       string
	Port       int
	KeyPointer string
	Forward    string
}

// tunnelArgv builds the exact argv from design.md Decision 7 (T8), reusing the
// authoritative plugin's order (sshrun.py:92-108):
//
//	ssh -o ConnectTimeout=10 -o BatchMode=yes -o StrictHostKeyChecking=accept-new
//	    -N -L <forward> -p <port> [-i <key-pointer>] <user>@<host>
//
// Element zero is the fixed program literal. `-N` is mandatory: a tunnel is
// not a shell, so there is no remote command and no argv element that could be
// re-split. `-L` and its spec are two elements, and the spec itself is one
// validated value, so no flag can inject an option or a second `-L`.
func tunnelArgv(o tunnelOptions) []string {
	argv := []string{
		tunnelProgram,
		"-o", "ConnectTimeout=" + strconv.Itoa(sshConnectTimeoutSeconds),
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=accept-new",
		"-N",
		"-L", o.Forward,
		"-p", strconv.Itoa(o.Port),
	}
	if o.KeyPointer != "" {
		argv = append(argv, "-i", o.KeyPointer)
	}
	target := o.Host
	if o.User != "" {
		target = o.User + "@" + o.Host
	}
	return append(argv, target)
}

// tunnelEnvelopeFields is the --print --json payload: the exact argv, the
// resolved target and the validated -L spec. key_path is the resolved path,
// never key contents; an empty value is the "no -i" state.
func tunnelEnvelopeFields(o tunnelOptions, argv []string) []output.Field {
	return []output.Field{
		output.Field{Name: "argv", Value: append([]string{}, argv...)},
		output.Field{Name: "host", Value: o.Host},
		output.Field{Name: "port", Value: o.Port},
		output.Field{Name: "user", Value: o.User},
		output.Field{Name: "key_path", Value: o.KeyPointer},
		output.Field{Name: "forward", Value: o.Forward},
	}
}

// tunnelPortInRange reads one decimal port and reports whether it is inside
// 1..65535. Anything else (a sign, a space, an empty field) is not a port.
func tunnelPortInRange(field string) bool {
	if field == "" || len(field) > 5 {
		return false
	}
	for _, r := range field {
		if r < '0' || r > '9' {
			return false
		}
	}
	port, err := strconv.Atoi(field)
	return err == nil && port >= 1 && port <= 65535
}

// validTunnelForward reports whether spec is one complete `-L` value.
func validTunnelForward(spec string) bool {
	if !tunnelForwardPattern.MatchString(spec) {
		return false
	}
	tokens := strings.Split(spec, ":")
	if len(tokens) < 3 {
		return false
	}
	return tunnelPortInRange(tokens[len(tokens)-3]) && tunnelPortInRange(tokens[len(tokens)-1])
}

// tunnelForwardSpec composes the single `-L` value. Without --remote, --local
// must already be the complete `[BIND:]PORT:HOST:PORT`. With --remote, --local
// is the listen side alone and --remote is the target that replaces the
// HOST:PORT tail; a --local that already carries a target is refused rather
// than silently overridden, because two sources for one element is ambiguous.
func tunnelForwardSpec(local, remote string) (string, bool) {
	if remote == "" {
		if !validTunnelForward(local) {
			return "", false
		}
		return local, true
	}
	localTokens := strings.Split(local, ":")
	if !tunnelLocalPartPattern.MatchString(local) || !tunnelPortInRange(localTokens[len(localTokens)-1]) {
		return "", false
	}
	remoteTokens := strings.Split(remote, ":")
	if !tunnelRemotePattern.MatchString(remote) || len(remoteTokens) != 2 || !tunnelPortInRange(remoteTokens[1]) {
		return "", false
	}
	spec := local + ":" + remote
	if !validTunnelForward(spec) {
		return "", false
	}
	return spec, true
}

// NewTunnelVerb builds the verb as the front door registers it: it carries the
// production runner, so a run executes instead of refusing with
// ssh_runner_unavailable. --print still starts nothing because it returns
// before the runner is consulted.
func NewTunnelVerb() *cobra.Command {
	return newTunnelVerbWith(frontDoorRunner())
}

// newTunnelVerbWith builds the verb around an injected runner seam, so tests
// can prove the exact invocation without starting a process. A nil runner is a
// legal value: it makes the verb print-only.
func newTunnelVerbWith(r runner.Runner) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tunnel <host>",
		Short: "forward a local port to a host through the system ssh binary (-N -L)",
		Long: "Forward a local port to a host through the system ssh binary.\n\n" +
			"Mapping: 'james tunnel <host> --local [BIND:]PORT:HOST:PORT' runs\n" +
			"  ssh -o ConnectTimeout=10 -o BatchMode=yes -o StrictHostKeyChecking=accept-new\n" +
			"      -N -L <spec> -p <port> [-i <key>] [user@]<host>\n" +
			"always with -N: the child is a tunnel, never a remote shell, so no\n" +
			"command argument is accepted. --remote HOST:PORT lets --local stay\n" +
			"the listen side alone ('--local 15432 --remote db:5432').",
		// The verb decides what to print: refusals go through the shared
		// printer (one message plus one fix line), never cobra's own dump.
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	cmd.Flags().String("local", "", "the forward, as ssh -L spells it: [BIND:]PORT:HOST:PORT")
	cmd.Flags().String("remote", "", "forward target HOST:PORT when --local is only [BIND:]PORT")
	cmd.Flags().String("user", "", "remote user (default: ssh's own default)")
	cmd.Flags().String("key", "", "key path (~/… or relative to ~/.james); never key contents")
	cmd.Flags().Int("port", sshDefaultPort, "ssh port on the remote host")
	cmd.Flags().Bool("print", false, "print the exact argv and run nothing")
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope instead of the argv line; requires --print")
	cmd.Flags().Duration("timeout", sshDefaultTimeout, "whole-call timeout")

	cmd.RunE = func(c *cobra.Command, args []string) error {
		local, err := c.Flags().GetString("local")
		if err != nil {
			return &verbError{name: tunnelName, err: err}
		}
		remote, err := c.Flags().GetString("remote")
		if err != nil {
			return &verbError{name: tunnelName, err: err}
		}
		user, err := c.Flags().GetString("user")
		if err != nil {
			return &verbError{name: tunnelName, err: err}
		}
		key, err := c.Flags().GetString("key")
		if err != nil {
			return &verbError{name: tunnelName, err: err}
		}
		port, err := c.Flags().GetInt("port")
		if err != nil {
			return &verbError{name: tunnelName, err: err}
		}
		printOnly, err := c.Flags().GetBool("print")
		if err != nil {
			return &verbError{name: tunnelName, err: err}
		}
		jsonOut, err := c.Flags().GetBool("json")
		if err != nil {
			return &verbError{name: tunnelName, err: err}
		}
		timeout, err := c.Flags().GetDuration("timeout")
		if err != nil {
			return &verbError{name: tunnelName, err: err}
		}

		// One refusal path for this text-only verb: the shared refusalError,
		// so a refused run never looks like a successful run.
		refuse := func(code, message, fix string) error {
			return &verbError{name: tunnelName, err: &refusalError{Code: code, Message: message, Fix: fix}}
		}

		// A JSON envelope exists only for the invocation --print shows. A
		// --json run refuses here, before any argv is built or key is
		// stat'ed, so the flag can never turn into a process start.
		if jsonOut && !printOnly {
			return refuse(sshCodeJSONRequiresPrint,
				"--json prints the resolved invocation; it does not run ssh",
				"add --print to print the envelope, or drop --json to run the tunnel")
		}

		// The missing forward is refused before anything is built or run: a
		// tunnel without -L would be a plain ssh session.
		if strings.TrimSpace(local) == "" {
			return refuse(sshCodeUsage,
				"tunnel needs --local [BIND:]PORT:HOST:PORT",
				"run 'james tunnel <host> --local 15432:127.0.0.1:5432'")
		}
		// Exactly one positional argument, and it is the ssh host: any further
		// element would be a remote command, which a tunnel never has.
		if len(args) != 1 {
			return refuse(sshCodeUsage,
				"tunnel needs exactly one host and no remote command",
				"run 'james tunnel <host> --local [BIND:]PORT:HOST:PORT'")
		}

		// The target position is a card's observed address, or a literal host
		// (R63/S21 §4). Resolving it here keeps a card id out of the rendered
		// command, where ssh would resolve it as a hostname and reach somewhere
		// unintended.
		cardHost, cardID, isCard, cardRefusal := sshHostForRef(args[0])
		if cardRefusal != nil {
			return &verbError{name: tunnelName, err: cardRefusal}
		}
		host := args[0]
		if isCard {
			host = cardHost
		}
		if isCard && host == "" {
			return refuse(sshCodeNoAddress,
				fmt.Sprintf("card %q has recorded no address, so the tunnel has no host to reach", cardID),
				"run 'james observe "+cardID+" address=<value>' with the machine's address, then retry")
		}

		forward, ok := tunnelForwardSpec(local, remote)
		if !ok {
			return refuse(tunnelCodeInvalidSpec,
				"tunnel --local must be [BIND:]PORT:HOST:PORT with both ports 1-65535",
				"pass one forward such as 15432:127.0.0.1:5432, or '--local 15432 --remote 127.0.0.1:5432'")
		}

		opts := tunnelOptions{Host: host, User: user, Port: port, KeyPointer: key, Forward: forward}
		if !validHost(opts.Host) {
			return refuse(tunnelCodeInvalidTarget,
				"tunnel needs a plain host name or address",
				"pass the host as it appears in the card, with no flags, spaces or leading '-'")
		}
		if user != "" && !validUser(user) {
			return refuse(tunnelCodeInvalidTarget,
				"tunnel --user needs a plain user name",
				"pass the remote user without spaces, '@' or a leading '-'")
		}
		if port < 1 || port > 65535 {
			return refuse(sshCodeUsage,
				"tunnel --port must be between 1 and 65535",
				"run 'james tunnel <host> --local <spec> --port <port>' with a valid port")
		}
		if timeout <= 0 {
			return refuse(sshCodeUsage,
				"tunnel --timeout must be a positive duration",
				"run 'james tunnel <host> --local <spec> --timeout 60s'")
		}
		// A key pointer is a path, never key contents: a newline or NUL means
		// somebody passed key material, and a credential-shaped value is
		// refused by the same guard `set` uses (R23.3, R29.3). Neither is
		// echoed.
		if strings.ContainsAny(key, "\x00\n\r") || adapter.SecretShaped(key) {
			return refuse(tunnelCodeInvalidTarget,
				"tunnel --key takes a key path, never key contents",
				"pass the path to the private key, such as ~/.ssh/id_ed25519")
		}

		// The pointer becomes an argv element here, through the same rule
		// the ssh verb uses: every shape R23 accepts becomes `-i` with the
		// resolved path, and a refused value is refused rather than dropped.
		resolved, keyAccepted, keyPresent := keyPointerForArgv(key)
		if !keyAccepted {
			return refuse(sshCodeKeyPointerNotAPath,
				"tunnel --key must be a relative or ~/-relative key path",
				"pass keys/<name>.pem (resolved under ~/.james) or ~/.ssh/<name>; an absolute path and key contents are refused")
		}
		opts.KeyPointer = resolved
		argv := tunnelArgv(opts)
		display := sshDisplayArgv(argv)

		// --print is the non-interactive front door: it shows the exact argv
		// and never calls the runner, so it works with a nil runner and
		// without a store. It prints the expanded path and stats nothing.
		if printOnly {
			if jsonOut {
				return emitEnvelope(c, tunnelName, true, nil, ExitOK, tunnelEnvelopeFields(opts, argv)...)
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
				"tunnel is not wired to a runner in this build",
				"run 'james tunnel --print' to show the argv, or use a build that registers the ssh runner")
		}

		res, runErr := r.Run(context.Background(), runner.Invocation{
			Program: tunnelProgram,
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
				"run 'james tunnel --print' to inspect the exact argv")
		}

		// Success passes the child's streams through unchanged: ssh's own
		// output is the answer, so the verb adds no wrapper of its own.
		if len(res.Stdout) > 0 {
			if _, err := c.OutOrStdout().Write(res.Stdout); err != nil {
				return &verbError{name: tunnelName, err: err}
			}
		}
		if len(res.Stderr) > 0 {
			if _, err := c.ErrOrStderr().Write(res.Stderr); err != nil {
				return &verbError{name: tunnelName, err: err}
			}
		}
		return nil
	}
	return cmd
}
