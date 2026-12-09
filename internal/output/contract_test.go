package output_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/catalog"
	"github.com/algoboy-kevin/go-james/internal/cmd"
	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/output"
)

// walkJSONVerbs enumerates the command tree recursively, because the catalog
// verbs are subcommands of a group rather than top-level verbs. A nested verb
// is named by its full path ("catalog list"), which is also its envelope
// command and its Registry key.
func walkJSONVerbs(commands []*cobra.Command, prefix string, out *[]string) {
	for _, command := range commands {
		switch command.Name() {
		case "help", "completion":
			continue
		}
		name := command.Name()
		if prefix != "" {
			name = prefix + " " + name
		}
		if command.Flags().Lookup("json") != nil {
			*out = append(*out, name)
		}
		walkJSONVerbs(command.Commands(), name, out)
	}
}

// jsonVerbNames enumerates the real root command and returns every verb that
// declares --json, sorted. The set is the root's, not a hand-written
// allow-list: a verb is JSON-capable exactly when cmd.Flags().Lookup("json")
// finds the flag.
func jsonVerbNames(t *testing.T) []string {
	t.Helper()
	root := cmd.NewRootCmd(io.Discard, io.Discard)
	names := make([]string, 0, 16)
	walkJSONVerbs(root.Commands(), "", &names)
	if len(names) == 0 {
		t.Fatal("no command on the root declares --json; the contract would cover an empty surface")
	}
	sort.Strings(names)
	return names
}

// sampleCase is one fixed envelope a verb emits on its success path. The
// values are literals on purpose: no clock, path, machine name or credential,
// so a golden is reproducible on any machine and in any order of runs.
type sampleCase struct {
	verb    string
	ok      bool
	finding any
	payload []output.Field
}

func sampleFinding() output.Finding {
	return output.Finding{Code: "fixture_code", Message: "fixture message", Fix: "fixture fix"}
}

// sampleListRow mirrors internal/cmd.listRow's JSON shape (id, name, adapter,
// state, account, region, path, cost_per_day, size, specs, stale) so the golden
// shows the R37 members verbatim and in order, and the member order a real card
// row carries (JMS-82).
type sampleListRow struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Adapter    string `json:"adapter"`
	State      string `json:"state"`
	Account    string `json:"account"`
	Region     string `json:"region"`
	Path       string `json:"path"`
	CostPerDay string `json:"cost_per_day"`
	// PriceSource is the R50 provenance object, omitted only when a card has
	// no priced component at all.
	PriceSource map[string]string `json:"price_source,omitempty"`
	Size        string            `json:"size"`
	Specs       string            `json:"specs"`
	Stale       bool              `json:"stale"`
}

// sampleCostBreakdown mirrors internal/cmd.showCost (R55/S18 §4): the day
// total, its unit, the parts that sum to it and the inputs a card lacked.
// Parts and Missing are always arrays on the wire, so the golden pins that an
// unpriced card carries [] rather than null.
type sampleCostBreakdown struct {
	Total       string           `json:"total"`
	CurrencyDay string           `json:"currency_day"`
	Parts       []sampleCostPart `json:"parts"`
	Missing     []string         `json:"missing"`
}

// sampleCostPart mirrors internal/cmd.showCostPart: one cost input's kind,
// rate, rate period, share of the day and R50 source word.
type sampleCostPart struct {
	Kind   string `json:"kind"`
	Rate   string `json:"rate"`
	Unit   string `json:"unit"`
	Amount string `json:"amount"`
	Source string `json:"source"`
}

// sampleCatalogRow mirrors internal/cmd.catalogSpecRow: the spec identity,
// shape, region price and seed-vs-overlay provenance in one fixed golden row.
type sampleCatalogRow struct {
	ID           string  `json:"id"`
	InstanceType string  `json:"instance_type"`
	Provider     string  `json:"provider"`
	Arch         string  `json:"arch"`
	VCPU         int     `json:"vcpu"`
	RAMMB        int     `json:"ram_mb"`
	PriceHour    float64 `json:"price_hour"`
	Source       string  `json:"source"`
}

func sampleCatalogEntry() catalog.Entry {
	return catalog.Entry{
		ID: "fixture-spec", InstanceType: "t4g.small", Provider: "aws", Arch: "arm64",
		VCPU: 2, RAMMB: 2048, Date: "2026-12-01",
		Prices: map[string]catalog.Price{
			"us-east-1": {Hour: 0.01, Day: 0.24, Source: "fixture", Date: "2026-12-01"},
		},
	}
}

// sampleSyncProposal mirrors internal/cmd.syncProposal's JSON shape.
type sampleSyncProposal struct {
	Card  string `json:"card"`
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
	How   string `json:"how"`
}

// sampleDuplicateID mirrors status.DuplicateIDPair's JSON shape.
type sampleDuplicateID struct {
	ID    string `json:"id"`
	Card  string `json:"card"`
	Other string `json:"other"`
}

// sampleUnmanaged mirrors status.UnmanagedMarkdown's JSON shape.
type sampleUnmanaged struct {
	Path        string `json:"path"`
	FrontMatter string `json:"front_matter"`
}

// samplePlanChange mirrors internal/cmd.planChangeRow's JSON shape: the plan
// envelope carries proposed changes as a local projection, never the
// untagged propose.Change.
type samplePlanChange struct {
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
	How   string `json:"how"`
}

// samplePlanScope mirrors the envelope's scope member: the card's creation-time
// account and the region set the plan commits to.
type samplePlanScope struct {
	Account string   `json:"account"`
	Regions []string `json:"regions"`
}

// sampleNextAction mirrors next.Action's JSON shape.
type sampleNextAction struct {
	Code   string   `json:"code"`
	Reason string   `json:"reason"`
	Files  []string `json:"files"`
	Steps  []string `json:"steps"`
}

// sampleStatusByCardRow mirrors internal/cmd.statusByCardRow's JSON shape: the
// per-card facts one row of the "status by-card" envelope carries. The four
// members after findings are additive (JMS-89, R34.1): name, the card's own
// mismatches, the advice that card alone needs and its newest observation.
type sampleStatusByCardRow struct {
	Card           string            `json:"card"`
	Path           string            `json:"path"`
	Adapter        string            `json:"adapter"`
	Account        string            `json:"account"`
	Region         string            `json:"region"`
	State          string            `json:"state"`
	PerDay         string            `json:"per_day"`
	PriceSource    map[string]string `json:"price_source,omitempty"`
	Stale          bool              `json:"stale"`
	Findings       []output.Finding  `json:"findings"`
	Name           string            `json:"name"`
	Mismatches     []string          `json:"mismatches"`
	Next           sampleNextAction  `json:"next"`
	LastObservedAt string            `json:"last_observed_at"`
}

// sampleCard mirrors internal/cmd.showCard's local JSON projection: a Go-name
// payload would have meant model.Card was marshalled directly, so every key is
// the snake_case spelling a card uses on disk, and the optional sections are
// null rather than absent (JMS-83).
type sampleCard struct {
	ID           string              `json:"id"`
	Name         string              `json:"name"`
	Adapter      string              `json:"adapter"`
	Declared     sampleDeclared      `json:"declared"`
	Observed     sampleObserved      `json:"observed"`
	Watch        *sampleWatch        `json:"watch"`
	Scope        *sampleScope        `json:"scope"`
	Incarnations []sampleIncarnation `json:"incarnations"`
	ChangeLog    []sampleChange      `json:"change_log"`
}

type sampleDeclared struct {
	Purpose      string `json:"purpose"`
	Notes        string `json:"notes"`
	Keep         bool   `json:"keep"`
	KeyPointer   string `json:"key_pointer"`
	LoginUser    string `json:"login_user"`
	Port         int    `json:"port"`
	Route        string `json:"route"`
	HourlyRate   string `json:"hourly_rate"`
	MonthlyRate  string `json:"monthly_rate"`
	RateSource   string `json:"rate_source"`
	DesiredBuild string `json:"desired_build"`
}

type sampleObserved struct {
	State        string `json:"state"`
	Address      string `json:"address"`
	Size         string `json:"size"`
	Specs        string `json:"specs"`
	RunningBuild string `json:"running_build"`
	ProviderID   string `json:"provider_id"`
}

// sampleWatch mirrors the declared watch block; nil renders null.
type sampleWatch struct {
	Paths     []string `json:"paths"`
	Processes []string `json:"processes"`
	Services  []string `json:"services"`
	Freshness string   `json:"freshness"`
}

// sampleScope mirrors the card's creation scope; nil renders null for a card
// that predates v1.3.0 and cannot say where it lives.
type sampleScope struct {
	Account string `json:"account"`
	Region  string `json:"region"`
}

// sampleIncarnation mirrors one provider incarnation on the wire.
type sampleIncarnation struct {
	N          int    `json:"n"`
	ProviderID string `json:"provider_id"`
}

type sampleChange struct {
	Field string `json:"field"`
	Verb  string `json:"verb"`
	How   string `json:"how"`
	At    string `json:"at"`
}

// sampleDerived mirrors internal/cmd.derivedJSON: the R35.2 top-level member
// projected from the same status.DerivedSection the text row prints. The
// fixture declares no watch block, so the watch-dependent values are the
// literal UNKNOWN while liveness follows observed.state.
type sampleDerived struct {
	Card       string   `json:"card"`
	Liveness   string   `json:"liveness"`
	Freshness  string   `json:"freshness"`
	ServiceSet []string `json:"service_set"`
}

func sampleDerivedValue() sampleDerived {
	return sampleDerived{
		Card:       "fixture",
		Liveness:   "live",
		Freshness:  "UNKNOWN",
		ServiceSet: []string{"UNKNOWN"},
	}
}

// sampleCount mirrors status.CountRow's JSON shape.
type sampleCount struct {
	State string `json:"state"`
	Count int    `json:"count"`
}

// sampleCost mirrors status.CostRow's JSON shape. CostRow carries its Finding
// as a pointer with omitempty, so a priced row marshals without a finding
// member while a refused source keeps the full finding.
type sampleCost struct {
	Card        string            `json:"card"`
	PerDay      string            `json:"per_day"`
	PriceSource map[string]string `json:"price_source,omitempty"`
	Finding     *sampleFindingIt  `json:"finding,omitempty"`
}

// sampleFindingIt mirrors model.Finding's JSON shape; the pointer in sampleCost
// is what lets encoding/json omit an absent finding.
type sampleFindingIt struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
	Fix      string `json:"fix"`
}

func sampleCardValue() sampleCard {
	return sampleCard{
		ID:      "fixture",
		Name:    "fixture",
		Adapter: "aws",
		Declared: sampleDeclared{
			Purpose:    "fixture",
			RateSource: "manual",
			HourlyRate: "0.10",
		},
		Observed:     sampleObserved{State: "active"},
		Scope:        &sampleScope{Account: "fixture-profile", Region: "us-east-1"},
		Incarnations: []sampleIncarnation{{N: 1, ProviderID: "i-fixture"}},
		ChangeLog:    []sampleChange{{Field: "state", Verb: "observe", How: "fixture"}},
	}
}

func sampleNextActionValue() sampleNextAction {
	return sampleNextAction{
		Code:   "fixture_code",
		Reason: "fixture reason",
		Files:  []string{"fixture"},
		Steps:  []string{"fixture step"},
	}
}

// contractSamples is the fixed, non-secret payload the goldens are built
// from. Field order here must equal registry order; the golden test checks it.
func contractSamples() []sampleCase {
	return []sampleCase{
		{
			verb: "adapters", ok: true,
			payload: []output.Field{
				{Name: "providers", Value: []string{"aws"}},
				{Name: "flags", Value: map[string][]string{"aws": {"--json"}}},
				// The capability table is derived from internal/gates, so the
				// golden pins the real verbs, the real gaps and the real S10
				// action list instead of a hand-copied fixture (R54).
				{Name: "capabilities", Value: []gates.Capability{gates.Capabilities("aws")}},
			},
		},
		{
			verb: "catalog list", ok: true,
			payload: []output.Field{
				{Name: "specs", Value: []sampleCatalogRow{{ID: "fixture-spec", InstanceType: "t4g.small", Provider: "aws", Arch: "arm64", VCPU: 2, RAMMB: 2048, PriceHour: 0.01, Source: "seed"}}},
				{Name: "findings", Value: []output.Finding{}},
			},
		},
		{
			verb: "catalog refresh", ok: true,
			payload: []output.Field{
				{Name: "specs", Value: []sampleCatalogRow{{ID: "fixture-spec", InstanceType: "t4g.small", Provider: "aws", Arch: "arm64", VCPU: 2, RAMMB: 2048, PriceHour: 0.01, Source: "seed"}}},
				{Name: "source", Value: "fixture-path.json"},
				{Name: "findings", Value: []output.Finding{}},
			},
		},
		{
			verb: "catalog show", ok: true,
			payload: []output.Field{
				{Name: "spec", Value: sampleCatalogEntry()},
				{Name: "source", Value: "seed"},
				{Name: "findings", Value: []output.Finding{}},
			},
		},
		{
			verb: "check", ok: true,
			payload: []output.Field{{Name: "findings", Value: []output.Finding{sampleFinding()}}},
		},
		{
			verb: "destroy", ok: true,
			payload: []output.Field{
				{Name: "plan_id", Value: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"},
				{Name: "verb", Value: "destroy"},
				{Name: "card", Value: "fixture"},
				{Name: "scope", Value: samplePlanScope{Account: "fixture-profile", Regions: []string{"us-east-1"}}},
				{Name: "adapter", Value: "aws"},
				{Name: "account", Value: "fixture-profile"},
				{Name: "regions", Value: []string{"us-east-1"}},
				{Name: "instance_id", Value: "i-fixture"},
				{Name: "changes", Value: []samplePlanChange{{Field: "state", From: "active", To: "stopped", How: "fixture"}}},
				{Name: "cost_delta", Value: "0.00"},
				{Name: "price_source", Value: map[string]string{"instance": "manual"}},
				{Name: "expires_at", Value: "2026-12-01T12:15:00Z"},
				{Name: "requires_approval", Value: true},
				{Name: "source", Value: "aws ec2 describe-instances"},
				{Name: "summary", Value: "destroy plan for card fixture on adapter aws account fixture-profile regions us-east-1 instance i-fixture"},
			},
		},
		{
			verb: "doctor", ok: true,
			payload: []output.Field{
				{Name: "store_ok", Value: true},
				{Name: "card_count", Value: 1},
				{Name: "unmanaged_count", Value: 0},
				{Name: "schema_version", Value: output.ContractVersion},
				{Name: "unmanaged", Value: []sampleUnmanaged{{Path: "fixture.md", FrontMatter: "---\nname: fixture\n---"}}},
				{Name: "duplicate_ids", Value: []sampleDuplicateID{{ID: "fixture", Card: "fixture", Other: "fixture"}}},
				{Name: "findings", Value: []output.Finding{}},
				{Name: "health_findings", Value: []output.Finding{}},
			},
		},
		{
			verb: "list", ok: true,
			payload: []output.Field{
				{Name: "cards", Value: []sampleListRow{{ID: "fixture", Name: "fixture", Adapter: "aws", State: "active", Account: "dev-profile", Region: "us-east-1", Path: "machines/fixture.yaml", CostPerDay: "2.40", PriceSource: map[string]string{"instance": "manual"}, Size: "t4g.small", Specs: "2 vCPU / 2048 MiB", Stale: false}}},
				{Name: "findings", Value: []output.Finding{}},
			},
		},
		{
			verb: "next", ok: true,
			payload: []output.Field{{Name: "action", Value: sampleNextActionValue()}},
		},
		{
			verb: "observe", ok: true,
			payload: []output.Field{
				{Name: "card", Value: "fixture"},
				{Name: "field", Value: "state"},
				{Name: "how", Value: "fixture"},
			},
		},
		{
			verb: "plan", ok: true,
			payload: []output.Field{
				{Name: "plan_id", Value: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"},
				{Name: "verb", Value: "stop"},
				{Name: "card", Value: "fixture"},
				{Name: "scope", Value: samplePlanScope{Account: "fixture-profile", Regions: []string{"us-east-1"}}},
				{Name: "adapter", Value: "aws"},
				{Name: "account", Value: "fixture-profile"},
				{Name: "regions", Value: []string{"us-east-1"}},
				{Name: "instance_id", Value: "i-fixture"},
				{Name: "changes", Value: []samplePlanChange{{Field: "state", From: "active", To: "stopped", How: "fixture"}}},
				{Name: "cost_delta", Value: "0.00"},
				{Name: "price_source", Value: map[string]string{"instance": "manual"}},
				{Name: "expires_at", Value: "2026-12-01T12:15:00Z"},
				{Name: "requires_approval", Value: true},
				{Name: "source", Value: "aws ec2 describe-instances"},
				{Name: "summary", Value: "stop plan for card fixture on adapter aws account fixture-profile regions us-east-1 instance i-fixture"},
			},
		},
		{
			verb: "set", ok: true,
			payload: []output.Field{
				{Name: "card", Value: "fixture"},
				{Name: "field", Value: "purpose"},
				{Name: "value", Value: "fixture"},
			},
		},
		{
			verb: "show", ok: true,
			payload: []output.Field{
				{Name: "card", Value: sampleCardValue()},
				{Name: "body", Value: "# fixture\n"},
				{Name: "section", Value: ""},
				{Name: "cost_per_day", Value: "2.40"},
				{Name: "cost", Value: sampleCostBreakdown{
					Total:       "2.40",
					CurrencyDay: "USD",
					Parts: []sampleCostPart{{
						Kind:   "instance",
						Rate:   "0.10",
						Unit:   "hour",
						Amount: "2.40",
						Source: "manual",
					}},
					Missing: []string{},
				}},
				{Name: "price_source", Value: map[string]string{"instance": "manual"}},
				{Name: "findings", Value: []output.Finding{}},
				{Name: "derived", Value: sampleDerivedValue()},
			},
		},
		{
			verb: "ssh", ok: true,
			payload: []output.Field{
				{Name: "argv", Value: []string{"ssh", "-o", "ConnectTimeout=10", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=accept-new", "-p", "22", "-i", "fixture-key-path", "fixture@203.0.113.10"}},
				{Name: "host", Value: "203.0.113.10"},
				{Name: "port", Value: 22},
				{Name: "user", Value: "fixture"},
				{Name: "key_path", Value: "fixture-key-path"},
			},
		},
		{
			verb: "status", ok: true,
			payload: []output.Field{
				{Name: "total", Value: 1},
				{Name: "counts", Value: []sampleCount{{State: "active", Count: 1}}},
				{Name: "costs", Value: []sampleCost{{Card: "fixture", PerDay: "2.40", PriceSource: map[string]string{"instance": "manual"}}}},
				{Name: "cost_total", Value: "2.40"},
				{Name: "excluded_fixture", Value: 0},
				{Name: "stale", Value: []string{}},
				{Name: "mismatches", Value: []string{}},
				{Name: "findings", Value: []output.Finding{}},
				{Name: "derived_findings", Value: []output.Finding{}},
				{Name: "next", Value: sampleNextActionValue()},
				{Name: "derived", Value: []sampleDerived{sampleDerivedValue()}},
			},
		},
		{
			verb: "status by-card", ok: true,
			payload: []output.Field{
				{Name: "cards", Value: []sampleStatusByCardRow{{
					Card: "fixture", Path: "fixture.yaml", Adapter: "aws",
					Account: "fixture-profile", Region: "us-east-1",
					State: "active", PerDay: "2.40",
					PriceSource:    map[string]string{"instance": "manual"},
					Findings:       []output.Finding{},
					Name:           "fixture",
					Mismatches:     []string{},
					Next:           sampleNextActionValue(),
					LastObservedAt: "2026-01-02T03:04:05Z",
				}}},
				{Name: "findings", Value: []output.Finding{}},
				{Name: "next", Value: sampleNextActionValue()},
			},
		},
		{
			verb: "sync", ok: true,
			payload: []output.Field{
				{Name: "adapter", Value: "aws"},
				{Name: "account", Value: ""},
				{Name: "regions", Value: []string{"us-east-1"}},
				{Name: "max_age", Value: "0"},
				{Name: "proposals", Value: []sampleSyncProposal{{Card: "fixture", Field: "state", From: "stopped", To: "active", How: "fixture"}}},
				{Name: "skipped", Value: []string{}},
				{Name: "findings", Value: []output.Finding{}},
			},
		},
		{
			verb: "tunnel", ok: true,
			payload: []output.Field{
				{Name: "argv", Value: []string{"ssh", "-o", "ConnectTimeout=10", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=accept-new", "-N", "-L", "15432:127.0.0.1:5432", "-p", "22", "-i", "fixture-key-path", "fixture@203.0.113.10"}},
				{Name: "host", Value: "203.0.113.10"},
				{Name: "port", Value: 22},
				{Name: "user", Value: "fixture"},
				{Name: "key_path", Value: "fixture-key-path"},
				{Name: "forward", Value: "15432:127.0.0.1:5432"},
			},
		},
		{
			verb: "preflight", ok: true,
			payload: []output.Field{
				{Name: "card", Value: "fixture"},
				{Name: "adapter", Value: "aws"},
				// One verdict per required action, carrying the plan's own
				// codes (R53.3). The golden pins the wire spelling: an OK
				// action carries no code member at all.
				{Name: "verdicts", Value: []gates.PreflightVerdict{
					{
						Verb: "start", Action: "ec2:StartInstances", Verdict: gates.VerdictOK,
						Scope: gates.ProbeScope{Account: "fixture-profile", Region: "us-east-1"},
					},
					{
						Verb: "start", Action: "ec2:DescribeVolumes", Verdict: gates.VerdictPartial,
						Code:  gates.PolicyPartialCode,
						Scope: gates.ProbeScope{Account: "fixture-profile", Region: "us-east-1"},
					},
				}},
			},
		},
		{
			verb: "validate", ok: true,
			payload: []output.Field{{Name: "findings", Value: []output.Finding{}}},
		},
		{
			verb: "version", ok: true,
			payload: []output.Field{{Name: "version", Value: "1.2.3"}},
		},
	}
}

// sampleFor returns the fixed envelope case for a verb.
func sampleFor(verb string) (sampleCase, error) {
	for _, sample := range contractSamples() {
		if sample.verb == verb {
			return sample, nil
		}
	}
	return sampleCase{}, fmt.Errorf("no fixed sample envelope for verb %q", verb)
}

// goldenPath is the fixture path for one verb. Goldens live in the module
// root's testdata/json, two levels above the package directory the test runs in.
func goldenPath(verb, ext string) string {
	return filepath.Join("..", "..", "testdata", "json", verb+"."+ext)
}

// payloadNames returns the payload member names in printed order.
func payloadNames(t *testing.T, data []byte) []string {
	t.Helper()
	fields, err := output.Fields(data)
	if err != nil {
		t.Fatalf("Fields(%q): %v", data, err)
	}
	names := make([]string, 0, len(fields))
	for _, field := range fields {
		names = append(names, field.Name)
	}
	return names
}

// sameNames reports whether got and want hold the same names in the same order.
func sameNames(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// wireAliasParent reports whether name is a flag-selected wire surface:
// "<command path> <flag>" where the parent resolves on the root and declares a
// bool --<flag>. The registry names wire surfaces, so a second envelope emitted
// by a flag on a real command ("status by-card") is registered under the name
// its header prints, even though cobra serves it as `status --by-card`. The
// second result is true only when the parent also carries --json.
func wireAliasParent(root *cobra.Command, name string) (*cobra.Command, bool) {
	idx := strings.LastIndex(name, " ")
	if idx <= 0 {
		return nil, false
	}
	parent, _, err := root.Find(strings.Fields(name[:idx]))
	if err != nil || parent == nil {
		return nil, false
	}
	flag := parent.Flags().Lookup(name[idx+1:])
	if flag == nil || flag.Value.Type() != "bool" {
		return nil, false
	}
	return parent, parent.Flags().Lookup("json") != nil
}

// TestContractCoversAllJSONVerbs fails if a JSON-capable verb is born without a
// contract entry, or if the contract names a verb the root does not serve.
// This is the "no verb born outside the contract" gate: adding --json to any
// root command and forgetting Registry fails here.
func TestContractCoversAllJSONVerbs(t *testing.T) {
	root := cmd.NewRootCmd(io.Discard, io.Discard)
	registry := output.Registry()

	// root -> registry: every root verb with --json, including a verb nested
	// under a command group, must be registered under its full path.
	for _, name := range jsonVerbNames(t) {
		if !registry.HasVerb(name) {
			t.Fatalf("verb %q is on the root with --json but has no contract entry", name)
		}
	}

	// registry -> root: every contract verb must exist on the root and carry
	// --json, so a stale entry cannot satisfy a new verb. strings.Fields turns
	// a path name such as "catalog show" into cobra's argv segments.
	for _, verb := range registry.Verbs {
		found, _, err := root.Find(strings.Fields(verb.Name))
		if err != nil || found == nil || found.Name() != verb.Name[strings.LastIndex(verb.Name, " ")+1:] {
			if _, alias := wireAliasParent(root, verb.Name); !alias {
				t.Fatalf("registry verb %q is neither on the root nor a --json flag-selected wire name: %v", verb.Name, err)
			}
			continue
		}
		if found.Flags().Lookup("json") == nil {
			t.Fatalf("registry verb %q has no --json flag on the root", verb.Name)
		}
	}

	// The registry is the whole surface: exactly the root's JSON verbs, no
	// duplicates and no entries for verbs the root does not serve. A
	// flag-selected wire name is served by its parent command and is compared
	// through that parent, never as a second root verb.
	rootNames := jsonVerbNames(t)
	registryNames := make([]string, 0, len(registry.Verbs))
	for _, verb := range registry.Verbs {
		if _, alias := wireAliasParent(root, verb.Name); alias {
			continue
		}
		registryNames = append(registryNames, verb.Name)
	}
	if !sameNames(rootNames, registryNames) {
		t.Fatalf("contract does not match the root: root --json verbs = %v, registry = %v", rootNames, registryNames)
	}
}

// TestWireAliasNeedsABoolFlag makes the alias rule discriminating: only a real
// command that carries --json and declares the named bool flag is a wire
// surface. A missing parent, a missing flag, a non-bool flag and a parent
// without --json all fall back to "not a verb".
func TestWireAliasNeedsABoolFlag(t *testing.T) {
	root := cmd.NewRootCmd(io.Discard, io.Discard)
	if parent, ok := wireAliasParent(root, "status by-card"); !ok || parent.Name() != "status" {
		t.Fatalf("status by-card is not recognised as a flag-selected wire name (parent %v, ok %v)", parent, ok)
	}
	for _, name := range []string{"status", "status no-such-flag", "check by-card", "no-such-verb by-card"} {
		if _, ok := wireAliasParent(root, name); ok {
			t.Errorf("%q was accepted as a flag-selected wire name", name)
		}
	}
}

// TestContractGoldenEnvelopes checks every registry verb's golden envelope:
// the header is pinned to the contract version, the command is the verb, and
// the golden is exactly what BuildEnvelope renders from the fixed sample
// values. A field added or reordered in internal/cmd therefore has to be
// paired with a contract entry and a regenerated golden.
func TestContractGoldenEnvelopes(t *testing.T) {
	registry := output.Registry()
	for _, verb := range registry.Verbs {
		t.Run(verb.Name, func(t *testing.T) {
			path := goldenPath(verb.Name, "json")
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read golden %s: %v", path, err)
			}
			text := string(raw)
			if !strings.HasSuffix(text, "\n") || strings.Count(text, "\n") != 1 {
				t.Fatalf("%s is not exactly one newline-terminated line: %q", path, text)
			}
			data := bytes.TrimSuffix(raw, []byte("\n"))

			h, _, err := output.DecodeEnvelope(data)
			if err != nil {
				t.Fatalf("DecodeEnvelope(%s): %v", path, err)
			}
			if h.Schema != output.ContractVersion {
				t.Fatalf("%s schema = %d, want contract version %d", path, h.Schema, output.ContractVersion)
			}
			if h.Command != verb.Name {
				t.Fatalf("%s command = %q, want %q", path, h.Command, verb.Name)
			}

			sample, err := sampleFor(verb.Name)
			if err != nil {
				t.Fatal(err)
			}
			if !sample.ok {
				t.Fatalf("fixed sample for %q must be a success envelope", verb.Name)
			}
			got, err := output.BuildEnvelope(sample.verb, sample.ok, sample.finding, sample.payload...)
			if err != nil {
				t.Fatalf("BuildEnvelope(%s): %v", verb.Name, err)
			}
			if string(got)+"\n" != text {
				t.Fatalf("%s is stale: want %s, got %s", path, append(append([]byte(nil), got...), '\n'), raw)
			}

			// The golden's payload order is the registry's payload order.
			names := payloadNames(t, data)
			if !sameNames(names, verb.Fields) {
				t.Fatalf("%s payload fields = %v, contract = %v", path, names, verb.Fields)
			}
		})
	}
}

// TestListGoldenCarriesRowShape is R37.4: the checked-in `list` golden records
// the two row members R37 adds, and its `schema` stays 1 because the addition
// breaks no v1.3.0 reader (S9 §7).
func TestListGoldenCarriesRowShape(t *testing.T) {
	raw := mustRead(t, goldenPath("list", "json"))
	h, fields, err := output.DecodeEnvelope(bytes.TrimSuffix(raw, []byte("\n")))
	if err != nil {
		t.Fatalf("decode list golden: %v", err)
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(fields["cards"], &rows); err != nil {
		t.Fatalf("decode golden cards: %v; raw=%s", err, fields["cards"])
	}
	if len(rows) != 1 {
		t.Fatalf("golden carries %d rows, want 1: %s", len(rows), fields["cards"])
	}
	_, hasSize := rows[0]["size"]
	_, hasSpecs := rows[0]["specs"]
	if h.Schema != 1 || !hasSize || !hasSpecs {
		t.Fatalf("list golden schema=%d size=%v specs=%v: want schema 1 carrying both row members (contract version %d)",
			h.Schema, hasSize, hasSpecs, output.SchemaVersion)
	}
}

// TestContractGoldenText checks the stable text rendering of each golden
// envelope: header, verb and the registry's field order, one trailing newline.
// It never captures live status or doctor output, so a goldens file cannot go
// stale because a card changed.
func TestContractGoldenText(t *testing.T) {
	registry := output.Registry()
	for _, verb := range registry.Verbs {
		t.Run(verb.Name, func(t *testing.T) {
			path := goldenPath(verb.Name, "txt")
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read golden %s: %v", path, err)
			}
			want := fmt.Sprintf("schema=%d command=%s ok=true fields=%s\n",
				output.ContractVersion, verb.Name, strings.Join(verb.Fields, ","))
			if string(raw) != want {
				t.Fatalf("%s = %q, want %q", path, raw, want)
			}
		})
	}
}

// TestContractVersionPin fails if either version number moves: the contract's
// own version and the version every golden was rendered with.
func TestContractVersionPin(t *testing.T) {
	if output.SchemaVersion != output.ContractVersion {
		t.Fatalf("SchemaVersion = %d, contract version = %d; moving one breaks the wire version",
			output.SchemaVersion, output.ContractVersion)
	}
	registry := output.Registry()
	if registry.Version != output.ContractVersion {
		t.Fatalf("registry version = %d, contract version = %d", registry.Version, output.ContractVersion)
	}

	matches, err := filepath.Glob(filepath.Join("..", "..", "testdata", "json", "*.json"))
	if err != nil {
		t.Fatalf("glob goldens: %v", err)
	}
	if len(matches) != len(registry.Verbs) {
		t.Fatalf("found %d envelope goldens for %d registry verbs", len(matches), len(registry.Verbs))
	}
	for _, path := range matches {
		h, _, err := output.DecodeEnvelope(mustRead(t, path))
		if err != nil {
			t.Fatalf("DecodeEnvelope(%s): %v", path, err)
		}
		if h.Schema != output.SchemaVersion {
			t.Fatalf("%s schema = %d, want %d", path, h.Schema, output.SchemaVersion)
		}
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return raw
}

// TestContractFieldsMatchSource closes the gap between the registry and the
// emitter: a payload field added to internal/cmd without a contract entry, or
// a registry field no emitter produces, is a finding here. It checks names
// (not byte order — the goldens pin order) across every non-test command file.
func TestContractFieldsMatchSource(t *testing.T) {
	registry := output.Registry()
	known := make(map[string]bool)
	for _, verb := range registry.Verbs {
		for _, field := range verb.Fields {
			known[field] = true
		}
	}
	seen := make(map[string]bool)
	paths, err := filepath.Glob(filepath.Join("..", "..", "internal", "cmd", "*.go"))
	if err != nil {
		t.Fatalf("glob command sources: %v", err)
	}
	if len(paths) == 0 {
		t.Fatal("no internal/cmd sources found; contract field guard proved nothing")
	}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			sel, ok := lit.Type.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Field" {
				return true
			}
			if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "output" {
				return true
			}
			for _, elt := range lit.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				key, ok := kv.Key.(*ast.Ident)
				if !ok || key.Name != "Name" {
					continue
				}
				value, ok := kv.Value.(*ast.BasicLit)
				if !ok || value.Kind != token.STRING {
					continue
				}
				name, err := strconv.Unquote(value.Value)
				if err != nil {
					t.Errorf("unquote field %q in %s: %v", value.Value, path, err)
					continue
				}
				seen[name] = true
				if !known[name] {
					t.Errorf("%s: payload field %q is not in the contract registry", path, name)
				}
			}
			return true
		})
	}
	for field := range known {
		if !seen[field] {
			t.Errorf("registry field %q is not emitted by any internal/cmd source", field)
		}
	}
}

// TestUnregisteredVerbsHaveNoContractEntry keeps the pairing guard for the
// three verbs wave 14 exempted. JMS-80 lifted that exemption: destroy, ssh and
// tunnel carry --json on the root and emit output.Field payloads, so each must
// now have a Registry entry. The body keeps both directions — an entry for a
// verb absent from the root is still refused, and a JSON-capable verb on the
// root demands an entry — while TestContractCoversAllJSONVerbs re-enumerates
// the whole surface.
func TestUnregisteredVerbsHaveNoContractEntry(t *testing.T) {
	root := cmd.NewRootCmd(io.Discard, io.Discard)
	registry := output.Registry()
	for _, name := range []string{"destroy", "ssh", "tunnel"} {
		onRoot, jsonCapable := false, false
		for _, verb := range root.Commands() {
			if verb.Name() == name {
				onRoot = true
				jsonCapable = verb.Flags().Lookup("json") != nil
				break
			}
		}
		if !onRoot {
			if registry.HasVerb(name) {
				t.Fatalf("verb %q is in Registry but not on the root command: a verb absent from the front door has no wire surface; add the command and its contract entry together", name)
			}
			continue
		}
		if !jsonCapable {
			continue // a text-only verb on the root still has no wire surface
		}
		if !registry.HasVerb(name) {
			t.Fatalf("verb %q carries --json on the root but has no contract entry", name)
		}
	}
}

// unregisteredJSONVerbs is the guard both the wave-14 exemption test and the
// synthetic negative proof use: any command with --json whose full path is not
// in Registry is an unpaired wire surface.
func unregisteredJSONVerbs(root *cobra.Command, registry output.Contract) []string {
	var names []string
	walkJSONVerbs(root.Commands(), "", &names)
	unpaired := make([]string, 0, len(names))
	for _, name := range names {
		if !registry.HasVerb(name) {
			unpaired = append(unpaired, name)
		}
	}
	return unpaired
}

// TestJSONVerbWithoutEntryIsRefused proves the guard still refuses a verb born
// with --json and no Registry entry. The synthetic root is not the real front
// door: it exists only to make the guard fail on a known-orphan verb.
func TestJSONVerbWithoutEntryIsRefused(t *testing.T) {
	root := &cobra.Command{Use: "james"}
	orphan := &cobra.Command{Use: "orphan"}
	orphan.Flags().Bool("json", false, "print one versioned JSON envelope")
	root.AddCommand(orphan)
	got := unregisteredJSONVerbs(root, output.Registry())
	if len(got) != 1 || got[0] != "orphan" {
		t.Fatalf("guard returned %v, want [orphan]", got)
	}
	if unpaired := unregisteredJSONVerbs(cmd.NewRootCmd(io.Discard, io.Discard), output.Registry()); len(unpaired) != 0 {
		t.Fatalf("real root has unpaired JSON verbs: %v", unpaired)
	}
}

// allRootVerbNames is the exhaustive command-tree enumeration the envelope
// harness uses. It names nested verbs by their full path so a catalog verb is
// classified exactly like a top-level verb.
func allRootVerbNames(t *testing.T) []string {
	t.Helper()
	root := cmd.NewRootCmd(io.Discard, io.Discard)
	names := make([]string, 0, 24)
	var walk func([]*cobra.Command, string)
	walk = func(commands []*cobra.Command, prefix string) {
		for _, command := range commands {
			switch command.Name() {
			case "help", "completion":
				continue
			}
			name := command.Name()
			if prefix != "" {
				name = prefix + " " + name
			}
			names = append(names, name)
			walk(command.Commands(), name)
		}
	}
	walk(root.Commands(), "")
	sort.Strings(names)
	return names
}
