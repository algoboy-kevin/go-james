package output_test

import (
	"bytes"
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

	"github.com/algoboy-kevin/go-james/internal/cmd"
	"github.com/algoboy-kevin/go-james/internal/output"
)

// jsonVerbNames enumerates the real root command and returns every verb that
// declares --json, sorted. The set is the root's, not a hand-written
// allow-list: a verb is JSON-capable exactly when cmd.Flags().Lookup("json")
// finds the flag. Cobra's help and completion commands are excluded by that
// test rather than by name.
func jsonVerbNames(t *testing.T) []string {
	t.Helper()
	root := cmd.NewRootCmd(io.Discard, io.Discard)
	names := make([]string, 0, 16)
	for _, verb := range root.Commands() {
		if verb.Flags().Lookup("json") == nil {
			continue
		}
		names = append(names, verb.Name())
	}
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
// state, cost_per_day) so the golden shows the member order a real card row
// carries.
type sampleListRow struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Adapter    string `json:"adapter"`
	State      string `json:"state"`
	CostPerDay string `json:"cost_per_day"`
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

// sampleNextAction mirrors next.Action's JSON shape.
type sampleNextAction struct {
	Code   string   `json:"code"`
	Reason string   `json:"reason"`
	Files  []string `json:"files"`
	Steps  []string `json:"steps"`
}

// sampleCard mirrors model.Card's encoding. Card carries yaml tags only, so
// encoding/json prints its Go field names; the struct below keeps those keys
// so the golden is what a real card actually produces.
type sampleCard struct {
	ID        string         `json:"ID"`
	Name      string         `json:"Name"`
	Adapter   string         `json:"Adapter"`
	Declared  sampleDeclared `json:"Declared"`
	Observed  sampleObserved `json:"Observed"`
	ChangeLog []sampleChange `json:"ChangeLog"`
}

type sampleDeclared struct {
	Purpose      string `json:"Purpose"`
	Notes        string `json:"Notes"`
	Keep         bool   `json:"Keep"`
	KeyPointer   string `json:"KeyPointer"`
	LoginUser    string `json:"LoginUser"`
	Port         int    `json:"Port"`
	Route        string `json:"Route"`
	HourlyRate   string `json:"HourlyRate"`
	MonthlyRate  string `json:"MonthlyRate"`
	RateSource   string `json:"RateSource"`
	DesiredBuild string `json:"DesiredBuild"`
}

type sampleObserved struct {
	State        string `json:"State"`
	Address      string `json:"Address"`
	Size         string `json:"Size"`
	Specs        string `json:"Specs"`
	RunningBuild string `json:"RunningBuild"`
	ProviderID   string `json:"ProviderID"`
}

type sampleChange struct {
	Field string `json:"Field"`
	Verb  string `json:"Verb"`
	How   string `json:"How,omitempty"`
	At    string `json:"At,omitempty"`
}

// sampleCount mirrors status.CountRow's JSON shape.
type sampleCount struct {
	State string `json:"state"`
	Count int    `json:"count"`
}

// sampleCost mirrors status.CostRow's JSON shape. CostRow carries its Finding
// as a value with omitempty, which encoding/json does not honour for structs,
// so every cost row in a real envelope has an all-empty finding member.
type sampleCost struct {
	Card    string          `json:"card"`
	PerDay  string          `json:"per_day"`
	Finding sampleFindingIt `json:"finding"`
}

// sampleFindingIt is the zero value of model.Finding, which a real cost row
// always carries.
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
		Observed:  sampleObserved{State: "active"},
		ChangeLog: []sampleChange{{Field: "state", Verb: "observe", How: "fixture"}},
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
			},
		},
		{
			verb: "check", ok: true,
			payload: []output.Field{{Name: "findings", Value: []output.Finding{sampleFinding()}}},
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
				{Name: "cards", Value: []sampleListRow{{ID: "fixture", Name: "fixture", Adapter: "aws", State: "active", CostPerDay: "2.40"}}},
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
				{Name: "findings", Value: []output.Finding{}},
			},
		},
		{
			verb: "status", ok: true,
			payload: []output.Field{
				{Name: "total", Value: 1},
				{Name: "counts", Value: []sampleCount{{State: "active", Count: 1}}},
				{Name: "costs", Value: []sampleCost{{Card: "fixture", PerDay: "2.40"}}},
				{Name: "stale", Value: []string{}},
				{Name: "mismatches", Value: []string{}},
				{Name: "findings", Value: []output.Finding{}},
				{Name: "derived_findings", Value: []output.Finding{}},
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

// TestContractCoversAllJSONVerbs fails if a JSON-capable verb is born without a
// contract entry, or if the contract names a verb the root does not serve.
// This is the "no verb born outside the contract" gate: adding --json to any
// root command and forgetting Registry fails here.
func TestContractCoversAllJSONVerbs(t *testing.T) {
	root := cmd.NewRootCmd(io.Discard, io.Discard)
	registry := output.Registry()

	// root -> registry: every root verb with --json must be registered.
	for _, verb := range root.Commands() {
		if verb.Flags().Lookup("json") == nil {
			continue
		}
		if !registry.HasVerb(verb.Name()) {
			t.Fatalf("verb %q is on the root with --json but has no contract entry", verb.Name())
		}
	}

	// registry -> root: every contract verb must exist on the root and carry
	// --json, so a stale entry cannot satisfy a new verb.
	for _, verb := range registry.Verbs {
		found, _, err := root.Find([]string{verb.Name})
		if err != nil || found == nil || found.Name() != verb.Name {
			t.Fatalf("registry verb %q is not on the root: %v", verb.Name, err)
		}
		if found.Flags().Lookup("json") == nil {
			t.Fatalf("registry verb %q has no --json flag on the root", verb.Name)
		}
	}

	// The registry is the whole surface: exactly the root's JSON verbs, no
	// duplicates and no entries for verbs the root does not serve.
	rootNames := jsonVerbNames(t)
	registryNames := make([]string, 0, len(registry.Verbs))
	for _, verb := range registry.Verbs {
		registryNames = append(registryNames, verb.Name)
	}
	if !sameNames(rootNames, registryNames) {
		t.Fatalf("contract does not match the root: root --json verbs = %v, registry = %v", rootNames, registryNames)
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

// TestUnregisteredVerbsHaveNoContractEntry pins the wave-14 decision (JMS-48):
// destroy, ssh and tunnel are implemented verbs that are deliberately not on
// the root command, so Registry must not name them. Registry enumerates verbs
// that carry --json on the ROOT command and emit output.Field values; destroy
// is text-only (its --json flag is flag-surface parity) and ssh/tunnel are off
// the front door, so an entry would claim a wire surface that does not exist
// and TestContractFieldsMatchSource would look for a payload nobody emits.
// The name list is the three verbs under test, not a second enumeration of the
// surface. When a later card opens the front door it must add the command and
// its contract entry together: this case then stops exempting that verb, and
// TestContractCoversAllJSONVerbs takes over the pairing.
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
