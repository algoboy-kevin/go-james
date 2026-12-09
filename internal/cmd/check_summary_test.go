// R61 / S21 §2: a summary line counts what it printed. This file drives the
// real check verb twice over the same store -- once as text, once as --json --
// and holds the two surfaces to one another, so neither expectation can drift
// while the other stays green.
package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/model"
)

// checkSummaryFixureCard is a card whose cost is priced from the offline
// catalog with no observed size, so the provenance rule classifies it as a
// fixture without any catalog hook: strict prices raise one warning for it.
const checkSummaryFixtureCard = `---
id: %s
name: %s
adapter: aws
declared:
  rate_source: catalog
  hourly_rate: "0.0136"
observed:
  state: draft
scope:
  account: dev-profile
  region: us-east-1
change_log: []
---
`

// TestCheckSummaryAgreesWithJSON is R61.1 and R61.2: the text summary reports
// the findings the renderer printed ("check: 1 warning", plural for more, and
// "check: no findings" only at zero), and its total and per-severity counts
// equal the findings slice of the --json envelope from the same run.
func TestCheckSummaryAgreesWithJSON(t *testing.T) {
	// The R50.5 switch: a verb built without the root's persistent flag reads
	// the environment spelling, which is how a script enables strict prices.
	t.Setenv(strictPricesEnv, "1")

	cases := []struct {
		name        string
		files       map[string][]byte
		wantSummary string // literal wording for a single-severity run
		wantTotal   int
	}{
		{
			name:        "no findings",
			files:       nil,
			wantSummary: "check: no findings",
			wantTotal:   0,
		},
		{
			name:        "one warning",
			files:       checkSummaryStoreWith("seed"),
			wantSummary: "check: 1 warning",
			wantTotal:   1,
		},
		{
			name:        "three warnings are plural",
			files:       checkSummaryStoreWith("seed", "web", "batch"),
			wantSummary: "check: 3 warnings",
			wantTotal:   3,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text, textCode := runCheckSummaryCase(t, tc.files, false)
			jsonOut, jsonCode := runCheckSummaryCase(t, tc.files, true)

			var env struct {
				Command  string          `json:"command"`
				OK       bool            `json:"ok"`
				Findings []model.Finding `json:"findings"`
			}
			if err := json.Unmarshal([]byte(jsonOut), &env); err != nil {
				t.Fatalf("--json is not one envelope: %v; stdout=%q", err, jsonOut)
			}
			if env.Command != checkName {
				t.Fatalf("envelope command = %q, want %q", env.Command, checkName)
			}
			if len(env.Findings) != tc.wantTotal {
				t.Fatalf("--json findings = %d, want %d: %q", len(env.Findings), tc.wantTotal, jsonOut)
			}

			// R61.1: the printed findings and the wording, literally.
			printed := checkSummaryPrintedFindings(text)
			if len(printed) != len(env.Findings) {
				t.Fatalf("text printed %d finding(s) %q but --json carried %d", len(printed), printed, len(env.Findings))
			}
			summary := checkSummaryLine(t, text)
			if summary != tc.wantSummary {
				t.Fatalf("summary = %q, want %q; stdout=%q", summary, tc.wantSummary, text)
			}

			// R61.2: count and per-severity counts equal the envelope's slice.
			if want := checkSummaryFromEnvelope(env.Findings); summary != want {
				t.Fatalf("text summary %q disagrees with --json findings %+v (want %q)", summary, env.Findings, want)
			}
			if textCode != jsonCode {
				t.Fatalf("text exit %d but --json exit %d for the same run", textCode, jsonCode)
			}
			if tc.wantTotal == 0 && text != "check: no findings\n" {
				t.Fatalf("zero-finding text = %q, want the byte-identical v1.7.0 line", text)
			}
		})
	}
}

// TestCheckSummaryCountsEachSeverity covers the mixed run: an error finding
// and a strict-price warning in one store. The summary must report both, and
// the JSON slice must agree with it finding for finding.
func TestCheckSummaryCountsEachSeverity(t *testing.T) {
	t.Setenv(strictPricesEnv, "1")

	files := checkSummaryStoreWith("seed")
	files["machines/broken.yaml"] = []byte("---\nid: broken\nname: broken\nadapter: aws\nobserved:\n  state: unsupported\n---\n")

	text, textCode := runCheckSummaryCase(t, files, false)
	jsonOut, jsonCode := runCheckSummaryCase(t, files, true)

	var env struct {
		Findings []model.Finding `json:"findings"`
	}
	if err := json.Unmarshal([]byte(jsonOut), &env); err != nil {
		t.Fatalf("--json is not one envelope: %v; stdout=%q", err, jsonOut)
	}
	errors, warnings := checkSummarySeverityCounts(env.Findings)
	if errors != 1 || warnings != 1 {
		t.Fatalf("fixture is not one of each severity: errors=%d warnings=%d findings=%+v", errors, warnings, env.Findings)
	}
	if textCode != ExitFindings || jsonCode != ExitFindings {
		t.Fatalf("exit text=%d json=%d, want %d for an error finding", textCode, jsonCode, ExitFindings)
	}
	if printed := checkSummaryPrintedFindings(text); len(printed) != len(env.Findings) {
		t.Fatalf("text printed %d finding(s) but --json carried %d: %q", len(printed), len(env.Findings), text)
	}
	summary := checkSummaryLine(t, text)
	if summary != checkSummaryFromEnvelope(env.Findings) {
		t.Fatalf("summary %q disagrees with --json findings %+v", summary, env.Findings)
	}
	if !strings.Contains(summary, "1 error") || !strings.Contains(summary, "1 warning") {
		t.Fatalf("summary %q does not count each severity", summary)
	}
}

// runCheckSummaryCase runs the real check verb in-process over the supplied
// files and returns its stdout and A7 exit code. A fresh command per call is
// the point: the text and --json runs are two invocations of one build.
func runCheckSummaryCase(t *testing.T, files map[string][]byte, asJSON bool) (string, int) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := NewCheckVerb(CheckDeps{Store: checkSummaryStore{files: files}})
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	args := []string{}
	if asJSON {
		args = append(args, "--json")
	}
	cmd.SetArgs(args)
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	code := ExitCode(cmd.Execute())
	return stdout.String(), code
}

// checkSummaryLine returns the human summary line of a text run, which the
// contract places last.
func checkSummaryLine(t *testing.T, out string) string {
	t.Helper()
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	last := lines[len(lines)-1]
	if !strings.HasPrefix(last, "check: ") {
		t.Fatalf("last text line %q is not the check summary; stdout=%q", last, out)
	}
	return last
}

// checkSummaryPrintedFindings returns the finding lines the text renderer
// wrote: a finding is unindented and the fix line under it is indented.
func checkSummaryPrintedFindings(out string) []string {
	var printed []string
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if line == "" || strings.HasPrefix(line, " ") || strings.HasPrefix(line, "check: ") {
			continue
		}
		printed = append(printed, line)
	}
	return printed
}

// checkSummarySeverityCounts counts the closed severity enum exactly as the
// envelope carries it.
func checkSummarySeverityCounts(findings []model.Finding) (errors, warnings int) {
	for _, f := range findings {
		switch f.Severity {
		case model.SeverityError:
			errors++
		case model.SeverityWarning:
			warnings++
		}
	}
	return errors, warnings
}

// checkSummaryFromEnvelope is the expectation the text summary is held to,
// written from the JSON findings slice alone with the contract's wording:
// zero is "no findings", one severity is "<n> <severity>", both are the total
// with a per-severity breakdown. It is deliberately a second spelling of the
// grammar so a production regression cannot move both sides together.
func checkSummaryFromEnvelope(findings []model.Finding) string {
	if len(findings) == 0 {
		return "check: no findings"
	}
	errors, warnings := checkSummarySeverityCounts(findings)
	if warnings == len(findings) {
		return "check: " + checkSummaryNoun(warnings, "warning")
	}
	if errors == len(findings) {
		return "check: " + checkSummaryNoun(errors, "error")
	}
	return fmt.Sprintf("check: %d findings: %s, %s",
		len(findings), checkSummaryNoun(errors, "error"), checkSummaryNoun(warnings, "warning"))
}

func checkSummaryNoun(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// checkSummaryStoreWith builds a store holding one fixture-priced card per
// name.
func checkSummaryStoreWith(names ...string) map[string][]byte {
	files := make(map[string][]byte, len(names))
	for _, name := range names {
		files["machines/"+name+".yaml"] = []byte(fmt.Sprintf(checkSummaryFixtureCard, name, name))
	}
	return files
}

// checkSummaryStore is the read-only CheckStore these cases need. List sorts
// so the text and --json runs walk the same order.
type checkSummaryStore struct{ files map[string][]byte }

func (s checkSummaryStore) List() ([]string, error) {
	names := make([]string, 0, len(s.files))
	for name := range s.files {
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

func (s checkSummaryStore) Read(name string) ([]byte, error) {
	data, ok := s.files[name]
	if !ok {
		return nil, fmt.Errorf("read %s: no such file", name)
	}
	return data, nil
}
