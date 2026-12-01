package james

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/validate"
)

// validateName is the verb name used in envelopes and diagnostics.
const validateName = "validate"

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

		findings := validate.Files(args)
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
