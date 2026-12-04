package cmd

import (
	"fmt"
	"os"
	"sort"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/validate"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// validateName is the verb name used in envelopes and diagnostics.
const validateName = "validate"

// pointerFindings applies the three R23 value rules the embedded schema cannot
// express in its pattern/enum/required engine: the port range, the
// relative-pointer shape of key_pointer and the credential shape of
// key_pointer. The rules themselves live in model and in the setters' own
// predicate, so `set` and `validate` cannot drift. A file that already failed
// strict decoding is left to validate.File's own finding instead of being
// judged twice.
func pointerFindings(paths []string) []model.Finding {
	var out []model.Finding
	for _, path := range paths {
		if validate.IsConfigPath(path) {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		// A typed R22 derived value is refused even though strict decoding
		// rejects the document: report the stable ownership code alongside
		// the structural finding, as check does for the older A5 fields.
		front, _, split := yamlio.Split(path, data)
		if len(split) == 0 {
			var doc map[string]any
			if yaml.Unmarshal(front, &doc) == nil && doc != nil {
				out = append(out, typedDerivedFindings(path, doc)...)
			}
		}
		var card model.Card
		if _, strict := yamlio.Decode(path, data, &card); len(strict) != 0 {
			continue
		}
		// `new` renders port 0 as its unset default (renderCard), and the
		// offline round trip requires a fresh card to validate. So 0 is
		// "not configured" here; `set` still refuses it with the stable
		// range code. Every other out-of-range value is malformed.
		if port := card.Declared.Port; port != 0 && !model.ValidPort(port) {
			out = append(out, model.Finding{
				Code: model.PortRangeCode, Severity: model.SeverityError, Card: path,
				Field:   "declared.port",
				Message: fmt.Sprintf("port %d is outside the range 1-65535", port),
				Fix:     "use a port from 1 to 65535 with 'james set <card> port=<value>'",
			})
		}
		out = append(out, workloadFindings(path, &card)...)
		if pointer := card.Declared.KeyPointer; pointer != "" {
			// Read-side R23.3: the setters' credential predicate decides what
			// may be stored, so `validate` applies the same one here. A card
			// that already carries such a value is reported so the owner can
			// fix it, but it still renders in list/show, which never run this
			// pass: the finding is actionable, not a read-time hard error.
			if found := keyPointerCredentialFinding(path, pointer); found != nil {
				out = append(out, *found)
			}
			if !model.IsKeyPointerPath(pointer) {
				out = append(out, model.Finding{
					Code: model.KeyPointerPathCode, Severity: model.SeverityError, Card: path,
					Field: "declared.key_pointer",
					// Fixed text: this pass can refuse a value that is key
					// material, so the shape finding never echoes it either.
					Message: "the key pointer is not a store-relative or home-relative path",
					Fix:     "use a store-relative path (keys/id_ed25519, resolved under ~/.james) or a home-relative one (~/.ssh/id_ed25519), never an absolute path or key content",
				})
			}
		}
	}
	return out
}

// workloadFindings reports the R38 rules a card can violate on its own:
// the scalar/collection conflict, a workload name outside the S9 §3 shape, and
// two entries with one name. Names are visited in sorted order so two runs over
// one card print the same findings in the same order (a map has none).
func workloadFindings(path string, card *model.Card) []model.Finding {
	var out []model.Finding
	for _, pair := range model.BuildConflicts(card) {
		out = append(out, model.WorkloadsConflictFinding(path, pair[0], pair[1]))
	}
	seen := make(map[string]bool, len(card.Observed.Workloads))
	for _, workload := range card.Observed.Workloads {
		if !model.ValidWorkloadName(workload.Name) {
			out = append(out, model.WorkloadNameFinding(path, "observed.workloads", workload.Name))
		}
		if seen[workload.Name] {
			out = append(out, model.WorkloadDuplicateFinding(path, workload.Name))
			continue
		}
		seen[workload.Name] = true
	}
	names := make([]string, 0, len(card.Declared.DesiredBuilds))
	for name := range card.Declared.DesiredBuilds {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !model.ValidWorkloadName(name) {
			out = append(out, model.WorkloadNameFinding(path, "declared.desired_builds", name))
		}
	}
	return out
}

// keyPointerCredentialFinding is the read side of R23.3. It uses the one
// composed predicate in internal/model (key material, inline assignments and
// provider tokens, all warned through the loader too), so a value `set`
// refuses is exactly the value this pass reports. The message and fix are
// fixed text and never echo the value, because the value may be the credential
// itself.
func keyPointerCredentialFinding(path, pointer string) *model.Finding {
	if !model.CredentialShaped(pointer) {
		return nil
	}
	return &model.Finding{
		Code: adapter.SecretValueCode, Severity: model.SeverityError, Card: path,
		Field:   "declared.key_pointer",
		Message: "a credential value is refused in key_pointer; a card names a key file, never a key, token or password",
		Fix:     "replace it with a store-relative path (keys/id_ed25519, resolved under ~/.james) or a home-relative one (~/.ssh/id_ed25519)",
	}
}

// typedDerivedFindings reports every typed R22 derived value at the document
// root or in a declared/observed section. A derived value is computed on read
// and must never be stored, even when an author hand-edits the card.
func typedDerivedFindings(path string, doc map[string]any) []model.Finding {
	var out []model.Finding
	for _, name := range model.R22DerivedFields() {
		if _, present := doc[name]; present {
			out = append(out, model.R22DerivedFinding(path, name, name))
		}
		for _, section := range []string{"declared", "observed"} {
			if m, ok := doc[section].(map[string]any); ok {
				if _, present := m[name]; present {
					out = append(out, model.R22DerivedFinding(path, section+"."+name, name))
				}
			}
		}
	}
	return out
}

// sortFindings keeps the combined output deterministic: validate.Files is
// already sorted, and the R23 findings must interleave in the same order.
func sortFindings(findings []model.Finding) {
	sort.SliceStable(findings, func(i, j int) bool {
		a, b := findings[i], findings[j]
		if a.Card != b.Card {
			return a.Card < b.Card
		}
		if a.Field != b.Field {
			return a.Field < b.Field
		}
		if a.Code != b.Code {
			return a.Code < b.Code
		}
		if a.Message != b.Message {
			return a.Message < b.Message
		}
		return a.Fix < b.Fix
	})
}

// NewValidateVerb builds the validate command with the JMS-3 verb pattern:
// an injected-writer cobra command, a single versioned JSON envelope and the
// A7 exit map. It is exported so the root command can register it without a
// second root being built here.
func NewValidateVerb() *cobra.Command {
	cmd := &cobra.Command{Use: validateName, Short: "check cards against their schemas"}
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope")
	cmd.Flags().String("format", "", "output format: text or json")
	cmd.RunE = func(c *cobra.Command, args []string) error {
		jsonFlag, err := c.Flags().GetBool("json")
		if err != nil {
			return &verbError{name: validateName, err: err}
		}
		format, err := c.Flags().GetString("format")
		if err != nil {
			return &verbError{name: validateName, err: err}
		}
		asJSON := jsonFlag || format == "json"

		// A refusal is one envelope on --json (no stderr) and the shared
		// refusalError on text, exactly like the other read verbs.
		refuse := func(code, message, fix string) error {
			refusal := &refusalError{Code: code, Message: message, Fix: fix}
			if !asJSON {
				return &verbError{name: validateName, err: refusal}
			}
			line, err := output.BuildEnvelope(validateName, false, output.Finding{
				Code: refusal.Code, Message: refusal.Message, Fix: refusal.Fix,
			})
			if err != nil {
				return &verbError{name: validateName, err: err}
			}
			fmt.Fprintln(c.OutOrStdout(), string(line))
			return &verbError{name: validateName, err: &exitStatus{code: ExitFindings}}
		}

		if len(args) == 0 {
			return refuse("no_paths",
				"validate needs at least one card or config path",
				"run 'james validate <path> [<path> ...]'")
		}
		if format != "" && format != "text" && format != "json" {
			return refuse("unsupported_format",
				`validate does not support --format "`+format+`"`,
				"use --format text, --format json or omit --format")
		}

		findings := append(validate.Files(args), pointerFindings(args)...)
		sortFindings(findings)
		errors := 0
		for _, f := range findings {
			if f.Severity == model.SeverityError {
				errors++
			}
		}
		if asJSON {
			var finding any
			if errors != 0 {
				finding = output.Finding{
					Code:    "validation_failed",
					Message: fmt.Sprintf("validate found %d error(s)", errors),
					Fix:     "fix the findings listed in \"findings\" and validate again",
				}
			}
			line, err := output.BuildEnvelope(validateName, errors == 0, finding,
				output.Field{Name: "findings", Value: findings})
			if err != nil {
				return &verbError{name: validateName, err: err}
			}
			fmt.Fprintln(c.OutOrStdout(), string(line))
			if errors != 0 {
				return &verbError{name: validateName, err: &exitStatus{code: ExitFindings}}
			}
			return nil
		}

		for _, f := range findings {
			fmt.Fprintf(c.OutOrStdout(), "%s: %s [%s]: %s\n  fix: %s\n", f.Card, f.Field, f.Code, f.Message, f.Fix)
		}
		if errors != 0 {
			return &verbError{name: validateName, err: &exitStatus{code: ExitFindings}}
		}
		fmt.Fprintf(c.OutOrStdout(), "validate: no findings in %d path(s)\n", len(args))
		return nil
	}
	return cmd
}

// newValidateVerb is the package-local spelling used by root registration.
func newValidateVerb() *cobra.Command { return NewValidateVerb() }
