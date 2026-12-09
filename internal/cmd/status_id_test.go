package cmd

// R68/S21 §5 (JMS-121): status names one card by one identifier. A card whose
// id differs from its file stem is the oracle — every line that used to print
// `machines/<stem>.yaml` now prints the id, and the store path survives on the
// wire as its own field. The fixture ids deliberately differ from the stems, so
// a line that happens to match by coincidence cannot pass.
import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/output"
)

// statusIDCard renders one stored card for the identifier tests. An empty
// providerID is a draft (R51); the declared build pair drives the mismatch row.
func statusIDCard(id, providerID, desiredBuild, runningBuild string) string {
	return fmt.Sprintf(`---
id: %s
name: %s
adapter: aws
declared:
  purpose: test
  login_user: ubuntu
  port: 22
  hourly_rate: "0.10"
  rate_source: manual
  desired_build: %q
observed:
  state: active
  address: 10.0.0.8
  running_build: %q
  provider_id: %q
change_log: []
---
`, id, id, desiredBuild, runningBuild, providerID)
}

// statusIDDeps is the two-card store the identifier tests read: a draft whose
// id is aws-sweep-1 but whose file is sweep-one.yaml, and a bound card whose id
// is edge-two but whose file is edge-card.yaml. Both stems differ from every id
// on purpose.
func statusIDDeps() ReadDeps {
	return byCardDeps(map[string]string{
		"sweep-one.yaml": statusIDCard("aws-sweep-1", "", "v1", "v1"),
		"edge-card.yaml": statusIDCard("edge-two", "i-fixture", "v1", "v2"),
	})
}

const (
	statusIDDraftPath = "machines/sweep-one.yaml"
	statusIDBoundPath = "machines/edge-card.yaml"
)

// statusIDText runs the text path and accepts the non-zero read exit a
// finding-producing store returns: the store deliberately holds a card whose id
// differs from its file stem, and that is a finding, not a test failure.
func statusIDText(t *testing.T, deps ReadDeps, args ...string) string {
	t.Helper()
	cmd := NewStatusVerbWithRunner(deps, &watchFakeRunner{})
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	if err := cmd.Execute(); err != nil && ExitCode(err) == ExitOK {
		t.Fatalf("status %v: %v; stdout=%q", args, err, out.String())
	}
	return out.String()
}

// costLines keys every `cost <name>:` line by the name status printed. It is
// the surface R68.1 constrains: the name before the colon.
func costLines(text string) []string {
	out := []string{}
	for _, line := range strings.Split(text, "\n") {
		if rest, ok := strings.CutPrefix(line, "cost "); ok {
			name, _, ok := strings.Cut(rest, ":")
			if ok {
				out = append(out, name)
			}
		}
	}
	return out
}

// TestStatusCostRowsKeyByCardID is R68.1: the cost row for a draft names the
// same id the draft row above it names, never the store path.
func TestStatusCostRowsKeyByCardID(t *testing.T) {
	text := statusIDText(t, statusIDDeps())
	if !strings.Contains(text, "draft: aws-sweep-1") {
		t.Fatalf("status has no draft row named aws-sweep-1:\n%s", text)
	}
	// R68.1: the draft row and its cost row identify the same card.
	if !strings.Contains(text, "cost aws-sweep-1: ") {
		t.Fatalf("status cost row names %q, want the draft row's id %q:\n%s", costLines(text), "aws-sweep-1", text)
	}
	for _, name := range costLines(text) {
		if strings.Contains(name, "/") || strings.HasSuffix(name, ".yaml") {
			t.Fatalf("cost row is keyed by store path %q, want a card id:\n%s", name, text)
		}
	}
}

// TestStatusNoLineNamesACardByStorePath is R68.2: every text line of status
// places a card id where a card identifier belongs. The fixture's stems never
// equal its ids, so any surviving `machines/` token is a line that still speaks
// in file names.
func TestStatusNoLineNamesACardByStorePath(t *testing.T) {
	text := statusIDText(t, statusIDDeps())
	for i, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		// R68.2: no line of status places a store path where a card id belongs.
		if strings.Contains(line, "machines/") || strings.Contains(line, strings.TrimPrefix(statusIDBoundPath, "machines/")) {
			t.Fatalf("status line %d places a store path where a card identifier belongs: %q", i+1, line)
		}
	}
	// The identifiers the lines must carry instead — asserted, not merely
	// absent — so deleting a row cannot pass the scan above.
	for _, want := range []string{
		"stale: edge-two",
		"mismatch: edge-two",
		"derived edge-two: ",
		"edge-two: observed.running_build [",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("status text is missing %q, so the id is not on that line:\n%s", want, text)
		}
	}
}

// TestStatusJSONKeepsStorePathBesideCardID is the JSON half of R68.2: the cost
// and derived rows key by the card id, and the store path is kept as its own
// member so the location is not lost. Every existing status member name is
// still present.
func TestStatusJSONKeepsStorePathBesideCardID(t *testing.T) {
	stdout, err := runStatusDirect(t, statusIDDeps(), &watchFakeRunner{}, "--json")
	if err != nil && ExitCode(err) == ExitOK {
		t.Fatalf("status --json: %v; stdout=%q", err, stdout)
	}
	_, fields, err := output.DecodeEnvelope([]byte(stdout))
	if err != nil {
		t.Fatalf("decode status envelope: %v; stdout=%q", err, stdout)
	}
	for _, member := range []string{
		"total", "counts", "costs", "cost_total", "excluded_fixture", "stale",
		"mismatches", "findings", "derived_findings", "next", "derived",
	} {
		if _, ok := fields[member]; !ok {
			t.Fatalf("status envelope lost member %q: %s", member, stdout)
		}
	}

	var costs []struct {
		Card   string `json:"card"`
		Path   string `json:"path"`
		PerDay string `json:"per_day"`
	}
	if err := json.Unmarshal(fields["costs"], &costs); err != nil {
		t.Fatalf("decode costs: %v; raw=%s", err, fields["costs"])
	}
	byPath := make(map[string]string, len(costs))
	for _, row := range costs {
		if row.Path == "" {
			t.Fatalf("cost row dropped its store path: %+v", row)
		}
		byPath[row.Path] = row.Card
	}
	// R68.2: the path is its own field, and card is the id.
	if byPath[statusIDDraftPath] != "aws-sweep-1" {
		t.Fatalf("cost row %s card = %q, want the id %q; rows=%+v", statusIDDraftPath, byPath[statusIDDraftPath], "aws-sweep-1", costs)
	}
	if byPath[statusIDBoundPath] != "edge-two" {
		t.Fatalf("cost row %s card = %q, want the id %q; rows=%+v", statusIDBoundPath, byPath[statusIDBoundPath], "edge-two", costs)
	}

	var derived []struct {
		Card string `json:"card"`
		Path string `json:"path"`
	}
	if err := json.Unmarshal(fields["derived"], &derived); err != nil {
		t.Fatalf("decode derived: %v; raw=%s", err, fields["derived"])
	}
	derivedByPath := make(map[string]string, len(derived))
	for _, row := range derived {
		derivedByPath[row.Path] = row.Card
	}
	if derivedByPath[statusIDBoundPath] != "edge-two" || derivedByPath[statusIDDraftPath] != "aws-sweep-1" {
		t.Fatalf("derived rows = %+v, want card ids beside the store paths", derived)
	}
}
