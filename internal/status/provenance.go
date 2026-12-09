// Package status: price provenance (R50/S14 §3).
//
// A rendered cost is the sum of components (the instance rate and the declared
// disk), and each component has its own source. A `catalog` rate is only an
// assertion that the number came from the offline catalog; whether that catalog
// row was a fixture, a probe or a user overlay is a second fact, resolved here
// from the row's own `source` string. The enum is closed at the four words the
// requirement fixes: fixture, probe, overlay and manual.
//
// This file stays as pure as derived.go: it reads no file, clock, network or
// store. The two hooks are wired by the command layer (internal/cmd/list.go)
// to the same offline catalog `list` and `show` price from, so one document
// answers for every verb.
package status

import "strings"

// PriceSource is one cost component's provenance. The four values are the
// closed vocabulary of R50/S14 §3; a fifth catalog source must be added here
// and to the classifier together (the closed-enum test fails otherwise).
type PriceSource string

const (
	// PriceSourceFixture is a value shipped in the embedded seed: a synthetic
	// estimate that informs a draft but must never authorise money.
	PriceSourceFixture PriceSource = "fixture"
	// PriceSourceProbe is a value read from the provider.
	PriceSourceProbe PriceSource = "probe"
	// PriceSourceOverlay is a value a user wrote (catalog set-price, or a
	// refreshed catalog document).
	PriceSourceOverlay PriceSource = "overlay"
	// PriceSourceManual is a rate the card itself declares as user intent.
	PriceSourceManual PriceSource = "manual"
)

// Cost component keys. They are the object keys on the `price_source` wire
// member, so a mixed card can name each component independently.
const (
	ComponentInstance = "instance"
	ComponentStorage  = "storage"
)

// PriceSources returns the closed enum in deterministic order. It is a
// function, not a variable, so no caller can edit the allow-list.
func PriceSources() []PriceSource {
	return []PriceSource{
		PriceSourceFixture,
		PriceSourceProbe,
		PriceSourceOverlay,
		PriceSourceManual,
	}
}

// IsClosedPriceSource reports whether src is one of the four enum values.
func IsClosedPriceSource(src PriceSource) bool {
	for _, allowed := range PriceSources() {
		if src == allowed {
			return true
		}
	}
	return false
}

// IsFixture reports whether src is the fixture source. An empty source is not
// a fixture: no source is only "unpriced", which renders "?" without a marker.
func IsFixture(src PriceSource) bool { return src == PriceSourceFixture }

// CatalogPriceSource is one stored spelling of a price source, paired with the
// enum value it classifies to.
type CatalogPriceSource struct {
	Raw    string
	Source PriceSource
}

// catalogPriceSources is the closed set of spellings ClassifyCatalogSource
// accepts, and every one of them is produced by something this build ships:
//
//   - "synthetic-seed-fixture" is the embedded seed's row source;
//   - "set-price" is what `catalog set-price` writes for a spec or a volume type;
//   - "seed" and "user overlay" are what `catalog list`/`show` print for a row;
//   - the four enum words are what every `price_source` surface prints, so a
//     document may spell a row the way james spells it back.
//
// R60.3 removed "price-probe" and "api" from this set. v1.7.0 accepted both as
// catalog row sources and nothing writes either: a provider read is recorded by
// the card declaring `rate_source: api` (see instanceSource), never by a catalog
// row. The probe enum value survives because that declared rate produces it.
var catalogPriceSources = []CatalogPriceSource{
	{Raw: "synthetic-seed-fixture", Source: PriceSourceFixture},
	{Raw: "seed", Source: PriceSourceFixture},
	{Raw: "fixture", Source: PriceSourceFixture},
	{Raw: "set-price", Source: PriceSourceOverlay},
	{Raw: "user overlay", Source: PriceSourceOverlay},
	{Raw: "overlay", Source: PriceSourceOverlay},
	{Raw: "probe", Source: PriceSourceProbe},
	{Raw: "manual", Source: PriceSourceManual},
}

// CatalogPriceSources returns the accepted spellings in deterministic order. It
// returns a copy, so no caller can edit the allow-list.
func CatalogPriceSources() []CatalogPriceSource {
	return append([]CatalogPriceSource(nil), catalogPriceSources...)
}

// ClassifyCatalogSource maps a price row's stored `source` string onto the
// closed enum. It returns false for a string the enum does not hold, which is
// what the R50.7 test fails on when the catalog grows a new source.
//
// The same words `catalog list` prints for a shipped versus overlay row
// ("seed", "user overlay") are accepted beside the seed's own spelling
// ("synthetic-seed-fixture") and the overlay writer's ("set-price"), so the
// reader never has to know which layer spelled the row. A word no writer can
// produce is not in the set: see catalogPriceSources.
func ClassifyCatalogSource(raw string) (PriceSource, bool) {
	word := strings.TrimSpace(raw)
	for _, spelling := range catalogPriceSources {
		if spelling.Raw == word {
			return spelling.Source, true
		}
	}
	return "", false
}

// AnyFixture reports whether any component of a cost is fixture-backed. It is
// the one predicate the apply gate, the strict renderer and the fleet total
// share, so they cannot disagree about a mixed card.
func AnyFixture(sources map[string]PriceSource) bool {
	for _, src := range sources {
		if IsFixture(src) {
			return true
		}
	}
	return false
}

// AllFixture reports whether every component is fixture-backed. An empty map
// is false: an unpriced card has no component, and a marker with no component
// to name would be a lie.
func AllFixture(sources map[string]PriceSource) bool {
	if len(sources) == 0 {
		return false
	}
	for _, src := range sources {
		if !IsFixture(src) {
			return false
		}
	}
	return true
}

// FixtureComponents returns the fixture-backed component keys in the stable
// instance-then-storage order, so a marker names the same component every run.
func FixtureComponents(sources map[string]PriceSource) []string {
	out := make([]string, 0, len(sources))
	for _, name := range []string{ComponentInstance, ComponentStorage} {
		if IsFixture(sources[name]) {
			out = append(out, name)
		}
	}
	return out
}

// RenderCost is the one place strict mode withholds a figure. In the default
// mode the estimate is kept and labelled; strict mode, for scripts and CI,
// replaces the whole figure with "?" when any component is fixture-backed. The
// provenance map survives so `--json` can still say why.
func RenderCost(cost Cost, strict bool) string {
	if strict && AnyFixture(cost.Sources) {
		return Unknown
	}
	return cost.PerDay
}

// InstancePriceSourceInput resolves an instance type and region to the raw
// catalog row source. The command layer wires it to the offline catalog.
type InstancePriceSourceInput func(instanceType, region string) string

// VolumePriceSourceInput resolves a volume type and region to the raw catalog
// row source. It is separate from VolumeRateInput so adding provenance did not
// change the price lookup's signature.
type VolumePriceSourceInput func(volumeType, region string) string

var (
	instancePriceSourceHook InstancePriceSourceInput
	volumePriceSourceHook   VolumePriceSourceInput
)

// SetInstancePriceSource wires the catalog lookup for instance provenance. A
// nil resolver leaves every instance row unclassified, which falls back to the
// card's declared source (see instanceSource).
func SetInstancePriceSource(fn InstancePriceSourceInput) { instancePriceSourceHook = fn }

// SetVolumePriceSource wires the catalog lookup for disk provenance. A nil
// resolver leaves a disk priced by the catalog unclassified; that falls back to
// fixture, because an offline price nobody can attribute is an estimate.
func SetVolumePriceSource(fn VolumePriceSourceInput) { volumePriceSourceHook = fn }

// instanceSource derives the instance component's provenance. The declared
// rate_source only says api, catalog or manual; a `catalog` rate asks the
// wired catalog which layer that row came from, and an unattributable row
// fails closed as fixture.
func instanceSource(in RateInput) (PriceSource, bool) {
	switch strings.TrimSpace(in.Source) {
	case "":
		return "", false
	case "manual":
		return PriceSourceManual, true
	case "api":
		return PriceSourceProbe, true
	case "catalog":
		raw := ""
		if instancePriceSourceHook != nil && strings.TrimSpace(in.InstanceType) != "" {
			raw = instancePriceSourceHook(strings.TrimSpace(in.InstanceType), strings.TrimSpace(in.Region))
		}
		if src, ok := ClassifyCatalogSource(raw); ok {
			return src, true
		}
		return PriceSourceFixture, true
	default:
		// A declared spelling that is itself an enum word (a caller that
		// already resolved it) is accepted; anything else is refused by
		// RateSourceFinding before a figure exists.
		if src, ok := ClassifyCatalogSource(in.Source); ok {
			return src, true
		}
		return "", false
	}
}

// volumeSource derives the disk component's provenance from the catalog row
// that priced it. A row nobody can attribute is fixture: the shipped seed is
// the only price source that exists without a written record.
func volumeSource(in RateInput) (PriceSource, bool) {
	raw := ""
	if volumePriceSourceHook != nil && strings.TrimSpace(in.VolumeType) != "" {
		raw = volumePriceSourceHook(strings.TrimSpace(in.VolumeType), strings.TrimSpace(in.Region))
	}
	if src, ok := ClassifyCatalogSource(raw); ok {
		return src, true
	}
	return PriceSourceFixture, true
}
