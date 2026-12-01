// File adapters.go: the read-only `james adapters` verb (PRD §13 requirement 20;
// ARCHITECTURE A8; PRD §13 requirement 11). It lists the registered providers
// and the flag names each accepts, and writes nothing.
//
// The verb is staged here, in package main, with the rest of the wave's
// staging; the parent moves it into internal/cmd at review and registers it on
// the root command. It is deliberately thin: its only dependencies are the
// provider registry (adapter.KnownAdapters and adapter.NewAdapter), so a test
// can point it at a fake registry and prove that no store, file or clock is
// touched.

package main

import (
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/output"
)

// AdaptersDeps is the verb's only dependency. Both functions default to the
// real registry, so production wiring needs no adapter code of its own and a
// test can inject a fake one.
type AdaptersDeps struct {
	// KnownAdapters returns the registered provider names in stable order.
	KnownAdapters func() []string
	// NewAdapter builds a provider by name. The verb calls it with an empty
	// account and region set only to read that provider's contract, which
	// validates nothing, so no credential is needed to list a provider.
	NewAdapter func(name, account string, regions []string) (adapter.Adapter, error)
}

// defaultAdaptersDeps is the production spelling of the registry.
func defaultAdaptersDeps() AdaptersDeps {
	return AdaptersDeps{
		KnownAdapters: adapter.KnownAdapters,
		NewAdapter:    adapter.NewAdapter,
	}
}

// NewAdaptersVerb builds the `james adapters` command. It takes --json like
// every other read verb; the text form prints one line per provider naming the
// flags it accepts.
func NewAdaptersVerb(deps AdaptersDeps) *cobra.Command {
	if deps.KnownAdapters == nil {
		deps.KnownAdapters = adapter.KnownAdapters
	}
	if deps.NewAdapter == nil {
		deps.NewAdapter = adapter.NewAdapter
	}
	cmd := &cobra.Command{
		Use:   "adapters",
		Short: "list the available adapters and the flags each accepts",
	}
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope")
	cmd.RunE = func(c *cobra.Command, args []string) error { return runAdapters(c, deps) }
	return cmd
}

// newAdaptersVerb is the package-local spelling for root registration. The
// parent calls it when it replaces the bootstrap adapters slot on the root
// command.
func newAdaptersVerb() *cobra.Command { return NewAdaptersVerb(defaultAdaptersDeps()) }

// adapterRow is one provider and the flags it accepts, in the contract's stable
// order.
type adapterRow struct {
	Name  string   `json:"name"`
	Flags []string `json:"flags"`
}

// runAdapters performs one read. It never writes: the only thing it touches is
// the injected provider registry, and the only output is the injected writer.
func runAdapters(c *cobra.Command, deps AdaptersDeps) error {
	asJSON, err := c.Flags().GetBool("json")
	if err != nil {
		return err
	}

	names := append([]string(nil), deps.KnownAdapters()...)
	sort.Strings(names)

	rows := make([]adapterRow, 0, len(names))
	flags := make(map[string][]string, len(names))
	for _, name := range names {
		built, err := deps.NewAdapter(name, "", nil)
		if err != nil {
			return fmt.Errorf("adapters: registered provider %q: %w", name, err)
		}
		accepted := append([]string(nil), built.Contract().Flags...)
		rows = append(rows, adapterRow{Name: name, Flags: accepted})
		flags[name] = accepted
	}

	if asJSON {
		providers := make([]string, 0, len(rows))
		for _, row := range rows {
			providers = append(providers, row.Name)
		}
		line, err := output.BuildEnvelope("adapters", true, nil,
			output.Field{Name: "providers", Value: providers},
			output.Field{Name: "flags", Value: flags},
		)
		if err != nil {
			return err
		}
		fmt.Fprintln(c.OutOrStdout(), string(line))
		return nil
	}

	for _, row := range rows {
		fmt.Fprintf(c.OutOrStdout(), "%s: %s\n", row.Name, flagLine(row.Flags))
	}
	return nil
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
