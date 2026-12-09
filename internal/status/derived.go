// Package status holds the read-model's derived-value rules (R6, R18): cost
// per day, staleness and declared-vs-observed build mismatch. It is pure:
// every function takes values and returns a value, never reads a clock, a
// file, the network or a store, and writes no derived value back to a card.
// Cost, stale and mismatch are computed at read time and have no typed
// counterpart in a card (PRD §6 rule 2, ARCHITECTURE A5).
package status

import (
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/algoboy-kevin/go-james/internal/model"
)

// Unknown is the printed figure for a derived value the contract does not
// compute: no named rate source, no rate, or a rate that is present but not a
// number. It is never a guessed number.
const Unknown = "?"

// RateSourceCode is the stable finding code for a declared rate_source that
// names no allowed source. It is exported so check, status and tests cannot
// spell it twice (ARCHITECTURE A6).
const RateSourceCode = "rate_source_unknown"

// RateInvalidCode is the stable finding code for a rate that is present but
// not a non-negative decimal number. It is distinct from RateSourceCode so a
// bad source is not mistaken for bad data.
const RateInvalidCode = "rate_invalid"

// VolumeRateCode is the stable finding code for a supplied volume price that is
// present but not a non-negative decimal number (R43). It is separate from
// RateInvalidCode because the value is not stored on the card: it is the
// pricing source's answer, and a bad one must not be read as a bad card rate.
const VolumeRateCode = "volume_rate_invalid"

// MismatchCode is the stable finding code for a declared build tag that
// differs from the build tag observed running (ARCHITECTURE A6).
const MismatchCode = "mismatch"

// RateSources returns the named cost sources in deterministic order. It is a
// function, not a package variable, so no caller can edit the allow-list.
func RateSources() []string {
	return []string{"api", "catalog", "manual"}
}

// RateInput is the declared cost input of one card. It is a value, not a
// model.Card: the derived package reads no store and writes nothing.
//
// Source is declared.rate_source. Hourly is declared.hourly_rate in dollars
// per hour and Monthly is declared.monthly_rate in dollars per month. An
// empty or whitespace-only string means the card carries no such rate.
type RateInput struct {
	Source  string
	Hourly  string
	Monthly string
	// StorageGB and VolumeType are the card's declared disk (R43/F16). A card
	// that declares no disk leaves StorageGB zero and per_day stays the instance
	// figure, exactly as v1.4.0 computed it.
	StorageGB  int
	VolumeType string
	// VolumePerGBMonth is the volume price in dollars per GB per month from a
	// named source. Empty means this volume type has no known price: per_day is
	// then UNKNOWN, because the instance-only figure would omit the disk. The
	// price is supplied, never assumed — no default type and no default rate.
	VolumePerGBMonth string
	// InstanceType and Region locate the catalog row a `catalog` instance rate
	// came from (R50/S14 §3). They are inputs to the provenance lookup only:
	// the figure still comes from Hourly/Monthly exactly as before.
	InstanceType string
	Region       string
}

// Cost is one derived cost/day figure. PerDay is Unknown when the card is
// unpriced and otherwise a decimal dollars-per-day figure with two places,
// rounded half-up. Finding is non-zero only when the named source or a
// present rate is refused; a card with no rate is unpriced, not refused.
//
// Sources carries one source per component the figure actually bills (R50):
// "instance" and, when a disk is priced, "storage". It is nil for an unpriced
// card and for a total the rules could not compute, because a marker on a
// figure nobody can attribute would describe nothing.
type Cost struct {
	PerDay  string
	Finding model.Finding
	Sources map[string]PriceSource
}

// CostPerDay derives cost/day for a card from its named rate source and the
// two rates it stores. A card whose source is empty or unknown is unpriced and
// returns the RateSourceCode finding; the figure is "?", never a guess. A
// present rate that is not a non-negative decimal returns the
// RateInvalidCode finding and "?".
//
// When both Hourly and Monthly are set, Hourly wins; Monthly is used only when
// Hourly is empty. The conversions are the fixed calendar facts 24 hours per
// day and 30 days per month, so a card with no rate never invents one.
//
// R43/F16: a declared disk is part of the daily bill. When StorageGB is set the
// volume's own cost is added from VolumePerGBMonth on the same 30-day month. An
// undeclared volume type, an unknown price, or an unpriced instance rate leaves
// the total UNKNOWN: a partial figure that omitted the disk would understate the
// machine, and gp3 is never assumed.
func CostPerDay(card string, in RateInput) Cost {
	cost := Cost{PerDay: Unknown}
	if finding := RateSourceFinding(card, in.Source); finding.Code != "" {
		cost.Finding = finding
		return cost
	}
	rate, finding := declaredRate(card, in)
	if finding.Code != "" {
		cost.Finding = finding
		return cost
	}
	sources := make(map[string]PriceSource, 2)
	if rate == nil {
		return cost
	}
	if src, ok := instanceSource(in); ok {
		sources[ComponentInstance] = src
	}
	if in.StorageGB > 0 {
		volume, finding := volumeRate(card, in)
		if finding.Code != "" {
			cost.Finding = finding
			cost.PerDay = Unknown
			return cost
		}
		if volume == nil {
			cost.PerDay = Unknown
			return cost
		}
		if src, ok := volumeSource(in); ok {
			sources[ComponentStorage] = src
		}
		cost.PerDay = formatCents(new(big.Rat).Add(rate, volume))
		cost.Sources = sources
		return cost
	}
	cost.PerDay = formatCents(rate)
	cost.Sources = sources
	return cost
}

// volumeRate returns the declared disk's cost per day as an exact rational, or
// a nil rate when the volume type carries no price. An undeclared type is
// unpriced: the caller must not read it as gp3. The month is the same fixed
// 30-day fact declaredRate uses for monthly_rate, so the two cannot disagree
// about what a month is.
func volumeRate(card string, in RateInput) (*big.Rat, model.Finding) {
	if strings.TrimSpace(in.VolumeType) == "" || strings.TrimSpace(in.VolumePerGBMonth) == "" {
		return nil, model.Finding{}
	}
	perGBMonth, ok := parseRate(in.VolumePerGBMonth)
	if !ok {
		return nil, model.Finding{
			Code:     VolumeRateCode,
			Severity: model.SeverityError,
			Card:     card,
			Field:    "volume_price_per_gb_month",
			Message:  "the supplied volume price is not a non-negative decimal number",
			Fix:      "supply the price as a non-negative decimal per GB per month, or leave it empty and keep per_day unknown",
		}
	}
	perDay := new(big.Rat).Quo(perGBMonth, big.NewRat(30, 1))
	return perDay.Mul(perDay, new(big.Rat).SetInt64(int64(in.StorageGB))), model.Finding{}
}

// RateSourceFinding returns the zero finding for a named source and the
// RateSourceCode finding for an empty or unknown one. The finding carries the
// card path, the declared field and an actionable fix; it does not echo the
// refused source, so a stray value cannot become a second display string.
func RateSourceFinding(card, source string) model.Finding {
	for _, allowed := range RateSources() {
		if source == allowed {
			return model.Finding{}
		}
	}
	return model.Finding{
		Code:     RateSourceCode,
		Severity: model.SeverityError,
		Card:     card,
		Field:    "declared.rate_source",
		Message:  "rate_source must be one of " + strings.Join(RateSources(), ", "),
		Fix:      "set declared.rate_source to api, catalog or manual",
	}
}

// declaredRate returns the cost/day rational for the card's rates. Hourly wins
// when both are set; a present but unusable rate reports its field. No rate
// is a nil rate and a zero finding, which means unpriced, not refused.
func declaredRate(card string, in RateInput) (*big.Rat, model.Finding) {
	if strings.TrimSpace(in.Hourly) != "" {
		rate, ok := parseRate(in.Hourly)
		if !ok {
			return nil, rateInvalid(card, "declared.hourly_rate")
		}
		return new(big.Rat).Mul(rate, big.NewRat(24, 1)), model.Finding{}
	}
	if strings.TrimSpace(in.Monthly) != "" {
		rate, ok := parseRate(in.Monthly)
		if !ok {
			return nil, rateInvalid(card, "declared.monthly_rate")
		}
		return new(big.Rat).Quo(rate, big.NewRat(30, 1)), model.Finding{}
	}
	return nil, model.Finding{}
}

// parseRate parses a non-negative decimal rate. big.Rat keeps the arithmetic
// exact so 0.0336 per hour stays 0.0336 through the 24x conversion instead of
// becoming 0.8063999999999999.
func parseRate(text string) (*big.Rat, bool) {
	rate, ok := new(big.Rat).SetString(strings.TrimSpace(text))
	if !ok || rate.Sign() < 0 {
		return nil, false
	}
	return rate, true
}

// rateInvalid builds the refusal for a present rate that is not a number.
func rateInvalid(card, field string) model.Finding {
	return model.Finding{
		Code:     RateInvalidCode,
		Severity: model.SeverityError,
		Card:     card,
		Field:    field,
		Message:  "rate is not a non-negative decimal number",
		Fix:      "set " + field + " to a non-negative decimal, or empty it to leave the card unpriced",
	}
}

// formatCents renders a non-negative dollar amount with two places. Rounding
// is half-up on the exact rational, so the displayed figure cannot drift below
// the stored rate.
func formatCents(dollars *big.Rat) string {
	cents := new(big.Rat).Mul(dollars, big.NewRat(100, 1))
	rounded, rem := new(big.Int).QuoRem(cents.Num(), cents.Denom(), new(big.Int))
	if new(big.Int).Lsh(rem, 1).Cmp(cents.Denom()) >= 0 {
		rounded.Add(rounded, big.NewInt(1))
	}
	whole, frac := new(big.Int).QuoRem(rounded, big.NewInt(100), new(big.Int))
	return fmt.Sprintf("%d.%02d", whole, frac)
}

// Stale reports whether lastObservedAt is older than maxAge compared with now.
// The comparison is strict: exactly maxAge old is fresh, one nanosecond older
// is stale. A card never observed, or with an unreadable stamp, is stale;
// a stamp in the future is fresh. It takes the clock, so a caller can test the
// exact boundary without time.Now; maxAge is the parsed --max-age value.
func Stale(lastObservedAt string, maxAge time.Duration, now time.Time) bool {
	if lastObservedAt == "" {
		return true
	}
	last, err := time.Parse(time.RFC3339, strings.TrimSpace(lastObservedAt))
	if err != nil {
		return true
	}
	return now.Sub(last) > maxAge
}

// MismatchFinding returns the stable warning finding when the declared build
// tag differs from the build tag observed running. Equal tags, and a card with
// no declared build or no observation, yield the zero finding: no expectation
// is not a mismatch, and no observation is staleness, not mismatch.
func MismatchFinding(card, desired, running string) model.Finding {
	if desired == "" || running == "" || desired == running {
		return model.Finding{}
	}
	return model.Finding{
		Code:     MismatchCode,
		Severity: model.SeverityWarning,
		Card:     card,
		Field:    "observed.running_build",
		Message:  fmt.Sprintf("declared build %q differs from the running build %q", desired, running),
		Fix:      "align declared.desired_build with the running build, or rebuild to the desired tag",
	}
}

// WorkloadMismatchFinding is the R38/S9 §6 form of the same rule for the
// per-workload collection. It returns the stable build_mismatch code (one code,
// so a reader counts drift once) with a field that names the workload, and it
// never treats a missing expectation or a missing observation as drift:
// staleness and workload_absent cover those.
func WorkloadMismatchFinding(card, workload, desired, running string) model.Finding {
	if desired == "" || running == "" || desired == running {
		return model.Finding{}
	}
	return model.Finding{
		Code:     MismatchCode,
		Severity: model.SeverityWarning,
		Card:     card,
		Field:    "observed.workloads." + workload + ".version",
		Message:  fmt.Sprintf("workload %q runs %q but %q is declared", workload, running, desired),
		Fix:      "align declared.desired_builds." + workload + " with the running version, or redeploy " + workload,
	}
}

// WorkloadAbsentFinding reports a desired workload with no observation. Not seen
// and at-the-desired-version must never collapse, so the absence is its own code
// rather than a silent pass (R38/S9 §6).
func WorkloadAbsentFinding(card, workload string) model.Finding {
	return model.Finding{
		Code:     model.WorkloadAbsentCode,
		Severity: model.SeverityWarning,
		Card:     card,
		Field:    "observed.workloads",
		Message:  fmt.Sprintf("declared workload %q was not observed on this card", workload),
		Fix:      "observe it (james observe <card> workloads." + workload + "=<version> --how \"<read>\") or remove the expectation",
	}
}
