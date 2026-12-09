// Package cmd: command adapter for the check verb (ARCHITECTURE A7). All
// rules live in internal/gates; this file only parses flags, supplies a
// store/clock, renders the A7 envelope or text and carries the exit code.
// No cloud call, no credential value and no write is performed here.
package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/ids"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/runner"
	"github.com/algoboy-kevin/go-james/internal/status"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

const checkName = "check"

// PriceFixtureCode is the stable finding code strict price mode raises for a
// card whose cost depends on a fixture (R50.5). It is a warning: a data-quality
// signal, not a broken card, so it does not change the exit code by itself.
const PriceFixtureCode = "price_fixture"

// CheckStore is the read-only view the check command needs. It is the same
// shape as store.Store, repeated here so the command can be registered from
// either cmd/james or internal/cmd without importing a main package.
type CheckStore interface {
	List() ([]string, error)
	Read(name string) ([]byte, error)
}

// CheckDeps is the command's injected I/O. A nil Store uses the fixed
// ~/.james store; a nil Config skips the config/schema pass. A nil Prober runs
// no permission preflight, so a caller that cannot probe (a test, a read at
// rest) never reaches the network (R19); newCheckVerb wires the real prober.
type CheckDeps struct {
	Store  CheckStore
	Config []byte
	Prober gates.Prober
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
// Production wires the real AWS prober; gates.Check consults it only for a
// card that declares a billed intent, so a store at rest still checks offline
// (R19, S10 §6 ruling 4).
func newCheckVerb() *cobra.Command {
	return NewCheckVerb(CheckDeps{Prober: adapter.NewAWSProber(runner.ExecRunner{})})
}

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
	now := time.Now()
	result := gates.Check(gates.Options{
		Store:  deps.Store,
		Config: deps.Config,
		MaxAge: maxAge,
		Now:    now,
		Strict: strict,
		Prober: deps.Prober,
	})
	// R62.1/S21 §3: staleness is the one predicate, so `check` reports the same
	// verdict as list, status and doctor -- a draft is never stale, and a bound
	// card older than the window still is. The reconciliation runs before the
	// exit code is taken, so a draft's withheld warning cannot turn a --strict
	// run red either.
	result.Findings = status.StaleFindings(result.Findings, status.ReadCards(checkStoreFiles(deps.Store)), maxAge, now)
	code := gates.ExitCode(result)
	// R50.5: strict price mode is a data-quality signal, not a broken card. The
	// findings are appended after the exit code is taken, so strict prices can
	// never move it; a plain check of a fixture-priced store still exits 0.
	if strictPrices(c) {
		result.Findings = append(result.Findings, fixturePriceFindings(deps.Store)...)
	}

	if asJSON {
		var refusal any
		if code != 0 {
			reason := "check found one or more errors"
			fix := "fix the findings listed in \"findings\" and check again"
			if result.Err != nil {
				reason = "check cannot run: " + result.Err.Error()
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
		// The summary is rendered from the same slice the loop above walked and
		// the envelope below carries, so the surfaces cannot disagree (R61). A
		// run that could not complete prints no summary: a count over a partial
		// pass would be a claim about a store check never finished reading.
		if result.Err == nil {
			fmt.Fprintln(c.OutOrStdout(), checkSummary(result.Findings))
		}
	}
	return &exitStatus{code: code}
}

// checkSummary renders the human summary line from the exact finding slice the
// text renderer printed (S21 §2, R61): "check: no findings" only for the empty
// slice, otherwise the count of each severity. A run of one severity reads
// "check: <n> warning(s)"; a mixed run reports the total with each severity so
// no finding is folded into a count that hides its kind.
func checkSummary(findings []model.Finding) string {
	if len(findings) == 0 {
		return "check: no findings"
	}
	errors, warnings := 0, 0
	for _, f := range findings {
		switch f.Severity {
		case model.SeverityError:
			errors++
		case model.SeverityWarning:
			warnings++
		}
	}
	if warnings == len(findings) {
		return "check: " + findingCount(warnings, "warning")
	}
	if errors == len(findings) {
		return "check: " + findingCount(errors, "error")
	}
	return fmt.Sprintf("check: %d findings: %s, %s",
		len(findings), findingCount(errors, "error"), findingCount(warnings, "warning"))
}

// findingCount spells "<n> <severity>" with the noun's plural. The total is
// always len(findings), so a future severity cannot vanish from the summary.
func findingCount(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// checkStoreFiles reads every file the store lists into the map shape
// status.ReadCards decodes. It is the byte view `check` already held through
// fixturePriceFindings; the staleness reconciliation needs the same bytes so it
// can ask the one predicate instead of trusting the finding it was given
// (R62.1). An unreadable file is simply absent: the predicate keeps a finding
// for a card it cannot decode.
func checkStoreFiles(store CheckStore) map[string][]byte {
	names, err := store.List()
	if err != nil {
		return nil
	}
	files := make(map[string][]byte, len(names))
	for _, name := range names {
		if data, err := store.Read(name); err == nil {
			files[name] = data
		}
	}
	return files
}

// fixturePriceFindings returns exactly one warning per card whose rendered cost
// depends on a fixture price (R50.5). A card that is unpriced, or priced only
// by a probe, an overlay or a manual entry, contributes nothing.
func fixturePriceFindings(store CheckStore) []model.Finding {
	names, err := store.List()
	if err != nil {
		return nil
	}
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	findings := make([]model.Finding, 0)
	for _, name := range sorted {
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		data, err := store.Read(name)
		if err != nil {
			continue
		}
		var card model.Card
		if _, problems := yamlio.Decode(name, data, &card); len(problems) != 0 {
			continue
		}
		cost := derivedCost(name, card)
		if !status.AnyFixture(cost.Sources) {
			continue
		}
		components := status.FixtureComponents(cost.Sources)
		findings = append(findings, model.Finding{
			Code:     PriceFixtureCode,
			Severity: model.SeverityWarning,
			Card:     name,
			Field:    "price_source",
			Message:  "cost/day depends on a fixture price for " + strings.Join(components, ", "),
			Fix:      "run '" + priceProbeCommand(card, components[0]) + "' to record a real price",
		})
	}
	return findings
}
