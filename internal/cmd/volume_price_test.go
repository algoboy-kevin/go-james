// JMS-99 (R44/S11): the catalog's volume price reaches per_day. Every case uses
// the embedded seed, a temp store and an injected clock; no case touches the
// network, a provider or the real ~/.james store.
package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/algoboy-kevin/go-james/internal/catalog"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/status"
)

// volumeCardYAML is one priced card with a declared disk. region "" means a
// scopeless card, which has no region to resolve a volume price in.
func volumeCardYAML(id, region, volumeType string, storageGB int) string {
	scope := ""
	if region != "" {
		scope = fmt.Sprintf("scope:\n  account: dev-profile\n  region: %s\n", region)
	}
	disk := ""
	if storageGB > 0 {
		disk += fmt.Sprintf("  storage_gb: %d\n", storageGB)
	}
	if volumeType != "" {
		disk += fmt.Sprintf("  volume_type: %s\n", volumeType)
	}
	return fmt.Sprintf(`---
id: %s
name: %s
adapter: aws
declared:
  purpose: test
  login_user: ubuntu
  port: 22
  hourly_rate: "0.05"
  rate_source: manual
%sobserved:
  state: active
  address: 10.0.0.8
%schange_log:
  - field: state
    verb: observe
    how: hermes ops show
    at: "2026-12-09T10:00:00Z"
---
`, id, id, disk, scope)
}

// volumeDeps is a one-card store with a fixed clock.
func volumeDeps(region, volumeType string, storageGB int) ReadDeps {
	now := time.Unix(watchNow, 0)
	return ReadDeps{
		Store: watchMemStore{files: map[string][]byte{
			"machines/" + volumeType + ".yaml": []byte(volumeCardYAML(volumeType, region, volumeType, storageGB)),
		}},
		Now:    func() time.Time { return now },
		MaxAge: 24 * time.Hour,
	}
}

// perDayRow decodes one list row's cost_per_day from the envelope. A findings
// exit is not a test failure here: the row is what this case measures, and the
// fixture's only job is to produce one card.
func perDayRow(t *testing.T, deps ReadDeps) map[string]string {
	t.Helper()
	rows, findings, err := runListJSON(t, deps)
	if err != nil && len(rows) == 0 {
		t.Fatalf("list --json: %v (findings %+v)", err, findings)
	}
	out := make(map[string]string, len(rows))
	for _, row := range rows {
		out[row.ID] = row.CostPerDay
	}
	return out
}

// TestCatalogShowPrintsVolumeRate is R44.4: `catalog show gp3` prints the rate
// with the region, its source and its date, in the same shape instance prices
// print, and the JSON envelope keeps its frozen three members.
func TestCatalogShowPrintsVolumeRate(t *testing.T) {
	deps, _ := catalogTestDeps(t)
	out, err := runCommand(newCatalogShowVerb(deps), "gp3")
	if err != nil {
		t.Fatalf("catalog show gp3: %v", err)
	}
	for _, want := range []string{
		"volume_type: gp3\n",
		"date: 2026-12-01\n",
		"source: seed\n",
		"volume us-east-1: 0.0800/GB-month (synthetic-seed-fixture, 2026-12-01)\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("catalog show gp3 missing %q; got %q", want, out)
		}
	}

	js, err := runCommand(newCatalogShowVerb(deps), "gp3", "--json")
	if err != nil {
		t.Fatalf("catalog show gp3 --json: %v", err)
	}
	fields := catalogEnvelopeFields(t, js, "catalog show", []string{"spec", "source", "findings"})
	var entry struct {
		ID     string `json:"id"`
		Prices map[string]struct {
			PerGBMonth float64 `json:"per_gb_month"`
			Source     string  `json:"source"`
			Date       string  `json:"date"`
		} `json:"prices"`
	}
	if err := json.Unmarshal(fields["spec"], &entry); err != nil {
		t.Fatalf("decode volume entry: %v", err)
	}
	if entry.ID != "gp3" || entry.Prices["us-east-1"].PerGBMonth != 0.08 || entry.Prices["us-east-1"].Source == "" {
		t.Fatalf("volume entry = %+v, want gp3 at 0.08 with a source", entry)
	}
}

// TestCatalogSetPriceVolumeFormWritesOverlay is S11 §5.2's write side: the
// volume form writes the same overlay file, the price carries the pinned date,
// and `catalog show` then reports the user's rate as an overlay.
func TestCatalogSetPriceVolumeFormWritesOverlay(t *testing.T) {
	deps, root := catalogTestDeps(t)
	out, err := runCommand(newCatalogSetPriceVerb(deps), "gp3", "--region", "us-east-1", "--per-gb-month", "0.09")
	if err != nil {
		t.Fatalf("set-price --per-gb-month: %v", err)
	}
	if !strings.Contains(out, "volume type gp3") || !strings.Contains(out, "per-gb-month 0.0900") {
		t.Fatalf("set-price output = %q, want the volume line", out)
	}

	data, err := os.ReadFile(filepath.Join(root, "catalog.json"))
	if err != nil {
		t.Fatalf("read overlay: %v", err)
	}
	var doc struct {
		VolumeTypes map[string]catalogVolumeEntry `json:"volume_types"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode overlay: %v", err)
	}
	price := doc.VolumeTypes["gp3"].Prices["us-east-1"]
	if price.PerGBMonth != 0.09 || price.Source != "set-price" || price.Date != "2026-12-02" {
		t.Fatalf("written price = %+v, want 0.09/set-price/2026-12-02", price)
	}

	show, err := runCommand(newCatalogShowVerb(deps), "gp3")
	if err != nil {
		t.Fatalf("catalog show after set-price: %v", err)
	}
	for _, want := range []string{
		"source: user overlay\n",
		"volume us-east-1: 0.0900/GB-month (set-price, 2026-12-02)\n",
	} {
		if !strings.Contains(show, want) {
			t.Fatalf("overlaid show missing %q; got %q", want, show)
		}
	}

	// A type the seed does not carry is priced the same way: that is how a
	// type outside gp3 stops rendering "?" (S11 §5.2).
	if _, err := runCommand(newCatalogSetPriceVerb(deps), "io2", "--region", "us-east-1", "--per-gb-month", "0.125"); err != nil {
		t.Fatalf("set-price a new volume type: %v", err)
	}
	newShow, err := runCommand(newCatalogShowVerb(deps), "io2")
	if err != nil {
		t.Fatalf("catalog show io2: %v", err)
	}
	if !strings.Contains(newShow, "volume us-east-1: 0.1250/GB-month (set-price, 2026-12-02)") {
		t.Fatalf("new type show = %q", newShow)
	}
}

// catalogVolumeEntry mirrors the overlay's entry shape, spelled here so the
// test reads the file and not the type it was written from.
type catalogVolumeEntry struct {
	ID     string `json:"id"`
	Date   string `json:"date"`
	Prices map[string]struct {
		PerGBMonth float64 `json:"per_gb_month"`
		Source     string  `json:"source"`
		Date       string  `json:"date"`
	} `json:"prices"`
}

// TestCatalogSetPriceNeedsExactlyOneForm proves the grown verb cannot guess
// which price the operator meant, and that the instance form is unchanged.
func TestCatalogSetPriceNeedsExactlyOneForm(t *testing.T) {
	deps, _ := catalogTestDeps(t)
	for _, tc := range []struct {
		name string
		args []string
		code string
	}{
		{"neither form", []string{"gp3"}, "price_form_required"},
		{"both forms", []string{"gp3", "--hourly", "0.05", "--per-gb-month", "0.08"}, "price_form_required"},
		{"volume with monthly", []string{"gp3", "--per-gb-month", "0.08", "--monthly", "57.6"}, "monthly_inconsistent"},
		{"volume non-positive", []string{"gp3", "--per-gb-month", "0"}, "price_invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runCommand(newCatalogSetPriceVerb(deps), tc.args...)
			var refusal *refusalError
			if err == nil {
				t.Fatalf("accepted %v", tc.args)
			}
			if !errors.As(err, &refusal) || refusal.Code != tc.code {
				t.Fatalf("refusal = %v, want code %q", err, tc.code)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(deps.store, "catalog.json")); !os.IsNotExist(err) {
		t.Fatalf("a refused set-price wrote an overlay: %v", err)
	}
}

// TestListPricesDeclaredDiskFromCatalog is R44.2/R44.3 through the read verb:
// the measured symptom was `cost/day: ?` for a card declaring 10 GB gp3. With
// a price supplied, per_day includes storage_gb × rate / 30; a type with no
// price, or a card with no region, stays "?".
func TestListPricesDeclaredDiskFromCatalog(t *testing.T) {
	status.SetVolumeRate(func(volumeType, region string) string {
		if volumeType == "gp3" && region == "us-east-1" {
			return "0.08"
		}
		return ""
	})
	t.Cleanup(func() { status.SetVolumeRate(catalogVolumePrice) })

	priced := perDayRow(t, volumeDeps("us-east-1", "gp3", 10))
	if got := priced["gp3"]; got != "1.23" {
		t.Fatalf("gp3 card per_day = %q, want 1.23 (1.20 instance + 0.0267 disk)", got)
	}
	if got := perDayRow(t, volumeDeps("us-east-1", "gp2", 10))["gp2"]; got != status.Unknown {
		t.Fatalf("unpriced volume type per_day = %q, want %q", got, status.Unknown)
	}
	if got := perDayRow(t, volumeDeps("", "gp3", 10))["gp3"]; got != status.Unknown {
		t.Fatalf("scopeless card per_day = %q, want %q", got, status.Unknown)
	}
	if got := perDayRow(t, volumeDeps("us-east-1", "gp3", 0))["gp3"]; got != "1.20" {
		t.Fatalf("card with no disk per_day = %q, want the instance-only 1.20", got)
	}
}

// TestStatusPricesDeclaredDiskFromCatalog proves `status` reads the same wired
// lookup, so the dashboard and `list` cannot disagree about a card's disk.
func TestStatusPricesDeclaredDiskFromCatalog(t *testing.T) {
	status.SetVolumeRate(func(volumeType, region string) string {
		if volumeType == "gp3" && region == "us-east-1" {
			return "0.08"
		}
		return ""
	})
	t.Cleanup(func() { status.SetVolumeRate(catalogVolumePrice) })

	card := model.Card{
		Scope:    &model.Scope{Region: "us-east-1"},
		Declared: model.DeclaredFields{RateSource: "manual", HourlyRate: "0.05", StorageGB: 10, VolumeType: "gp3"},
	}
	dash := status.Build(status.Input{Cards: []status.Card{{Path: "machines/web.yaml", Card: card}}})
	if len(dash.Costs) != 1 || dash.Costs[0].PerDay != "1.23" {
		t.Fatalf("dashboard costs = %+v, want one 1.23 row", dash.Costs)
	}
}

// TestCatalogVolumeLookupIsSeedBacked is the production resolver's arithmetic:
// it formats the catalog's own decimal, and a type or region the catalog does
// not price yields the empty rate, never a zero.
func TestCatalogVolumeLookupIsSeedBacked(t *testing.T) {
	seed, err := catalog.LoadBytes(catalog.EmbeddedSeed(), nil)
	if err != nil {
		t.Fatalf("load embedded seed: %v", err)
	}
	if got := volumePriceFrom(seed, "gp3", "us-east-1"); got != "0.08" {
		t.Fatalf("volumePriceFrom(gp3, us-east-1) = %q, want 0.08", got)
	}
	for _, tc := range []struct{ volumeType, region string }{
		{"gp2", "us-east-1"},
		{"gp3", "eu-west-1"},
		{"", "us-east-1"},
	} {
		if got := volumePriceFrom(seed, tc.volumeType, tc.region); got != "" {
			t.Fatalf("volumePriceFrom(%q, %q) = %q, want the empty rate", tc.volumeType, tc.region, got)
		}
	}
	if got := volumePriceFrom(nil, "gp3", "us-east-1"); got != "" {
		t.Fatalf("volumePriceFrom with no catalog = %q, want the empty rate", got)
	}
}
