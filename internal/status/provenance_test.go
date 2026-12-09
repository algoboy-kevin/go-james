package status_test

import (
	"encoding/json"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/catalog"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/status"
)

// TestPriceSourceEnumIsClosed is R50.7: the four-word enum must hold every
// catalog price source the shipped seed carries. A row whose `source` string
// classifies to nothing fails here, so adding a fifth catalog source without
// teaching the enum is a red test rather than a silent "fixture".
func TestPriceSourceEnumIsClosed(t *testing.T) {
	cat, err := catalog.LoadBytes(catalog.EmbeddedSeed(), nil)
	if err != nil {
		t.Fatalf("load embedded seed: %v", err)
	}
	seen := map[string]bool{}
	for _, entry := range cat.Specs {
		for _, price := range entry.Prices {
			seen[price.Source] = true
		}
	}
	for _, entry := range cat.VolumeTypes {
		for _, price := range entry.Prices {
			seen[price.Source] = true
		}
	}
	if len(seen) == 0 {
		t.Fatal("the catalog carries no price source; the closed-enum test would be vacuous")
	}
	for raw := range seen {
		src, ok := status.ClassifyCatalogSource(raw)
		if !ok {
			t.Errorf("catalog source %q is not in the closed enum %v", raw, status.PriceSources())
			continue
		}
		if !status.IsClosedPriceSource(src) {
			t.Errorf("catalog source %q classified to %q, which is not an enum value", raw, src)
		}
	}
	// The words `catalog list` prints for a shipped versus overlay row are the
	// same vocabulary the reader sees on a cost marker.
	if src, ok := status.ClassifyCatalogSource("seed"); !ok || src != status.PriceSourceFixture {
		t.Errorf("seed classified to %q, %v; want fixture", src, ok)
	}
	if src, ok := status.ClassifyCatalogSource("user overlay"); !ok || src != status.PriceSourceOverlay {
		t.Errorf("user overlay classified to %q, %v; want overlay", src, ok)
	}
	if _, ok := status.ClassifyCatalogSource("aws-pricing-api-v9"); ok {
		t.Error("an unknown catalog source classified successfully; the enum is not closed")
	}
}

// TestCostCarriesPerComponentSource is R50.1 at the rule: a mixed card carries
// one source per component, never one scalar for the whole card.
func TestCostCarriesPerComponentSource(t *testing.T) {
	status.SetInstancePriceSource(func(instanceType, region string) string {
		if instanceType == "t4g.micro" && region == "us-east-1" {
			return "set-price"
		}
		return "synthetic-seed-fixture"
	})
	status.SetVolumePriceSource(func(volumeType, region string) string {
		if volumeType == "gp3" && region == "us-east-1" {
			return "synthetic-seed-fixture"
		}
		return ""
	})
	t.Cleanup(resetPriceSourceHooks)

	cost := status.CostPerDay("machines/web.yaml", status.RateInput{
		Source: "catalog", Hourly: "0.05",
		StorageGB: 10, VolumeType: "gp3", VolumePerGBMonth: "0.08",
		InstanceType: "t4g.micro", Region: "us-east-1",
	})
	if got := cost.Sources[status.ComponentInstance]; got != status.PriceSourceOverlay {
		t.Errorf("instance source = %q, want overlay", got)
	}
	if got := cost.Sources[status.ComponentStorage]; got != status.PriceSourceFixture {
		t.Errorf("storage source = %q, want fixture", got)
	}
	raw, err := json.Marshal(cost.Sources)
	if err != nil {
		t.Fatalf("marshal sources: %v", err)
	}
	if string(raw) != `{"instance":"overlay","storage":"fixture"}` {
		t.Fatalf("sources JSON = %s, want an object keyed by component", raw)
	}
}

// TestManualCostCarriesNoFixture is R50.6: a cost built only from probe,
// overlay or manual components has no fixture source at all.
func TestManualCostCarriesNoFixture(t *testing.T) {
	status.SetInstancePriceSource(func(string, string) string { return "price-probe" })
	t.Cleanup(resetPriceSourceHooks)
	cost := status.CostPerDay("machines/web.yaml", status.RateInput{
		Source: "catalog", Hourly: "0.05", InstanceType: "t4g.micro", Region: "us-east-1",
	})
	if status.AnyFixture(cost.Sources) {
		t.Fatalf("probe-backed cost reported a fixture: %+v", cost.Sources)
	}
	if got := status.RenderCost(cost, true); got != cost.PerDay {
		t.Fatalf("strict renderer withheld a probe cost: %q, want %q", got, cost.PerDay)
	}
	if cost.PerDay == status.Unknown {
		t.Fatalf("probe-backed cost is %q, want a number", cost.PerDay)
	}
}

// TestStrictWithholdsFixtureOnly is R50.5's rendering half: strict mode
// replaces a fixture-backed figure with "?" but leaves a manual one alone.
func TestStrictWithholdsFixtureOnly(t *testing.T) {
	status.SetInstancePriceSource(func(string, string) string { return "synthetic-seed-fixture" })
	status.SetVolumePriceSource(func(string, string) string { return "synthetic-seed-fixture" })
	t.Cleanup(resetPriceSourceHooks)

	fixture := status.CostPerDay("machines/seed.yaml", status.RateInput{
		Source: "catalog", Hourly: "0.05", InstanceType: "t4g.micro", Region: "us-east-1",
	})
	if got := status.RenderCost(fixture, false); got != fixture.PerDay || got == status.Unknown {
		t.Fatalf("default mode = %q, want the estimate %q (informative)", got, fixture.PerDay)
	}
	if got := status.RenderCost(fixture, true); got != status.Unknown {
		t.Fatalf("strict mode = %q, want %q", got, status.Unknown)
	}
	if fixture.PerDay == status.Unknown {
		t.Fatal("fixture estimate is already ?; the test would not distinguish modes")
	}

	manual := status.CostPerDay("machines/manual.yaml", status.RateInput{Source: "manual", Hourly: "1.00"})
	if got := status.RenderCost(manual, true); got != manual.PerDay {
		t.Fatalf("strict withheld a manual cost: %q, want %q", got, manual.PerDay)
	}
	if !status.AllFixture(fixture.Sources) || status.AllFixture(manual.Sources) {
		t.Fatalf("AllFixture(fixture)=%v AllFixture(manual)=%v", status.AllFixture(fixture.Sources), status.AllFixture(manual.Sources))
	}
}

// TestFleetTotalExcludesFixture is R50.3 at the rule: the sum carries only
// attributed cards and counts the fixture-backed ones separately.
func TestFleetTotalExcludesFixture(t *testing.T) {
	status.SetInstancePriceSource(func(string, string) string { return "synthetic-seed-fixture" })
	t.Cleanup(resetPriceSourceHooks)
	cards := []status.Card{
		{Path: "machines/manual.yaml", Card: model.Card{Declared: model.DeclaredFields{RateSource: "manual", HourlyRate: "0.10"}}},
		{Path: "machines/seed.yaml", Card: model.Card{
			Scope:    &model.Scope{Region: "us-east-1"},
			Declared: model.DeclaredFields{RateSource: "catalog", HourlyRate: "0.05"},
			Observed: model.ObservedFields{Size: "t4g.micro"},
		}},
	}
	dash := status.Build(status.Input{Cards: cards})
	if dash.CostTotal != "2.40" {
		t.Errorf("cost total = %q, want 2.40 (fixture card excluded)", dash.CostTotal)
	}
	if dash.Excluded != 1 {
		t.Errorf("excluded = %d, want 1", dash.Excluded)
	}
	// The fixture row still renders its estimate in the default mode; the
	// exclusion is from the fleet sum, not from the card's own figure.
	for _, row := range dash.Costs {
		if row.Card == "machines/seed.yaml" && row.PerDay == status.Unknown {
			t.Fatalf("default mode withheld the fixture card: %+v", row)
		}
	}
}

// resetPriceSourceHooks restores the package defaults after a test.
func resetPriceSourceHooks() {
	status.SetInstancePriceSource(nil)
	status.SetVolumePriceSource(nil)
}
