// R60.3: no price-source value is accepted that no writer in this build can
// produce. The vocabulary below is derived by running the writers - the embedded
// seed, `catalog set-price`, and a card's declared rate - and reading back what
// they store and print, so a source that loses its writer fails here instead of
// silently misclassifying a price.
package cmd

import (
	"sort"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/catalog"
	"github.com/algoboy-kevin/go-james/internal/status"
)

// writtenSpellings collects every source string the shipped writers can store
// on a price row, or print about one, plus the enum's own wire words.
func writtenSpellings(t *testing.T) map[string]bool {
	t.Helper()
	seed := catalog.EmbeddedSeed()
	base, err := catalog.LoadBytes(seed, nil)
	if err != nil {
		t.Fatalf("load embedded seed: %v", err)
	}

	written := map[string]bool{}
	collect := func(cat *catalog.Catalog) {
		for _, entry := range cat.Specs {
			for _, price := range entry.Prices {
				written[price.Source] = true
			}
		}
		for _, entry := range cat.VolumeTypes {
			for _, price := range entry.Prices {
				written[price.Source] = true
			}
		}
		// catalog list/show print a row's layer ("seed" or "user overlay"),
		// and that display word is a spelling the classifier accepts back.
		for _, row := range catalogRows(cat, base, catalog.DefaultRegion) {
			written[row.Source] = true
		}
	}
	collect(base)

	overlay, err := catalog.LoadBytes(seed, nil)
	if err != nil {
		t.Fatalf("load a second seed copy: %v", err)
	}
	specIDs := overlay.KnownIDs()
	if len(specIDs) == 0 {
		t.Fatal("the seed carries no spec; the writer walk would be vacuous")
	}
	if err := overlay.SetPrice(specIDs[0], 0.0108); err != nil {
		t.Fatalf("catalog set-price: %v", err)
	}
	volumeIDs := make([]string, 0, len(overlay.VolumeTypes))
	for id := range overlay.VolumeTypes {
		volumeIDs = append(volumeIDs, id)
	}
	sort.Strings(volumeIDs)
	if len(volumeIDs) == 0 {
		t.Fatal("the seed carries no volume type; the volume writer is unproven")
	}
	if err := overlay.SetVolumePrice(volumeIDs[0], catalog.DefaultRegion, 0.08, "2026-12-09"); err != nil {
		t.Fatalf("catalog set-price (volume): %v", err)
	}
	collect(overlay)

	// The enum words are what every price_source surface writes for a source,
	// so a document may spell a row the way james spells it back.
	for _, src := range status.PriceSources() {
		written[string(src)] = true
	}
	return written
}

// TestEveryAcceptedCatalogSourceIsWritten is R60.3: each spelling the classifier
// accepts is in the writer vocabulary, and the two words v1.7.0 accepted with
// no writer behind them - price-probe and api - are refused.
func TestEveryAcceptedCatalogSourceIsWritten(t *testing.T) {
	written := writtenSpellings(t)
	for _, spelling := range status.CatalogPriceSources() {
		if !written[spelling.Raw] {
			t.Errorf("ClassifyCatalogSource accepts %q as %q, but no writer produces that spelling",
				spelling.Raw, spelling.Source)
		}
		if !status.IsClosedPriceSource(spelling.Source) {
			t.Errorf("ClassifyCatalogSource maps %q to %q, outside the closed enum",
				spelling.Raw, spelling.Source)
		}
	}
	for _, dead := range []string{"price-probe", "api"} {
		if src, ok := status.ClassifyCatalogSource(dead); ok {
			t.Errorf("ClassifyCatalogSource accepts %q as %q; nothing in this build writes a row with that source",
				dead, src)
		}
	}
}

// TestEveryPriceSourceHasAWriter is the other half of R60.3: the enum itself
// carries no value that no writer can produce. fixture comes from the seed,
// overlay from catalog set-price, probe from a card declaring rate_source: api,
// and manual from a card declaring a manual rate.
func TestEveryPriceSourceHasAWriter(t *testing.T) {
	produced := map[status.PriceSource]bool{}

	base, err := catalog.LoadBytes(catalog.EmbeddedSeed(), nil)
	if err != nil {
		t.Fatalf("load embedded seed: %v", err)
	}
	for _, entry := range base.Specs {
		for _, price := range entry.Prices {
			if src, ok := status.ClassifyCatalogSource(price.Source); ok {
				produced[src] = true
			}
		}
	}
	for _, entry := range base.VolumeTypes {
		for _, price := range entry.Prices {
			if src, ok := status.ClassifyCatalogSource(price.Source); ok {
				produced[src] = true
			}
		}
	}

	overlay, err := catalog.LoadBytes(catalog.EmbeddedSeed(), nil)
	if err != nil {
		t.Fatalf("load a second seed copy: %v", err)
	}
	ids := overlay.KnownIDs()
	if len(ids) == 0 {
		t.Fatal("the seed carries no spec; the writer walk would be vacuous")
	}
	if err := overlay.SetPrice(ids[0], 0.0108); err != nil {
		t.Fatalf("catalog set-price: %v", err)
	}
	for _, entry := range overlay.Specs {
		for _, price := range entry.Prices {
			if src, ok := status.ClassifyCatalogSource(price.Source); ok {
				produced[src] = true
			}
		}
	}

	// A card is a writer too: its declared rate_source is what records a
	// provider read (api) or owner intent (manual).
	for _, declared := range []string{"api", "manual"} {
		cost := status.CostPerDay("machines/card.yaml", status.RateInput{Source: declared, Hourly: "0.05"})
		for _, src := range cost.Sources {
			produced[src] = true
		}
	}

	for _, src := range status.PriceSources() {
		if !produced[src] {
			t.Errorf("price source %q is in the enum but no writer produces it", src)
		}
	}
}
