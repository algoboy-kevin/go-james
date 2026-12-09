package cmd

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/version"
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
	// R50.5: strict price mode is a root/persistent switch so every read verb
	// and check see the same answer. It withholds fixture-backed figures as "?"
	// and turns them into findings; it never changes another exit code.
	root.PersistentFlags().Bool(strictPricesFlag, false, "withhold every fixture-backed price as ? (same as JAMES_PRICE_STRICT=1)")
	root.AddCommand(
		newAdaptersVerb(),
		newInitVerb(),
		newNewVerb(),
		newCheckVerb(),
		newDoctorVerb(),
		newExportVerb(),
		newListVerb(),
		newNextVerb(),
		// observe is registered with the real store sink: a nil sink here
		// would print the success line and persist nothing (JMS-32).
		NewObserveVerb(NewFileObserveSink()),
		NewSetVerb(),
		newShowVerb(),
		newSyncVerb(),
		NewDestroyVerb(),
		// ssh and tunnel execute through the one production runner (JMS-69):
		// the runnerless constructors would make the shipped binary refuse.
		newSSHVerbWith(frontDoorRunner()),
		newTunnelVerbWith(frontDoorRunner()),
		newStartVerb(),
		newStopVerb(),
		newStatusVerb(),
		newValidateVerb(),
		newVersionCmd(),
		// adopt is registered with the production reader and the no-clobber
		// writer: a nil read here would refuse every instance (JMS-54).
		NewAdoptVerb(),
		// import-ops reads the frozen ops store through the process seam and
		// writes through the same no-clobber writer (JMS-57). It is appended
		// after adopt on purpose: every registration above keeps the line
		// numbers its requirement evidence cites.
		NewImportOpsVerb(),
		// The offline catalog group (JMS-60) is appended after import-ops so
		// every registration above keeps the line numbers its evidence cites.
		NewCatalogVerb(),
		// The machine-readable plan verb (JMS-80) is appended last for the
		// same reason: every line above keeps its evidence citation.
		newPlanVerb(),
		// preflight (R53/S17) is appended after plan for the same reason: it
		// asks the S10 probe table before a plan exists, and appending keeps
		// every registration above at the line its evidence cites.
		newPreflightVerb(),
	)
	// cobra installs --help on each command lazily, when that command executes.
	// Install it up front on every command that exists now, so the tree the
	// hint resolver walks is the tree the binary dispatches from: a hint may
	// legitimately point at `james new --help`.
	initHelpFlags(root)
	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()
	return root
}

// initHelpFlags installs cobra's default --help flag on a command and every
// descendant, matching what execute() would do before resolving a hint.
func initHelpFlags(cmd *cobra.Command) {
	cmd.InitDefaultHelpFlag()
	for _, child := range cmd.Commands() {
		initHelpFlags(child)
	}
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
		v := version.Version()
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

func bindString(c *cobra.Command, name, def, help string) {
	c.Flags().String(name, def, help)
}

func bindBool(c *cobra.Command, name, help string) {
	c.Flags().Bool(name, false, help)
}

func bindStringSlice(c *cobra.Command, name, help string) {
	c.Flags().StringSlice(name, nil, help)
}
