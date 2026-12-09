// Hints come from the registry (R60/S21 §1).
//
// A hint is a `james` invocation a surface prints for the operator to run. It is
// built from a command path and flags, then resolved against the same cobra
// tree the binary dispatches from, so a hint can never name a verb or a flag
// the build does not offer. hintVariants enumerates every hint this layer can
// render, which is what the R60.2 test walks.
//
// A literal hint is the defect R60 exists to remove: v1.7.0 printed
// `james catalog price-probe` for every fixture-priced card, and no such verb
// exists - the operator's copy of that line exited 2 with
// `unknown flag: --region`.
package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/status"
)

// hintFlag is one flag a hint shows, with the value the operator replaces. An
// empty value renders a bare flag (the boolean form).
type hintFlag struct {
	Name  string
	Value string
}

// hint is one rendered `james` invocation. Build it with newHint; the zero
// value would render a bare "james".
type hint struct {
	path  []string
	args  []string
	flags []hintFlag
}

// newHint starts a hint at a command path below `james`. Nothing here validates
// the path: resolveHint does, against the real tree, so a wrong verb is a failed
// test rather than a printed instruction.
func newHint(path ...string) hint {
	return hint{path: append([]string(nil), path...)}
}

// withArgs appends positional arguments, in the order the verb expects them.
func (h hint) withArgs(args ...string) hint {
	h.args = append(h.args, args...)
	h.flags = append([]hintFlag(nil), h.flags...)
	return h
}

// withFlag appends one declared flag. A value in angle brackets is a
// placeholder the operator replaces; "" renders the bare boolean form.
func (h hint) withFlag(name, value string) hint {
	h.args = append([]string(nil), h.args...)
	h.flags = append(append([]hintFlag(nil), h.flags...), hintFlag{Name: name, Value: value})
	return h
}

// String renders the invocation the operator reads:
// `james <path> <args> --flag value`.
func (h hint) String() string {
	parts := make([]string, 0, 1+len(h.path)+len(h.args)+2*len(h.flags))
	parts = append(parts, "james")
	parts = append(parts, h.path...)
	parts = append(parts, h.args...)
	for _, flag := range h.flags {
		parts = append(parts, "--"+flag.Name)
		if flag.Value != "" {
			parts = append(parts, flag.Value)
		}
	}
	return strings.Join(parts, " ")
}

// resolve checks this hint against root: the command path must exist and every
// flag must be one that command declares.
func (h hint) resolve(root *cobra.Command) error {
	_, err := resolveHint(root, h.String())
	return err
}

// resolveHint walks a rendered `james …` string against the command tree. The
// leading tokens name the longest existing command path; every `--flag` after
// it must be declared by that command (its own flags or an inherited persistent
// one). Positional arguments are not arity-checked: the contract is about the
// verb path and the flags.
func resolveHint(root *cobra.Command, text string) (*cobra.Command, error) {
	if root == nil {
		return nil, fmt.Errorf("hint %q: no command tree to resolve against", text)
	}
	tokens, err := hintTokens(text)
	if err != nil {
		return nil, fmt.Errorf("hint %q: %w", text, err)
	}
	if len(tokens) == 0 || tokens[0] != root.Name() {
		return nil, fmt.Errorf("hint %q: does not start with %q", text, root.Name())
	}
	cmd, rest := root, tokens[1:]
	for len(rest) != 0 && !strings.HasPrefix(rest[0], "-") {
		child := childNamed(cmd, rest[0])
		if child == nil {
			// A token where a subcommand could stand, on a command that has
			// subcommands, is an unknown verb - never a positional argument:
			// `james catalog price-probe` names nothing the catalog offers.
			if cmd.HasSubCommands() {
				return nil, fmt.Errorf("hint %q: %q is not a command of %q", text, rest[0], cmd.CommandPath())
			}
			break
		}
		cmd, rest = child, rest[1:]
	}
	if cmd == root {
		return nil, fmt.Errorf("hint %q: names no verb", text)
	}
	for i := 0; i < len(rest); i++ {
		if !strings.HasPrefix(rest[i], "--") {
			continue
		}
		name, inline := strings.TrimPrefix(rest[i], "--"), false
		if split := strings.Index(name, "="); split >= 0 {
			name, inline = name[:split], true
		}
		if name == "" {
			return nil, fmt.Errorf("hint %q: bare --", text)
		}
		flag := cmd.Flag(name)
		if flag == nil {
			return nil, fmt.Errorf("hint %q: %q declares no --%s", text, cmd.CommandPath(), name)
		}
		if inline || flag.Value.Type() == "bool" || flag.NoOptDefVal != "" {
			continue
		}
		if i+1 >= len(rest) {
			return nil, fmt.Errorf("hint %q: --%s has no value", text, name)
		}
		i++ // the value token
	}
	return cmd, nil
}

// childNamed is the registry lookup for one path segment: a subcommand's own
// name or one of its aliases.
func childNamed(cmd *cobra.Command, name string) *cobra.Command {
	for _, child := range cmd.Commands() {
		if child.Name() == name {
			return child
		}
		for _, alias := range child.Aliases {
			if alias == name {
				return child
			}
		}
	}
	return nil
}

// hintTokens splits a rendered hint on unquoted whitespace, so a flag value the
// hint quotes (`--how "<command>"`) stays one token.
func hintTokens(text string) ([]string, error) {
	var (
		tokens  []string
		current strings.Builder
		quoted  bool
		started bool
	)
	for _, r := range text {
		switch {
		case r == '"':
			quoted = !quoted
			started = true
		case (r == ' ' || r == '\t') && !quoted:
			if started {
				tokens = append(tokens, current.String())
				current.Reset()
				started = false
			}
		default:
			current.WriteRune(r)
			started = true
		}
	}
	if quoted {
		return nil, fmt.Errorf("unterminated quote")
	}
	if started {
		tokens = append(tokens, current.String())
	}
	return tokens, nil
}

// hintVariants enumerates every hint the command layer can render, with the
// parameter combinations that change its tokens (which component, whether the
// card carries a spec id and a region). Production renders these same families
// through the same constructors, so the R60.2 test walks the strings the binary
// prints rather than a second, hand-kept list.
func hintVariants() []hint {
	cards := []model.Card{
		// Instance spec and region: --hourly and --region.
		{ID: "card-1", Observed: model.ObservedFields{Size: "t4g.micro"}, Scope: &model.Scope{Region: "us-east-1"}},
		// No observed size: the card id stands in for the spec id.
		{ID: "card-1", Scope: &model.Scope{Region: "us-east-1"}},
		// Declared volume type, no region: --per-gb-month only.
		{ID: "card-1", Declared: model.DeclaredFields{VolumeType: "gp3"}},
		// Neither value: both placeholder spellings, no region.
		{ID: ""},
	}
	out := make([]hint, 0, len(cards)*2+1)
	for _, card := range cards {
		for _, component := range []string{status.ComponentInstance, status.ComponentStorage} {
			out = append(out, priceFixHint(card, component))
		}
	}
	return append(out, draftImageHint())
}

// draftImageHint is the `image: not recorded` hint on the status draft row: the
// verb and flags that record an image are the ones `catalog set-image`
// declares.
func draftImageHint() hint {
	return newHint("catalog", "set-image").
		withFlag("region", "<region>").
		withFlag("arch", "<arch>").
		withFlag("ami", "<id>").
		withFlag("how", `"<command>"`)
}
