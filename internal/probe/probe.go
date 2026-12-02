// Package probe builds watch-probe argv and parses probe output. It is pure:
// no process launch, network, clock, file or stdout I/O, no shell string and no
// package-level mutable state. Execution belongs to the one seam,
// internal/runner; a caller passes Command.Program and Command.Args to a
// runner.Invocation. All probes travel over the already allowlisted ssh verb,
// so R19's "exactly one os/exec importer" rule stays intact and no new program
// joins the runner allowlist.
package probe

import (
	"errors"
	"path/filepath"
	"strconv"
	"strings"
)

// Program is the fixed program every watch probe uses. It is a literal so no
// card value can select a binary.
const Program = "ssh"

// Errors are stable, value-shaped refusals: they never echo caller text.
var (
	ErrInvalidTarget = errors.New("probe: watch target needs a login user, an address and a valid port")
	ErrInvalidPath   = errors.New("probe: watched path is empty or contains a newline")
)

// Target is the SSH destination. User and Address come from the card's
// declared login_user and observed address, Port from declared.port.
type Target struct {
	User    string
	Address string
	Port    int
}

// Command is one argv list and its fixed program. No field is a shell string.
type Command struct {
	Program string
	Args    []string
}

// Valid reports whether target can be used without inventing a destination.
func (t Target) Valid() bool {
	if strings.TrimSpace(t.User) == "" || strings.TrimSpace(t.Address) == "" {
		return false
	}
	return t.Port == 0 || (t.Port >= 1 && t.Port <= 65535)
}

// baseArgs is the common fixed ssh prefix: non-interactive, deadline-bounded,
// no remote shell string. The remote program follows the destination as
// separate argv elements.
func baseArgs(t Target) []string {
	args := []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=5"}
	if t.Port != 0 {
		args = append(args, "-p", strconv.Itoa(t.Port))
	}
	return append(args, t.User+"@"+t.Address)
}

// Processes builds `ssh <target> ps -eo comm=,args=`. The output is parsed by
// ParseProcesses; a match is never inferred from a denial.
func Processes(t Target) (Command, error) {
	if !t.Valid() {
		return Command{}, ErrInvalidTarget
	}
	return Command{Program: Program, Args: append(baseArgs(t), "ps", "-eo", "comm=,args=")}, nil
}

// NewestFile builds `ssh <target> stat -c %Y -- <path>`. stat's %Y is the
// modification time in whole seconds; the caller compares the newest of the
// watched paths against the declared freshness window. The path is one argv
// element, so spaces in it are data, not shell syntax.
func NewestFile(t Target, path string) (Command, error) {
	if !t.Valid() {
		return Command{}, ErrInvalidTarget
	}
	if strings.TrimSpace(path) == "" || strings.ContainsAny(path, "\r\n") {
		return Command{}, ErrInvalidPath
	}
	args := append(baseArgs(t), "stat", "-c", "%Y", "--", path)
	return Command{Program: Program, Args: args}, nil
}

// ParseProcesses turns one non-empty ps line into one process entry. Lines are
// returned verbatim (trimmed of outer whitespace): a matcher checks whole
// command tokens, so a substring of a denial message can never match.
func ParseProcesses(out []byte) []string {
	var lines []string
	for _, line := range strings.Split(string(out), "\n") {
		if text := strings.TrimSpace(line); text != "" {
			lines = append(lines, text)
		}
	}
	return lines
}

// MatchesProcess reports whether matcher names a command token on any ps
// line. A matcher may be a full path; its base name is compared too.
func MatchesProcess(lines []string, matcher string) bool {
	matcher = strings.TrimSpace(matcher)
	if matcher == "" {
		return false
	}
	base := filepath.Base(matcher)
	for _, line := range lines {
		for _, token := range strings.Fields(line) {
			if token == matcher || filepath.Base(token) == base {
				return true
			}
		}
	}
	return false
}

// ParseMTime parses one stat %Y value. Negative or non-numeric output is
// refused: a probe that cannot be read yields UNKNOWN, never a fresh stamp.
func ParseMTime(out []byte) (int64, bool) {
	text := strings.TrimSpace(string(out))
	seconds, err := strconv.ParseInt(text, 10, 64)
	if err != nil || seconds < 0 {
		return 0, false
	}
	return seconds, true
}

// NewestMTime returns the largest of several parsed stat outputs. One
// unparsable output refuses the whole set, so a broken probe cannot make a
// watched path look fresh by omission.
func NewestMTime(outputs ...[]byte) (int64, bool) {
	var newest int64
	for _, out := range outputs {
		seconds, ok := ParseMTime(out)
		if !ok {
			return 0, false
		}
		if seconds > newest {
			newest = seconds
		}
	}
	return newest, true
}
