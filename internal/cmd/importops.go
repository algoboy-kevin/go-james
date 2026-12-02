// File importops.go: the import-ops verb (R24, F6, wave 15; ARCHITECTURE
// A12.1).
//
// `james import-ops <path>` reads a frozen `hermes-ops` SQLite store once,
// read-only, through internal/runner (`sqlite3 -readonly`, immutable URI,
// `.mode json`, an explicit column list), and creates one card per machine in
// the local store. The source is never written: the transport takes no write
// path and the open is immutable, so no -wal/-shm/-journal sidecar appears.
//
// Three refusals guard the write: a store whose schema version is not the
// frozen one, a machine that cannot become a card (no name, a credential-shaped
// name, an unknown card type, two machines slugifying to one card), and a card
// that already exists. The last one reuses the store's own no-clobber writer
// and is checked before any write, so a second run writes nothing.
//
// The verb is text-only: it emits no output.Field, so it carries no --json
// flag and has no entry in the frozen envelope contract.
package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/ids"
	"github.com/algoboy-kevin/go-james/internal/opsimport"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

const importOpsName = "import-ops"

// importOpsUsage is the retry text for argument-level refusals.
const importOpsUsage = `james import-ops <path-to-ops.db> [--dry-run]`

// Stable refusal codes this verb owns. They are additive and never renamed
// (A9.2); opsimport's codes pass through unchanged.
const (
	// importOpsCardExistsCode refuses a card the local store already holds.
	importOpsCardExistsCode = "card_exists"
	// importOpsWriteFailedCode refuses a failed store write.
	importOpsWriteFailedCode = "write_failed"
)

// importOpsQuery is the process seam: source path and SQL in, stdout out. A
// test injects canned JSON; the production value runs the allowlisted sqlite3
// through internal/runner.
type importOpsQuery func(source, sql string) ([]byte, error)

// ImportOpsDeps is the command's injected I/O. A zero value is production: the
// fixed ~/.james store, the exec process seam and the no-clobber writer.
type ImportOpsDeps struct {
	// Store is the absolute store root; "" resolves to ~/.james at run time.
	Store string
	// Runner is the process seam; nil uses runner.ExecRunner.
	Runner runner.Runner
	// Query replaces the sqlite3 reads; nil builds the production reader.
	Query importOpsQuery
	// Sink publishes one rendered card; nil uses the no-clobber writer.
	Sink func(path string, data []byte) error
}

// NewImportOpsVerb builds the import-ops command registered on the root
// command.
func NewImportOpsVerb() *cobra.Command { return newImportOpsVerbWith(ImportOpsDeps{}) }

// newImportOpsVerbWith builds the command with injected store, runner and
// sink, so a test keeps every read and every write inside its own fakes.
func newImportOpsVerbWith(deps ImportOpsDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:           "import-ops <path>",
		Short:         "create one card per machine from a frozen ops SQLite store",
		Args:          cobra.ExactArgs(1),
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	cmd.Flags().Bool("dry-run", false, "list what would be written without writing anything")
	cmd.RunE = func(c *cobra.Command, args []string) error { return runImportOps(c, deps, args) }
	return cmd
}

// runImportOps performs one import. Every gate runs before the first write,
// and a refusal writes nothing at all.
func runImportOps(c *cobra.Command, deps ImportOpsDeps, args []string) error {
	refuse := func(code, message, fix string) error {
		return &verbError{name: importOpsName, err: &refusalError{Code: code, Message: message, Fix: fix}}
	}
	source := strings.TrimSpace(args[0])
	if source == "" {
		return refuse("empty_source", "import-ops needs the path of the ops SQLite store", importOpsUsage)
	}
	if !filepath.IsAbs(source) {
		return refuse("source_not_absolute",
			"the source store path is not absolute, so a truthful source line cannot name it",
			"pass the absolute path of the frozen ops store, e.g. ~/.hermes/ops/ops.db expanded")
	}
	source = filepath.Clean(source)
	if info, err := os.Lstat(source); err != nil {
		return refuse("source_unreadable", "the source store cannot be read",
			"check the path of the frozen ops SQLite store and try again")
	} else if !info.Mode().IsRegular() {
		return refuse("source_unreadable", "the source store path is not a regular file",
			"pass the path of the frozen ops SQLite store itself")
	}
	dryRun, err := c.Flags().GetBool("dry-run")
	if err != nil {
		return &verbError{name: importOpsName, err: err}
	}

	root, err := storePath(deps.Store)
	if err != nil {
		return refuse("store_unusable", err.Error(),
			"run 'james init' first, or pass an absolute store path")
	}
	machinesDir := filepath.Join(root, ids.MachinesDir)
	if err := checkMachinesDir(machinesDir); err != nil {
		return refuse("store_unusable", err.Error(), "run 'james init' to create the store")
	}

	query := deps.Query
	if query == nil {
		query = sqliteQuery(deps.Runner, c.Context())
	}

	// Schema first: a store that is not the frozen one is refused before a
	// single machine row is read.
	schemaOut, err := query(source, opsimport.SchemaSQL())
	if err != nil {
		return importOpsSourceError(err)
	}
	version, err := opsimport.ParseSchema(schemaOut)
	if err != nil {
		return importOpsRefusal(err)
	}
	if err := opsimport.CheckSchema(version); err != nil {
		return importOpsRefusal(err)
	}

	rows, err := query(source, opsimport.MachinesSQL())
	if err != nil {
		return importOpsSourceError(err)
	}
	machines, err := opsimport.ParseMachines(rows)
	if err != nil {
		return importOpsRefusal(err)
	}
	how := importOpsHow(source)
	plans, counts, err := opsimport.PlanStore(machines, how)
	if err != nil {
		return importOpsRefusal(err)
	}

	// The overwrite guard runs over the whole store before any write: a run
	// that would clobber one card writes none, so the store never holds half
	// an import. createNoClobber below is the second, store-level guarantee.
	cards, _, err := readStore(ReadDeps{Store: dirReadStore{root: root}})
	if err != nil {
		return refuse("store_unusable", "import-ops cannot read the store: "+err.Error(),
			"run 'james init' first, or make the ~/.james store readable, then import again")
	}
	for _, plan := range plans {
		if holder, found := adoptNameHolder(cards, plan.ID); found {
			return refuse(importOpsCardExistsCode,
				"card "+holder.card.ID+" already exists; import-ops never overwrites a card",
				"run 'james show "+holder.card.ID+"' to read it; the source store is left untouched")
		}
	}

	out := c.OutOrStdout()
	sink := deps.Sink
	if sink == nil {
		sink = createNoClobber
	}
	for _, plan := range plans {
		path := filepath.Join(machinesDir, plan.ID+ids.FileSuffix)
		if dryRun {
			fmt.Fprintf(out, "import-ops: would write %s (id %s, name %s, adapter %s)\n",
				path, plan.ID, plan.Name, plan.Adapter)
			continue
		}
		data, err := renderAdoptCard(plan.Card)
		if err != nil {
			return refuse("render_failed", err.Error(),
				"check the machine name in the source store, then import again")
		}
		if err := sink(path, data); err != nil {
			return refuse(importOpsWriteFailedCode, err.Error(),
				"check the store path is writable and run 'james import-ops' again")
		}
		fmt.Fprintf(out, "import-ops: wrote %s (id %s, name %s, adapter %s)\n",
			path, plan.ID, plan.Name, plan.Adapter)
	}
	verb := "cards written"
	if dryRun {
		verb = "cards would be written"
	}
	fmt.Fprintf(out, "import-ops: %s %d; credential-shaped values dropped %d; key pointers dropped %d; how: %s\n",
		verb, counts.Cards, counts.DroppedCredentials, counts.DroppedPointers, how)
	return nil
}

// importOpsHow is the truthful source line recorded on every observation: the
// verb, the source path and the exact read it used. It names a source and
// carries no value from the store.
func importOpsHow(source string) string {
	return "james import-ops " + source + " (sqlite3 -readonly .mode json " + opsimport.MachinesSQL() + ")"
}

// sqliteQuery is the production reader: one allowlisted sqlite3 call per
// query, read-only, with the args opsimport builds. It is the only place this
// verb reaches a process.
func sqliteQuery(seam runner.Runner, ctx context.Context) importOpsQuery {
	if seam == nil {
		seam = runner.ExecRunner{}
	}
	return func(source, sql string) ([]byte, error) {
		res, err := seam.Run(ctx, runner.Invocation{
			Program: opsimport.Program,
			Args:    opsimport.Args(source, sql),
		})
		if err != nil {
			return nil, err
		}
		if res.RC != 0 {
			return nil, fmt.Errorf("sqlite3 exited %d", res.RC)
		}
		return res.Stdout, nil
	}
}

// importOpsRefusal maps an opsimport.Err onto the verb's refusal; any other
// error is a source-level failure.
func importOpsRefusal(err error) error {
	var own opsimport.Err
	if errors.As(err, &own) {
		return &verbError{name: importOpsName, err: &refusalError{
			Code: own.Code, Message: own.Message, Fix: own.Fix,
		}}
	}
	return importOpsSourceError(err)
}

// importOpsSourceError refuses an unreadable source. It never echoes the
// sqlite3 output: a store value may be a credential.
func importOpsSourceError(err error) error {
	return &verbError{name: importOpsName, err: &refusalError{
		Code:    opsimport.CodeSourceUnreadable,
		Message: "the source store could not be read; no card was written",
		Fix:     "check sqlite3 is installed and the path is a frozen ops store, then import again",
	}}
}
