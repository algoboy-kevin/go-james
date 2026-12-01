// Package main command adapter for the check verb (ARCHITECTURE A7). All
// rules live in internal/gates; this file only parses flags, supplies a
// store/clock, renders the A7 envelope or text and carries the exit code.
// No cloud call, no credential value and no write is performed here.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/ids"
	"github.com/algoboy-kevin/go-james/internal/output"
)

const checkName = "check"

// CheckStore is the read-only view the check command needs. It is the same
// shape as store.Store, repeated here so the command can be registered from
// either cmd/james or internal/cmd without importing a main package.
type CheckStore interface {
	List() ([]string, error)
	Read(name string) ([]byte, error)
}

// CheckDeps is the command's injected I/O. A nil Store uses the fixed
// ~/.james store; a nil Config skips the config/schema pass.
type CheckDeps struct {
	Store  CheckStore
	Config []byte
}

// dirCheckStore is the file-backed store used by the real command. It reads
// only under <root>/machines and never writes.
type dirCheckStore struct{ root string }

func (s dirCheckStore) List() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(s.root, ids.MachinesDir))
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		out = append(out, filepath.ToSlash(filepath.Join(ids.MachinesDir, e.Name())))
	}
	return out, nil
}

func (s dirCheckStore) Read(name string) ([]byte, error) {
	return os.ReadFile(filepath.Join(s.root, filepath.FromSlash(name)))
}

// defaultCheckDeps resolves the fixed ~/.james store (PRD §6). A missing
// config is not an error: the schema pass is simply skipped.
func defaultCheckDeps() (CheckDeps, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return CheckDeps{}, fmt.Errorf("resolve home directory: %w", err)
	}
	root := filepath.Join(home, ".james")
	cfg, err := os.ReadFile(filepath.Join(root, "config.yaml"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return CheckDeps{}, fmt.Errorf("read store config: %w", err)
	}
	if errors.Is(err, os.ErrNotExist) {
		cfg = nil
	}
	return CheckDeps{Store: dirCheckStore{root: root}, Config: cfg}, nil
}

// checkExitError carries the A7 code from the command to the process. The
// parent owns root registration: when this file is moved into internal/cmd,
// replace it with that package's exitStatus; until then CheckExitCode is the
// exported mapping a caller can use.
type checkExitError struct{ code int }

func (e *checkExitError) Error() string { return fmt.Sprintf("check exit status %d", e.code) }

// CheckExitCode maps a check command error to the A7 exit code.
func CheckExitCode(err error) int {
	var ce *checkExitError
	if errors.As(err, &ce) {
		return ce.code
	}
	return 2
}

// checkRefusal is a bad-flag refusal: it cannot run, so it maps to exit 2.
type checkRefusal struct {
	Message string
	Fix     string
}

func (e *checkRefusal) Error() string { return e.Message }

// NewCheckVerb builds the check command. Flags match A7's table: --json,
// --max-age and --strict, with the shared framework help flag added by cobra.
func NewCheckVerb(deps CheckDeps) *cobra.Command {
	cmd := &cobra.Command{Use: checkName, Short: "check cards, gates, evidence and staleness"}
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope")
	cmd.Flags().String("max-age", "", "freshness limit; a card older than this is stale")
	cmd.Flags().Bool("strict", false, "treat warnings as findings")
	cmd.RunE = func(c *cobra.Command, args []string) error { return runCheck(c, deps) }
	return cmd
}

// newCheckVerb is the package-local spelling a parent can register on root.
func newCheckVerb() *cobra.Command { return NewCheckVerb(CheckDeps{}) }

func runCheck(c *cobra.Command, deps CheckDeps) error {
	asJSON, err := c.Flags().GetBool("json")
	if err != nil {
		return err
	}
	strict, err := c.Flags().GetBool("strict")
	if err != nil {
		return err
	}
	maxAgeText, err := c.Flags().GetString("max-age")
	if err != nil {
		return err
	}
	var maxAge time.Duration
	if strings.TrimSpace(maxAgeText) != "" {
		maxAge, err = time.ParseDuration(strings.TrimSpace(maxAgeText))
		if err != nil || maxAge < 0 {
			return &checkRefusal{
				Message: "check does not understand --max-age " + maxAgeText,
				Fix:     "use a non-negative Go duration such as 24h or 1h30m",
			}
		}
	}
	if deps.Store == nil {
		deps, err = defaultCheckDeps()
		if err != nil {
			return &checkRefusal{Message: err.Error(), Fix: "check needs a readable ~/.james store"}
		}
	}
	result := gates.Check(gates.Options{
		Store:  deps.Store,
		Config: deps.Config,
		MaxAge: maxAge,
		Now:    time.Now(),
		Strict: strict,
	})
	code := gates.ExitCode(result)

	if asJSON {
		var refusal any
		if code != 0 {
			reason := "check found one or more errors"
			fix := "fix the findings listed in \"findings\" and check again"
			if result.Err != nil {
				reason = result.Err.Error()
				fix = "make the store readable, then check again"
			}
			refusal = output.Finding{Code: "check_failed", Message: reason, Fix: fix}
		}
		line, err := output.BuildEnvelope(checkName, code == 0, refusal,
			output.Field{Name: "findings", Value: result.Findings})
		if err != nil {
			return err
		}
		fmt.Fprintln(c.OutOrStdout(), string(line))
	} else {
		for _, f := range result.Findings {
			fmt.Fprintf(c.OutOrStdout(), "%s: %s [%s]: %s\n  fix: %s\n", f.Card, f.Field, f.Code, f.Message, f.Fix)
		}
		if result.Err != nil {
			fmt.Fprintf(c.ErrOrStderr(), "james check: %v\n", result.Err)
		}
		if code == 0 {
			fmt.Fprintf(c.OutOrStdout(), "check: no findings\n")
		}
	}
	return &checkExitError{code: code}
}
