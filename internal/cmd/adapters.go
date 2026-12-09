// File adapters.go: the read-only `james adapters` verb (R54, S17 §4).
//
// With no argument it lists the registered providers and the flag names each
// accepts. With an adapter name it answers the two questions an operator
// actually asks — which billed verbs james implements for that adapter and
// which ones it does not — from the same tables the binary already uses:
// gates.ImplementedVerbs(), gates.UnimplementedVerbs() (the table
// CapabilityFinding reads to refuse a plan with CAPABILITY.NOT_SUPPORTED) and
// the S10 permission table. No table is restated here, so the printed surface
// and the plan gate cannot drift apart (R54.2).
//
// It writes nothing: its only dependencies are the provider registry and the
// gates tables, so a test can point it at a fake registry and prove that no
// store, file or clock is touched.

package cmd

import (
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/output"
)

// unknownAdapterCode is the stable refusal for a name the registry does not
// serve. It names the known adapters, because the operator's next step is to
// retype one of them.
const unknownAdapterCode = "unknown_adapter"

// AdaptersDeps is the verb's only dependency. All three functions default to
// the real tables, so production wiring needs no adapter code of its own and a
// test can inject a fake registry or an extended capability table.
type AdaptersDeps struct {
	// KnownAdapters returns the registered provider names in stable order.
	KnownAdapters func() []string
	// NewAdapter builds a provider by name. The verb calls it with an empty
	// account and region set only to read that provider's contract, which
	// validates nothing, so no credential is needed to list a provider.
	NewAdapter func(name, account string, regions []string) (adapter.Adapter, error)
	// Capabilities returns the verb/action table for one adapter. It defaults
	// to gates.Capabilities, the function that reads UnimplementedVerbs() and
	// the S10 permission table, so a test can extend the table and see the
	// printed list move (R54.2).
	Capabilities func(name string) gates.Capability
}

// defaultAdaptersDeps is the production spelling of the registry.
func defaultAdaptersDeps() AdaptersDeps {
	return AdaptersDeps{
		KnownAdapters: adapter.KnownAdapters,
		NewAdapter:    adapter.NewAdapter,
		Capabilities:  gates.Capabilities,
	}
}

// NewAdaptersVerb builds the `james adapters [adapter]` command. It takes
// --json like every other read verb.
func NewAdaptersVerb(deps AdaptersDeps) *cobra.Command {
	if deps.KnownAdapters == nil {
		deps.KnownAdapters = adapter.KnownAdapters
	}
	if deps.NewAdapter == nil {
		deps.NewAdapter = adapter.NewAdapter
	}
	if deps.Capabilities == nil {
		deps.Capabilities = gates.Capabilities
	}
	cmd := &cobra.Command{
		Use:   "adapters [adapter]",
		Short: "list the available adapters, the flags each accepts and the verbs each supports",
		Args:  cobra.MaximumNArgs(1),
	}
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope")
	cmd.RunE = func(c *cobra.Command, args []string) error { return runAdapters(c, deps, args) }
	return cmd
}

// newAdaptersVerb is the package-local spelling for root registration.
func newAdaptersVerb() *cobra.Command { return NewAdaptersVerb(defaultAdaptersDeps()) }

// runAdapters performs one read. It never writes: the only things it touches
// are the injected provider registry and the gates tables, and the only output
// is the injected writer.
func runAdapters(c *cobra.Command, deps AdaptersDeps, args []string) error {
	asJSON, err := c.Flags().GetBool("json")
	if err != nil {
		return err
	}

	names := append([]string(nil), deps.KnownAdapters()...)
	sort.Strings(names)

	// A named adapter narrows the answer to that adapter: its capability table
	// in text, and the same three JSON members limited to it. An unknown name
	// refuses and lists the ones that exist, so a typo cannot be reported as
	// "nothing to say".
	selected := names
	if len(args) == 1 {
		name := strings.ToLower(strings.TrimSpace(args[0]))
		if !containsName(names, name) {
			return &refusalError{
				Code:    unknownAdapterCode,
				Message: fmt.Sprintf("adapter %q is not registered", strings.TrimSpace(args[0])),
				Fix:     "run 'james adapters' to list the registered adapters: " + strings.Join(names, ", "),
			}
		}
		selected = []string{name}
	}

	flags := make(map[string][]string, len(selected))
	capabilities := make([]gates.Capability, 0, len(selected))
	for _, name := range selected {
		built, err := deps.NewAdapter(name, "", nil)
		if err != nil {
			return fmt.Errorf("adapters: registered provider %q: %w", name, err)
		}
		flags[name] = append([]string(nil), built.Contract().Flags...)
		capabilities = append(capabilities, deps.Capabilities(name))
	}

	if asJSON {
		line, err := output.BuildEnvelope("adapters", true, nil,
			output.Field{Name: "providers", Value: selected},
			output.Field{Name: "flags", Value: flags},
			output.Field{Name: "capabilities", Value: capabilities},
		)
		if err != nil {
			return err
		}
		fmt.Fprintln(c.OutOrStdout(), string(line))
		return nil
	}

	// The no-argument text form is the documented flag list, unchanged. The
	// named form is the capability surface.
	if len(args) == 0 {
		for _, name := range selected {
			fmt.Fprintf(c.OutOrStdout(), "%s: %s\n", name, flagLine(flags[name]))
		}
		return nil
	}
	for _, line := range capabilities[0].Lines() {
		fmt.Fprintln(c.OutOrStdout(), line)
	}
	return nil
}

// containsName reports whether name is one of the registered adapters. The
// comparison is case-insensitive because the registry spells every name in
// lower case and an operator should not have to.
func containsName(names []string, name string) bool {
	for _, candidate := range names {
		if strings.EqualFold(strings.TrimSpace(candidate), name) {
			return true
		}
	}
	return false
}

// flagLine renders a flag list for the text form with the -- prefix on every
// name, so the line can be pasted without ambiguity.
func flagLine(flags []string) string {
	parts := make([]string, 0, len(flags))
	for _, flag := range flags {
		parts = append(parts, "--"+flag)
	}
	return strings.Join(parts, " ")
}
