package status_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/next"
	"github.com/algoboy-kevin/go-james/internal/status"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// seededCard renders a strict-decodable card with a quoted observation stamp,
// a named cost source and an optional build mismatch. It contains no
// credential value and never points at the real ~/.james.
func seededCard(id, state, rateSource, desired, running, at string) string {
	return fmt.Sprintf(`---
id: %s
name: %s
adapter: aws
declared:
  purpose: seeded fixture
  rate_source: %s
  hourly_rate: "0.10"
  desired_build: %s
observed:
  state: %s
  running_build: %s
  provider_id: i-fixture
change_log:
  - field: state
    verb: observe
    how: james observe --adapter aws
    at: "%s"
---
# seeded body
`, id, id, quote(rateSource), quote(desired), quote(state), quote(running), at)
}

func quote(s string) string {
	if s == "" {
		return `""`
	}
	return `"` + s + `"`
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// memStore is the test's read-only view of the seeded temp store.
type memStore struct{ files map[string][]byte }

func (s memStore) List() ([]string, error) {
	out := make([]string, 0, len(s.files))
	for name := range s.files {
		out = append(out, name)
	}
	sort.Strings(out)
	return out, nil
}

func (s memStore) Read(name string) ([]byte, error) {
	data, ok := s.files[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	return data, nil
}

func writeStore(t *testing.T, files map[string]string) (string, map[string][]byte) {
	t.Helper()
	dir := t.TempDir()
	machines := filepath.Join(dir, "machines")
	if err := os.Mkdir(machines, 0o755); err != nil {
		t.Fatal(err)
	}
	bytesByPath := make(map[string][]byte, len(files))
	for name, body := range files {
		path := filepath.Join(dir, name)
		key := name
		if name != "config.yaml" {
			path = filepath.Join(machines, name)
			key = "machines/" + name
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		bytesByPath[key] = []byte(body)
	}
	return dir, bytesByPath
}

func assertIdentical(t *testing.T, dir string, before map[string][]byte) {
	t.Helper()
	after := make(map[string][]byte)
	entries, err := os.ReadDir(filepath.Join(dir, "machines"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, "machines", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		after["machines/"+e.Name()] = data
	}
	wantCount := len(before)
	if _, hasConfig := before["config.yaml"]; hasConfig {
		wantCount-- // config.yaml is checked separately below
	}
	if len(after) != wantCount {
		t.Fatalf("store file count changed: before %d, after %d", wantCount, len(after))
	}
	for name, data := range before {
		if name == "config.yaml" {
			continue
		}
		if !bytes.Equal(data, after[name]) {
			t.Fatalf("store file %s changed during a read-only rule", name)
		}
	}
	if cfg, ok := before["config.yaml"]; ok {
		got, err := os.ReadFile(filepath.Join(dir, "config.yaml"))
		if err != nil || !bytes.Equal(got, cfg) {
			t.Fatalf("config.yaml changed during a read-only rule: %v", err)
		}
	}
}

// TestPricedCostRowOmitsFinding is JMS-73: a priced row's JSON carries no
// finding member, while an unpriced card still reports its full finding and
// still appears in the dashboard findings array.
func TestPricedCostRowOmitsFinding(t *testing.T) {
	cards := []status.Card{
		{Path: "machines/priced.yaml", Card: model.Card{Declared: model.DeclaredFields{RateSource: "manual", HourlyRate: "0.10"}}},
		{Path: "machines/unpriced.yaml", Card: model.Card{}},
	}
	dash := status.Build(status.Input{Cards: cards})
	if len(dash.Costs) != 2 {
		t.Fatalf("costs = %+v, want two rows", dash.Costs)
	}
	priced, unpriced := dash.Costs[0], dash.Costs[1]
	if priced.Card != "machines/priced.yaml" || priced.PerDay != "2.40" {
		t.Fatalf("priced row = %+v", priced)
	}
	if priced.Finding != nil {
		t.Fatalf("priced row finding = %+v, want nil", priced.Finding)
	}
	if unpriced.Finding == nil || unpriced.Finding.Code != status.RateSourceCode {
		t.Fatalf("unpriced row finding = %+v, want %q", unpriced.Finding, status.RateSourceCode)
	}
	if unpriced.Finding.Card != "machines/unpriced.yaml" {
		t.Fatalf("unpriced finding card = %q, want the store path", unpriced.Finding.Card)
	}
	if len(dash.Findings) != 1 || dash.Findings[0].Card != "machines/unpriced.yaml" {
		t.Fatalf("dashboard findings = %+v, want the one unpriced finding", dash.Findings)
	}

	raw, err := json.Marshal(priced)
	if err != nil {
		t.Fatalf("marshal priced row: %v", err)
	}
	if want := `{"card":"machines/priced.yaml","per_day":"2.40","price_source":{"instance":"manual"}}`; string(raw) != want {
		t.Fatalf("priced row JSON = %s, want %s", raw, want)
	}
	rows, err := json.Marshal(dash.Costs)
	if err != nil {
		t.Fatalf("marshal costs: %v", err)
	}
	if got := strings.Count(string(rows), `"finding"`); got != 1 {
		t.Fatalf("costs JSON has %d finding members, want exactly the unpriced one: %s", got, rows)
	}
}

// TestDashboardFromSeededStore proves counts by state, a stale list derived
// from status.Stale, mismatches and one next action from the same seeded temp
// store. The whole pass is read-only.
func TestDashboardFromSeededStore(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	maxAge := 24 * time.Hour
	files := map[string]string{
		"a.yaml": seededCard("a", "active", "manual", "v2", "v1", stamp(now.Add(-2*time.Hour))),
		"b.yaml": seededCard("b", "stopped", "manual", "", "", stamp(now.Add(-48*time.Hour))),
		"c.yaml": seededCard("c", "active", "", "", "", stamp(now.Add(-1*time.Hour))),
		"d.yaml": seededCard("d", "", "manual", "", "", ""),
	}
	dir, before := writeStore(t, files)

	var cards []status.Card
	for name, data := range before {
		var card model.Card
		_, findings := yamlio.Decode(name, data, &card)
		if len(findings) != 0 {
			t.Fatalf("seeded card %s does not decode: %v", name, findings)
		}
		cards = append(cards, status.Card{Path: name, Card: card})
	}
	sort.Slice(cards, func(i, j int) bool { return cards[i].Path < cards[j].Path })

	in := status.Input{Cards: cards, MaxAge: maxAge, Now: now}
	got := status.Build(in)
	if got.Total != 4 {
		t.Fatalf("total = %d, want 4", got.Total)
	}
	wantCounts := map[string]int{"active": 2, "stopped": 1}
	if len(got.Counts) != len(wantCounts) {
		t.Fatalf("counts = %+v, want %+v", got.Counts, wantCounts)
	}
	for _, row := range got.Counts {
		if wantCounts[row.State] != row.Count {
			t.Fatalf("count for %q = %d, want %d", row.State, row.Count, wantCounts[row.State])
		}
	}

	wantStale := []string{"machines/b.yaml", "machines/d.yaml"}
	if !equalStrings(got.Stale, wantStale) {
		t.Fatalf("stale = %q, want %q", got.Stale, wantStale)
	}
	if !status.Stale(stamp(now.Add(-48*time.Hour)), maxAge, now) {
		t.Fatal("status.Stale disagrees: a 48h-old stamp must be stale at 24h")
	}
	if status.Stale(stamp(now.Add(-2*time.Hour)), maxAge, now) {
		t.Fatal("status.Stale disagrees: a 2h-old stamp must be fresh at 24h")
	}
	if !equalStrings(got.Mismatches, []string{"machines/a.yaml"}) {
		t.Fatalf("mismatches = %q, want machines/a.yaml", got.Mismatches)
	}

	var costA, costC string
	for _, row := range got.Costs {
		switch row.Card {
		case "machines/a.yaml":
			costA = row.PerDay
		case "machines/c.yaml":
			costC = row.PerDay
			if row.Finding == nil || row.Finding.Code != status.RateSourceCode {
				t.Fatalf("unpriced card finding = %+v, want %q", row.Finding, status.RateSourceCode)
			}
		}
	}
	if costA != "2.40" || costC != status.Unknown {
		t.Fatalf("cost/day a=%q c=%q, want 2.40 and %q", costA, costC, status.Unknown)
	}

	// Feed the same store through the merged gates and the pure next rule.
	result := gates.Check(gates.Options{Store: memStore{before}, MaxAge: maxAge, Now: now})
	if result.Err != nil {
		t.Fatalf("gates.Check: %v", result.Err)
	}
	action := next.Next(next.Input{Findings: result.Findings, Cards: []string{"machines/a.yaml"}})
	if action.Code == "" || len(action.Steps) == 0 || len(action.Steps) != len(next.Next(next.Input{Findings: result.Findings}).Steps) {
		t.Fatalf("expected exactly one action with fixed steps, got %+v", action)
	}
	if action.Code != string(gates.RateSourceUnknown) {
		t.Fatalf("next code = %q, want the error finding %q", action.Code, gates.RateSourceUnknown)
	}

	if !reflectCardsEqual(cards, in.Cards) {
		t.Fatal("Build mutated its input cards")
	}
	assertIdentical(t, dir, before)
}

// TestDoctorHealthFromSeededStore proves doctor's pure health rule reports
// store health (schema version, unmanaged Markdown with decodable front
// matter, duplicate ids) and touches no byte of the temp store.
func TestDoctorHealthFromSeededStore(t *testing.T) {
	files := map[string]string{
		"config.yaml": "schema_version: 1\n",
		"alpha.yaml":  seededCard("alpha", "active", "manual", "", "", stamp(time.Now().Add(-time.Hour))),
		"beta.yaml":   seededCard("alpha", "stopped", "manual", "", "", stamp(time.Now().Add(-time.Hour))),
		"notes.md":    "# notes\n\nowner-written prose\n",
	}
	dir, before := writeStore(t, files)

	report := status.Health(status.HealthInput{Files: before, Config: before["config.yaml"]})
	if !report.StoreOK || report.CardCount != 2 || report.UnmanagedCount != 1 {
		t.Fatalf("health = %+v, want store ok, 2 cards and 1 unmanaged file", report)
	}
	if report.SchemaVersion != gates.SupportedSchemaVersion {
		t.Fatalf("schema_version = %d, want %d", report.SchemaVersion, gates.SupportedSchemaVersion)
	}
	if len(report.Unmanaged) != 1 || report.Unmanaged[0].Path != "machines/notes.md" {
		t.Fatalf("unmanaged = %+v, want machines/notes.md", report.Unmanaged)
	}
	if len(report.DuplicateIDs) != 1 || report.DuplicateIDs[0].ID != "alpha" {
		t.Fatalf("duplicate ids = %+v, want one alpha pair", report.DuplicateIDs)
	}
	for _, pair := range report.DuplicateIDs {
		f := gates.DuplicateIDGate(pair.Card, pair.ID, pair.Other)
		if f.Code != string(gates.DuplicateID) || f.Fix == "" {
			t.Fatalf("gates duplicate finding = %+v, want a stable code and fix", f)
		}
	}

	var decoded model.Card
	if _, findings := yamlio.Decode("notes.md", []byte(report.Unmanaged[0].FrontMatter), &decoded); len(findings) != 0 {
		t.Fatalf("suggested front matter is not strictly decodable: %v", findings)
	}
	if decoded.ID != "notes" {
		t.Fatalf("suggested id = %q, want notes", decoded.ID)
	}

	// A full read-model pass over the same bytes never writes a file.
	result := gates.Check(gates.Options{Store: memStore{before}, Config: before["config.yaml"]})
	if result.Err != nil {
		t.Fatalf("gates.Check: %v", result.Err)
	}
	_ = next.Next(next.Input{Findings: result.Findings})
	assertIdentical(t, dir, before)
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func reflectCardsEqual(a, b []status.Card) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Path != b[i].Path || a[i].Card.ID != b[i].Card.ID {
			return false
		}
	}
	return true
}

// TestDashboardFeedsVolumePriceToPerDay is R44.2/R44.3 at the dashboard
// boundary: the same lookup `list` and `show` use reaches Build, and the disk
// is billed on the fixed 30-day month. 10 GB at 0.08/GB-month adds
// 10×0.08/30 = 0.0266…/day to the instance's 1.20, i.e. 1.23 half-up. A type
// the lookup does not price, and a card with no region, stay "?" — never 0.
func TestDashboardFeedsVolumePriceToPerDay(t *testing.T) {
	resolve := func(volumeType, region string) string {
		if volumeType == "gp3" && region == "us-east-1" {
			return "0.08"
		}
		return ""
	}
	cards := []status.Card{
		{Path: "machines/gp3.yaml", Card: model.Card{
			Scope:    &model.Scope{Region: "us-east-1"},
			Declared: model.DeclaredFields{RateSource: "manual", HourlyRate: "0.05", StorageGB: 10, VolumeType: "gp3"},
		}},
		{Path: "machines/gp2.yaml", Card: model.Card{
			Scope:    &model.Scope{Region: "us-east-1"},
			Declared: model.DeclaredFields{RateSource: "manual", HourlyRate: "0.05", StorageGB: 10, VolumeType: "gp2"},
		}},
		{Path: "machines/scopeless.yaml", Card: model.Card{
			Declared: model.DeclaredFields{RateSource: "manual", HourlyRate: "0.05", StorageGB: 10, VolumeType: "gp3"},
		}},
		{Path: "machines/no-disk.yaml", Card: model.Card{
			Scope:    &model.Scope{Region: "us-east-1"},
			Declared: model.DeclaredFields{RateSource: "manual", HourlyRate: "0.05"},
		}},
	}
	dash := status.Build(status.Input{Cards: cards, VolumeRate: resolve})
	want := map[string]string{
		"machines/gp3.yaml":       "1.23",
		"machines/gp2.yaml":       status.Unknown,
		"machines/scopeless.yaml": status.Unknown,
		"machines/no-disk.yaml":   "1.20",
	}
	for _, row := range dash.Costs {
		if got := want[row.Card]; row.PerDay != got {
			t.Errorf("%s per_day = %q, want %q", row.Card, row.PerDay, got)
		}
	}
	if len(dash.Costs) != len(want) {
		t.Fatalf("costs = %d rows, want %d", len(dash.Costs), len(want))
	}
}

// TestVolumePriceForNeedsADeclaredDisk keeps the wiring honest: a package with
// no catalog wired in, or a card that declares no disk, never asks for a price.
func TestVolumePriceForNeedsADeclaredDisk(t *testing.T) {
	calls := 0
	status.SetVolumeRate(func(volumeType, region string) string {
		calls++
		return "0.08"
	})
	t.Cleanup(func() { status.SetVolumeRate(nil) })

	if got := status.VolumePriceFor(model.Card{Declared: model.DeclaredFields{StorageGB: 10, VolumeType: "gp3"}}); got != "0.08" {
		t.Fatalf("VolumePriceFor = %q, want the wired 0.08", got)
	}
	if calls != 1 {
		t.Fatalf("lookup calls = %d, want 1", calls)
	}
	status.VolumePriceFor(model.Card{Declared: model.DeclaredFields{VolumeType: "gp3"}})
	status.VolumePriceFor(model.Card{Declared: model.DeclaredFields{StorageGB: 10}})
	if calls != 1 {
		t.Fatalf("a card with no disk or no type still called the catalog (%d calls)", calls)
	}
	status.SetVolumeRate(nil)
	if got := status.VolumePriceFor(model.Card{Declared: model.DeclaredFields{StorageGB: 10, VolumeType: "gp3"}}); got != "" {
		t.Fatalf("VolumePriceFor with no catalog wired = %q, want the empty rate", got)
	}
}
