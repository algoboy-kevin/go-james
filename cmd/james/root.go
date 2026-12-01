package james

import (
	"fmt"
	"io"
	"runtime/debug"
	"strings"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/output"
)

// NewRootCmd builds the james command tree from the verb surface in PRD §10
// and the README table. Every command writes through the injected writers;
// the tree holds no package-level mutable state. SilenceErrors/SilenceUsage
// keep cobra from printing anything the command layer did not choose.
func NewRootCmd(stdout, stderr io.Writer) *cobra.Command {
	root := &cobra.Command{
		Use:           "james",
		Short:         "james - a file-backed ledger for cloud machines",
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.SetIn(strings.NewReader(""))
	root.AddCommand(
		newJSONVerb("adapters", "list the available adapters and their flags", nil),
		newBootstrapVerb("init", "create the ~/.james/ skeleton without overwriting", func(c *cobra.Command) {
			bindString(c, "store", "", "store directory")
			bindBool(c, "dry-run", "preview writes without writing")
			bindBool(c, "yes", "confirm the write")
		}),
		newBootstrapVerb("new", "scaffold one machine card", func(c *cobra.Command) {
			bindString(c, "adapter", "", "adapter name")
			bindBool(c, "dry-run", "preview writes without writing")
		}),
		newJSONVerb("check", "check cards, gates, evidence and staleness", func(c *cobra.Command) {
			bindString(c, "max-age", "", "skip a fresh read below this age")
			bindBool(c, "strict", "treat warnings as findings")
		}),
		newJSONVerb("doctor", "report store health without writing", nil),
		newJSONVerb("list", "print one line per machine card", func(c *cobra.Command) {
			bindString(c, "adapter", "", "adapter name or all")
			bindString(c, "state", "", "filter by state")
		}),
		newJSONVerb("next", "print the next action and its fixed steps", nil),
		newJSONVerb("observe", "record one observed field with a --how source", func(c *cobra.Command) {
			bindString(c, "adapter", "", "adapter name")
			bindString(c, "how", "", "command run or API read")
		}),
		newJSONVerb("set", "change one declared field", nil),
		newJSONVerb("show", "print one card's detail or body", func(c *cobra.Command) {
			bindBool(c, "body", "print the Markdown body")
			bindString(c, "section", "", "print one section")
		}),
		newBootstrapVerb("start", "plan a billed start; apply with --plan and --yes", planFlags),
		newBootstrapVerb("stop", "plan a billed stop; apply with --plan and --yes", planFlags),
		newJSONVerb("status", "print counts, cost, drift, stale cards and next action", func(c *cobra.Command) {
			bindString(c, "adapter", "", "adapter name or all")
		}),
		newJSONVerb("sync", "compare cards with cloud APIs and print proposals", func(c *cobra.Command) {
			bindString(c, "adapter", "", "adapter name or all")
			bindString(c, "account", "", "named credential profile or context")
			bindStringSlice(c, "region", "cloud region or scope; repeatable")
			bindString(c, "max-age", "", "skip a fresh read below this age")
		}),
		newJSONVerb("validate", "check cards against their schemas", func(c *cobra.Command) {
			bindString(c, "format", "", "output format")
		}),
		newVersionCmd(),
	)
	root.InitDefaultHelpFlag()
	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()
	return root
}

// bootstrapRefusal is the single refusal text at bootstrap. No store, schema,
// adapter or plan model exists yet (later cards own them), so every verb that
// would touch one refuses with a stable code and a fix line.
func bootstrapRefusal(name string) *refusalError {
	return &refusalError{
		Code:    "not_implemented",
		Message: name + " is not implemented in this bootstrap",
		Fix:     "use a build that implements " + name,
	}
}

// newJSONVerb builds a read verb whose --json output can only come from
// output.BuildEnvelope. The text path returns the same refusal to the shared
// error printer, so the two surfaces cannot disagree.
func newJSONVerb(name, short string, bind func(*cobra.Command)) *cobra.Command {
	cmd := &cobra.Command{Use: name, Short: short}
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope")
	if bind != nil {
		bind(cmd)
	}
	cmd.RunE = func(c *cobra.Command, args []string) error {
		json, err := c.Flags().GetBool("json")
		if err != nil {
			return &verbError{name: name, err: err}
		}
		refusal := bootstrapRefusal(name)
		if !json {
			return &verbError{name: name, err: refusal}
		}
		line, err := output.BuildEnvelope(name, false, output.Finding{
			Code:    refusal.Code,
			Message: refusal.Message,
			Fix:     refusal.Fix,
		})
		if err != nil {
			return &verbError{name: name, err: err}
		}
		fmt.Fprintln(c.OutOrStdout(), string(line))
		// Diagnostics are on stdout already: reportError must stay silent.
		return &verbError{name: name, err: &exitStatus{code: ExitFindings}}
	}
	return cmd
}

// newBootstrapVerb builds a write verb. The README gives these no --json, so
// pflag rejects one with exit 2 rather than silently accepting a foreign flag.
func newBootstrapVerb(name, short string, bind func(*cobra.Command)) *cobra.Command {
	cmd := &cobra.Command{Use: name, Short: short}
	if bind != nil {
		bind(cmd)
	}
	cmd.RunE = func(c *cobra.Command, args []string) error {
		return &verbError{name: name, err: bootstrapRefusal(name)}
	}
	return cmd
}

func planFlags(c *cobra.Command) {
	bindString(c, "plan", "", "exact plan id printed by the plan step")
	bindBool(c, "yes", "confirm the printed plan")
}

func newVersionCmd() *cobra.Command {
	const name = "version"
	cmd := &cobra.Command{Use: name, Short: "print the version"}
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope")
	cmd.RunE = func(c *cobra.Command, args []string) error {
		v := buildVersion()
		json, err := c.Flags().GetBool("json")
		if err != nil {
			return &verbError{name: name, err: err}
		}
		if json {
			line, err := output.BuildEnvelope(name, true, nil, output.Field{Name: "version", Value: v})
			if err != nil {
				return &verbError{name: name, err: err}
			}
			fmt.Fprintln(c.OutOrStdout(), string(line))
			return nil
		}
		fmt.Fprintf(c.OutOrStdout(), "james %s\n", v)
		return nil
	}
	return cmd
}

// buildVersion reports build metadata; it never invents a release number
// (D11 is still open).
func buildVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}

func bindString(c *cobra.Command, name, def, help string) {
	c.Flags().String(name, def, help)
}

func bindBool(c *cobra.Command, name, help string) {
	c.Flags().Bool(name, false, help)
}

func bindStringSlice(c *cobra.Command, name, help string) {
	c.Flags().StringSlice(name, nil, help)
}
