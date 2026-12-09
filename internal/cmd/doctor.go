// Command james: the read-only `doctor` verb (ARCHITECTURE A7, R15). It
// reports store health — schema version, unmanaged Markdown with the front
// matter each would need, duplicate ids and the merged gate findings — and
// writes ZERO files. Every byte it reads comes from the injected store.
package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/status"
)

// NewDoctorVerb builds the `james doctor` command: --json only.
func NewDoctorVerb(deps ReadDeps) *cobra.Command {
	cmd := &cobra.Command{Use: "doctor", Short: "report store health without writing"}
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope")
	cmd.RunE = func(c *cobra.Command, args []string) error { return runDoctor(c, deps) }
	return cmd
}

func newDoctorVerb() *cobra.Command { return NewDoctorVerb(ReadDeps{}) }

func runDoctor(c *cobra.Command, deps ReadDeps) error {
	asJSON, err := c.Flags().GetBool("json")
	if err != nil {
		return err
	}
	resolved, err := resolveDeps(deps)
	if err != nil {
		return unreadable("doctor", err)
	}
	deps = resolved

	names, err := deps.Store.List()
	if err != nil {
		return unreadable("doctor", err)
	}
	files := make(map[string][]byte, len(names)+1)
	for _, name := range names {
		data, err := deps.Store.Read(name)
		if err != nil {
			return unreadable("doctor", fmt.Errorf("read %s: %w", name, err))
		}
		files[name] = data
	}
	if len(deps.Config) != 0 {
		if _, listed := files["config.yaml"]; !listed {
			files["config.yaml"] = deps.Config
		}
	}

	health := status.Health(status.HealthInput{Files: files, Config: deps.Config})
	findings := make([]modelFinding, 0, len(health.DuplicateIDs)+1)
	if health.SchemaVersion != 0 && health.SchemaVersion != gates.SupportedSchemaVersion {
		f := gates.SchemaVersionUnsupportedGate("config.yaml", health.SchemaVersion, gates.SupportedSchemaVersion)
		findings = append(findings, modelFinding{Code: f.Code, Message: f.Message, Fix: f.Fix})
	}
	for _, pair := range health.DuplicateIDs {
		f := gates.DuplicateIDGate(pair.Card, pair.ID, pair.Other)
		findings = append(findings, modelFinding{Code: f.Code, Message: f.Message, Fix: f.Fix})
	}
	now := deps.Now()
	checked := gates.Check(gates.Options{
		Store:  deps.Store,
		Config: deps.Config,
		MaxAge: deps.MaxAge,
		Now:    now,
	})
	// R62.1/R62.3/S21 §3: doctor reports the same staleness verdict as list,
	// status and check, so a card with no observed.provider_id is never raised
	// as stale here while the other verbs withhold it. The reconciliation runs
	// before the exit code is taken; freshness findings (R19) are a different
	// judgement and are untouched.
	checked.Findings = status.StaleFindings(checked.Findings, status.ReadCards(files), deps.MaxAge, now)
	code := gates.ExitCode(checked)
	ok := health.StoreOK && code == 0

	if asJSON {
		var refusal any
		if !ok {
			refusal = output.Finding{
				Code:    "doctor_findings",
				Message: fmt.Sprintf("doctor reported %d finding(s)", len(findings)+len(checked.Findings)),
				Fix:     "fix the findings listed and run doctor again",
			}
		}
		if err := emitEnvelope(c, "doctor", ok, refusal, code,
			output.Field{Name: "store_ok", Value: health.StoreOK},
			output.Field{Name: "card_count", Value: health.CardCount},
			output.Field{Name: "unmanaged_count", Value: health.UnmanagedCount},
			output.Field{Name: "schema_version", Value: health.SchemaVersion},
			output.Field{Name: "unmanaged", Value: health.Unmanaged},
			output.Field{Name: "duplicate_ids", Value: health.DuplicateIDs},
			output.Field{Name: "findings", Value: checked.Findings},
			output.Field{Name: "health_findings", Value: findings},
		); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(c.OutOrStdout(), "store: %t\n", health.StoreOK)
		fmt.Fprintf(c.OutOrStdout(), "cards: %d\n", health.CardCount)
		fmt.Fprintf(c.OutOrStdout(), "schema_version: %d\n", health.SchemaVersion)
		for _, item := range health.Unmanaged {
			fmt.Fprintf(c.OutOrStdout(), "unmanaged: %s (suggested front matter below)\n%s", item.Path, item.FrontMatter)
		}
		for _, f := range checked.Findings {
			findingText(c.OutOrStdout(), f)
		}
	}
	if !ok {
		return &readExit{Code: code, Message: "doctor reported findings", Fix: "fix the findings and run doctor again"}
	}
	return nil
}

// modelFinding is the JSON-facing shape of a gate finding: code, message and
// fix only. Card and Field stay in the gates findings array so the owner can
// locate the problem without a second spelling of the code table.
type modelFinding struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Fix     string `json:"fix"`
}
