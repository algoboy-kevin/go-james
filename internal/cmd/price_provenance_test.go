// R50 / S14 §3: per-component price provenance, the fixture apply gate and
// strict mode. Every case injects the two status hooks, so no case reads the
// operator's ~/.james catalog and none touches the network.
package cmd

import (
	"os"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/status"
)

// fixtureHooks makes the instance row a fixture and the disk row an overlay.
func fixtureHooks(t *testing.T) {
	t.Helper()
	status.SetInstancePriceSource(func(string, string) string { return "synthetic-seed-fixture" })
	status.SetVolumePriceSource(func(string, string) string { return "set-price" })
	t.Cleanup(func() {
		status.SetInstancePriceSource(catalogInstancePriceSource)
		status.SetVolumePriceSource(catalogVolumePriceSource)
	})
}

func fixtureCard() model.Card {
	return model.Card{
		ID:       "seed",
		Name:     "seed",
		Adapter:  "aws",
		Scope:    &model.Scope{Account: "dev-profile", Region: "us-east-1"},
		Declared: model.DeclaredFields{RateSource: "catalog", HourlyRate: "0.0136", StorageGB: 10, VolumeType: "gp3"},
		Observed: model.ObservedFields{State: "active", Size: "t4g.micro"},
	}
}

// TestPriceMarkerNamesOnlyFixtureComponent is R50.1/R50.4: a mixed card names
// the fixture-backed component alone, and the name includes the exact command
// that fixes it. An all-fixture card marks the total and still names one
// command; an all-attributed card carries no marker at all (R50.6).
func TestPriceMarkerNamesOnlyFixtureComponent(t *testing.T) {
	mixed := map[string]status.PriceSource{
		status.ComponentInstance: status.PriceSourceManual,
		status.ComponentStorage:  status.PriceSourceFixture,
	}
	card := fixtureCard()
	if got, want := priceMarker(card, mixed),
		" (storage: fixture price - run james catalog set-price gp3 --per-gb-month <rate> --region us-east-1)"; got != want {
		t.Fatalf("mixed marker = %q, want %q", got, want)
	}

	allFixture := map[string]status.PriceSource{
		status.ComponentInstance: status.PriceSourceFixture,
		status.ComponentStorage:  status.PriceSourceFixture,
	}
	if got, want := priceMarker(card, allFixture),
		" (fixture price - run james catalog set-price t4g.micro --hourly <rate> --region us-east-1)"; got != want {
		t.Fatalf("all-fixture marker = %q, want %q", got, want)
	}

	clean := map[string]status.PriceSource{
		status.ComponentInstance: status.PriceSourceProbe,
		status.ComponentStorage:  status.PriceSourceOverlay,
	}
	if got := priceMarker(card, clean); got != "" {
		t.Fatalf("all-attributed marker = %q, want none", got)
	}
}

// TestFixtureApplyRefusedAndDeltaUnknown is R50.2: a fixture-backed cost delta
// is "?" and the apply gate refuses --yes, naming the probe in the fix.
func TestFixtureApplyRefusedAndDeltaUnknown(t *testing.T) {
	fixtureHooks(t)
	card := fixtureCard()
	if got := planCostDelta(card.ID, "stop", card); got != status.Unknown {
		t.Fatalf("fixture cost_delta = %q, want %q", got, status.Unknown)
	}
	err := fixturePriceApplyRefusal(card.ID, card)
	if err == nil {
		t.Fatal("a fixture-backed plan was not refused")
	}
	refusal, ok := err.(*actionRefusal)
	if !ok {
		t.Fatalf("refusal type = %T, want *actionRefusal", err)
	}
	if refusal.refusal.Code != FixturePriceApplyCode {
		t.Fatalf("refusal code = %q, want %q", refusal.refusal.Code, FixturePriceApplyCode)
	}
	if !strings.Contains(refusal.refusal.Fix, "catalog set-price t4g.micro --hourly <rate> --region us-east-1") {
		t.Fatalf("fix = %q, want the probe command for the instance component", refusal.refusal.Fix)
	}
}

// TestAttributedPlanApplies is R50.6: a probe/overlay/manual plan keeps a
// numeric delta and the apply gate lets it through.
func TestAttributedPlanApplies(t *testing.T) {
	status.SetInstancePriceSource(func(string, string) string { return "set-price" })
	status.SetVolumePriceSource(func(string, string) string { return "set-price" })
	t.Cleanup(func() {
		status.SetInstancePriceSource(catalogInstancePriceSource)
		status.SetVolumePriceSource(catalogVolumePriceSource)
	})
	card := fixtureCard()
	if got := planCostDelta(card.ID, "stop", card); got != "0.00" {
		t.Fatalf("attributed cost_delta = %q, want 0.00", got)
	}
	if err := fixturePriceApplyRefusal(card.ID, card); err != nil {
		t.Fatalf("an attributed plan was refused: %v", err)
	}
}

// TestStrictPricesFlagAndEnvironment is R50.5's switch: either the persistent
// flag or JAMES_PRICE_STRICT=1 enables strict mode, and the default is off.
func TestStrictPricesFlagAndEnvironment(t *testing.T) {
	t.Setenv(strictPricesEnv, "")
	cmd := NewListVerb(ReadDeps{})
	if strictPrices(cmd) {
		t.Fatal("strict mode is on by default")
	}
	t.Setenv(strictPricesEnv, "1")
	if !strictPrices(cmd) {
		t.Fatal("JAMES_PRICE_STRICT=1 did not enable strict mode")
	}
	t.Setenv(strictPricesEnv, "")
	root := NewRootCmd(nil, nil)
	if err := root.PersistentFlags().Set(strictPricesFlag, "true"); err != nil {
		t.Fatalf("set %s: %v", strictPricesFlag, err)
	}
	list, _, err := root.Find([]string{"list"})
	if err != nil || list == nil {
		t.Fatalf("find list: %v", err)
	}
	if !strictPrices(list) {
		t.Fatal("--strict-prices on the root did not reach list")
	}
}

// TestCheckRaisesOneFixtureFindingPerCard is R50.5: strict mode raises exactly
// one warning for a fixture-priced card, and it names the probe command.
func TestCheckRaisesOneFixtureFindingPerCard(t *testing.T) {
	fixtureHooks(t)
	store := priceFixtureStore{files: map[string][]byte{
		"machines/seed.yaml": []byte(`---
id: seed
name: seed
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
`),
	}}
	findings := fixturePriceFindings(store)
	if len(findings) != 1 {
		t.Fatalf("findings = %+v, want exactly one for the fixture card", findings)
	}
	if findings[0].Code != PriceFixtureCode || findings[0].Severity != model.SeverityWarning {
		t.Fatalf("finding = %+v, want a %s warning", findings[0], PriceFixtureCode)
	}
	if !strings.Contains(findings[0].Fix, "catalog set-price") {
		t.Fatalf("fix = %q, want the probe command", findings[0].Fix)
	}
}

// priceFixtureStore is the read-only CheckStore the strict-price case needs.
type priceFixtureStore struct{ files map[string][]byte }

func (s priceFixtureStore) List() ([]string, error) {
	names := make([]string, 0, len(s.files))
	for name := range s.files {
		names = append(names, name)
	}
	return names, nil
}

func (s priceFixtureStore) Read(name string) ([]byte, error) {
	data, ok := s.files[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	return data, nil
}
