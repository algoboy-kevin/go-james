// Package status: the one cost derivation (R55/S18).
//
// A day's bill is a list of parts, one per cost input, and the total is their
// sum. CostPerDay renders its figure from this file, and `show --why` renders
// the same list, so the lines that explain a number and the number itself
// cannot drift: one derivation, two renderings.
//
// The file stays as pure as derived.go: it reads no file, clock, network or
// store, and it writes no derived value back to a card. The only I/O it needs
// (catalog provenance and the volume price) arrives through the hooks
// provenance.go and dashboard.go already wire in the command layer.
package status

import (
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"

	"github.com/algoboy-kevin/go-james/internal/model"
)

// The two calendar facts the bill uses. R44/S11 §1 fixes one month at 30 days
// and one day at 24 hours; the breakdown must not introduce a second
// convention, so both formulas read these constants.
const (
	hoursPerDay  = 24
	daysPerMonth = 30
)

// Cost input units. They are wire values on a breakdown part, so a reader
// knows whether the rate is per hour, per month or per GB-month.
const (
	UnitHour        = "hour"
	UnitMonth       = "month"
	UnitGBMonth     = "GB-month"
	noSizeLabel     = "unknown"
	unaccountedZero = "none"
)

// Missing input names. They are the card fields the derivation needed and the
// card did not carry, ordered the way the bill consumes them. The names match
// the declared and observed spellings model.MissingLaunchInputs already uses,
// so one input is never called two things.
const (
	MissingRateSource  = "rate_source"
	MissingHourlyRate  = "hourly_rate"
	MissingMonthlyRate = "monthly_rate"
	MissingSize        = "size"
	MissingVolumeType  = "volume_type"
	MissingStorageGB   = "storage_gb"
	MissingVolumePrice = "volume_price_per_gb_month"
)

// missingOrder is the deterministic order every Missing list is printed in.
// A map would make the wire order unstable; the slice is the contract.
func missingOrder() []string {
	return []string{
		MissingRateSource,
		MissingHourlyRate,
		MissingMonthlyRate,
		MissingSize,
		MissingVolumeType,
		MissingStorageGB,
		MissingVolumePrice,
	}
}

// Part is one cost input and how it contributes to the day total.
//
// Kind is the R50 component key (instance, storage). Label is the machine or
// disk the rate belongs to ("t4g.micro", "10 GB gp3"); it is a display fact,
// not a wire member. Rate and Unit are the rate exactly as supplied and the
// period it is quoted in. Arithmetic is the same rate spelled as the sum the
// operator can check ("0.0108/h x 24"). Amount is the part's share of the day
// in dollars with two places, allocated so the parts always add up to Total.
type Part struct {
	Kind       string
	Label      string
	Rate       string
	Unit       string
	Arithmetic string
	Amount     string
	Source     PriceSource
}

// Breakdown is one card's day cost, explained. Total is the figure cost/day
// renders. Monthly is the same total on the fixed 30-day month, shown as a
// convenience and never as a second computation. Missing names, in stable
// order, the card inputs the derivation needed and did not get. Sources is the
// R50 provenance map for the priced components, nil for a total the rules
// could not compute.
type Breakdown struct {
	Total   string
	Monthly string
	Parts   []Part
	Missing []string
	Sources map[string]PriceSource
	Finding model.Finding
}

// CostBreakdown derives a card's day cost as parts. It is the one function the
// total and the explanation both come from: CostPerDay returns Total, and
// `show --why` prints Parts.
//
// The branches are the shipped R43/R44 rules, unchanged: an unknown or empty
// rate_source is a refusal; a present but unparseable rate is a refusal; no
// rate at all is unpriced, not refused (so `show --why` exits 0 and names the
// missing input); a declared disk needs both its type and its catalog price or
// the total stays UNKNOWN rather than an instance-only figure that omits it.
func CostBreakdown(card string, in RateInput) Breakdown {
	out := Breakdown{Total: Unknown}

	if finding := RateSourceFinding(card, in.Source); finding.Code != "" {
		out.Finding = finding
		out.Missing = normalizeMissing([]string{MissingRateSource})
		return out
	}

	instance, instanceRate, finding := instanceCost(card, in)
	if finding.Code != "" {
		// A rate that is present but not a number is refused, not "missing":
		// the field is there, its value is wrong. It is still named so the
		// operator knows which line cannot be computed.
		out.Finding = finding
		out.Parts = append(out.Parts, instance)
		out.Missing = normalizeMissing([]string{missingField(finding.Field)})
		return out
	}
	if instanceRate == nil {
		// No rate declared: unpriced, not refused (R55.4).
		missing := []string{MissingHourlyRate, MissingMonthlyRate}
		if needsSize(in) {
			missing = append(missing, MissingSize)
		}
		out.Missing = normalizeMissing(missing)
		return out
	}

	out.Parts = append(out.Parts, instance)
	if in.StorageGB > 0 {
		return storageBreakdown(out, card, in, instanceRate)
	}

	out.Total = formatCents(instanceRate)
	out.Monthly = formatCents(new(big.Rat).Mul(instanceRate, big.NewRat(daysPerMonth, 1)))
	out.Sources = map[string]PriceSource{}
	if src, ok := instanceSource(in); ok {
		out.Sources[ComponentInstance] = src
	}
	out.Parts[0].Amount = out.Total
	out.Parts[0].Source = out.Sources[ComponentInstance]

	missing := []string{}
	if needsSize(in) {
		missing = append(missing, MissingSize)
	}
	// A declared volume type with no size is a half-declared disk: the disk is
	// not billed, so the bill is the instance alone and the card is told which
	// input the storage line would have needed.
	if strings.TrimSpace(in.VolumeType) != "" && in.StorageGB <= 0 {
		missing = append(missing, MissingStorageGB)
	}
	out.Missing = normalizeMissing(missing)
	return out
}

// storageBreakdown finishes a bill that declared a disk. It keeps the rule
// that a disk with no price, no type or an unparseable price leaves the total
// UNKNOWN: the instance-only figure would understate the machine.
func storageBreakdown(out Breakdown, card string, in RateInput, instanceRate *big.Rat) Breakdown {
	storage, volumeRate, finding := storageCost(card, in)
	out.Parts = append(out.Parts, storage)
	if finding.Code != "" {
		out.Finding = finding
		out.Missing = normalizeMissing([]string{MissingVolumePrice})
		return out
	}
	if volumeRate == nil {
		field := MissingVolumePrice
		if strings.TrimSpace(in.VolumeType) == "" {
			field = MissingVolumeType
		}
		out.Missing = normalizeMissing([]string{field})
		return out
	}

	total := new(big.Rat).Add(instanceRate, volumeRate)
	out.Total = formatCents(total)
	out.Monthly = formatCents(new(big.Rat).Mul(total, big.NewRat(daysPerMonth, 1)))
	out.Sources = map[string]PriceSource{}
	if src, ok := instanceSource(in); ok {
		out.Sources[ComponentInstance] = src
	}
	if src, ok := volumeSource(in); ok {
		out.Sources[ComponentStorage] = src
	}

	// One rounding rule for both renderings: the parts are allocated so their
	// two-place amounts add up to the two-place total exactly. Rounding each
	// part on its own and then rounding the sum can disagree by a cent, and a
	// breakdown that does not sum is not an explanation.
	amounts := allocateCents([]*big.Rat{instanceRate, volumeRate})
	out.Parts[0].Amount = formatCentsInt(amounts[0])
	out.Parts[1].Amount = formatCentsInt(amounts[1])
	out.Parts[0].Source = out.Sources[ComponentInstance]
	out.Parts[1].Source = out.Sources[ComponentStorage]
	return out
}

// instanceCost returns the instance line and its exact per-day rational. A nil
// rate with a zero finding means the card declared no rate at all.
func instanceCost(card string, in RateInput) (Part, *big.Rat, model.Finding) {
	part := Part{
		Kind:  ComponentInstance,
		Label: strings.TrimSpace(in.InstanceType),
	}
	if part.Label == "" {
		part.Label = noSizeLabel
	}
	if strings.TrimSpace(in.Hourly) != "" {
		rate, ok := parseRate(in.Hourly)
		if !ok {
			return uncomputed(part, strings.TrimSpace(in.Hourly), UnitHour,
					strings.TrimSpace(in.Hourly)+"/h x "+strconv.Itoa(hoursPerDay)),
				nil, rateInvalid(card, "declared.hourly_rate")
		}
		part.Rate = strings.TrimSpace(in.Hourly)
		part.Unit = UnitHour
		part.Arithmetic = part.Rate + "/h x " + strconv.Itoa(hoursPerDay)
		return part, new(big.Rat).Mul(rate, big.NewRat(hoursPerDay, 1)), model.Finding{}
	}
	if strings.TrimSpace(in.Monthly) != "" {
		rate, ok := parseRate(in.Monthly)
		if !ok {
			return uncomputed(part, strings.TrimSpace(in.Monthly), UnitMonth,
					strings.TrimSpace(in.Monthly)+"/month / "+strconv.Itoa(daysPerMonth)),
				nil, rateInvalid(card, "declared.monthly_rate")
		}
		part.Rate = strings.TrimSpace(in.Monthly)
		part.Unit = UnitMonth
		part.Arithmetic = part.Rate + "/month / " + strconv.Itoa(daysPerMonth)
		return part, new(big.Rat).Quo(rate, big.NewRat(daysPerMonth, 1)), model.Finding{}
	}
	part.Amount = Unknown
	return part, nil, model.Finding{}
}

// storageCost returns the disk line and its exact per-day rational. A nil rate
// with a zero finding means the type or its price is absent.
func storageCost(card string, in RateInput) (Part, *big.Rat, model.Finding) {
	part := Part{
		Kind:  ComponentStorage,
		Label: model.DiskLabel(in.StorageGB, in.VolumeType),
		Rate:  strings.TrimSpace(in.VolumePerGBMonth),
		Unit:  UnitGBMonth,
	}
	rate := part.Rate
	if rate == "" {
		rate = Unknown
	}
	part.Arithmetic = fmt.Sprintf("%s/GB-month x %d / %d", rate, in.StorageGB, daysPerMonth)

	volume, finding := volumeRate(card, in)
	if finding.Code != "" {
		return uncomputed(part, part.Rate, part.Unit, part.Arithmetic), nil, finding
	}
	if volume == nil {
		part.Amount = Unknown
		return part, nil, model.Finding{}
	}
	return part, volume, model.Finding{}
}

// uncomputed marks a part whose rate is named but whose amount cannot be
// computed, so the text can print the rate and the ? side by side.
func uncomputed(part Part, rate, unit, arithmetic string) Part {
	part.Rate = rate
	part.Unit = unit
	part.Arithmetic = arithmetic
	part.Amount = Unknown
	return part
}

// needsSize reports whether the bill cannot attribute its instance rate
// without the observed instance type. A `catalog` rate is only as good as the
// row it came from, and the row is found by type; manual and api rates do not
// need one. This is a missing input, never a refusal: the figure is still
// rendered, marked as the estimate it is (R50.6).
func needsSize(in RateInput) bool {
	if strings.TrimSpace(in.InstanceType) != "" {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(in.Source), "catalog")
}

// missingField turns a finding's declared field into the input name a missing
// line prints: declared.hourly_rate becomes hourly_rate.
func missingField(field string) string {
	return strings.TrimPrefix(strings.TrimSpace(field), "declared.")
}

// normalizeMissing dedupes and orders the missing inputs by the bill's own
// order, so the text and the wire never list one input twice and both list
// them the same way on every run.
func normalizeMissing(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, name := range missingOrder() {
		if seen[name] {
			continue
		}
		for _, candidate := range in {
			if candidate == name {
				seen[name] = true
				out = append(out, name)
				break
			}
		}
	}
	return out
}

// UnaccountedCents returns how much of Total the parts do not explain, in
// whole cents. The second result is false when the total is not a figure.
// By construction this is zero: allocateCents makes the parts add up. The
// check is kept because an explanation that silently fails to sum is the
// defect R55 exists to prevent.
func (b Breakdown) UnaccountedCents() (int64, bool) {
	total, ok := perDayCents(b.Total)
	if !ok {
		return 0, false
	}
	var sum int64
	onlyCents := true
	for _, part := range b.Parts {
		cents, ok := perDayCents(part.Amount)
		if !ok {
			onlyCents = false
			continue
		}
		sum += cents
	}
	if !onlyCents && sum == 0 && len(b.Parts) != 0 {
		return 0, false
	}
	return total - sum, true
}

// Unaccounted renders the audit line for the text breakdown: "none" when the
// parts sum to the total, otherwise the shortfall in dollars. A total that is
// not a figure has no audit line, and neither does a bill with no parts.
func (b Breakdown) Unaccounted() (string, bool) {
	if len(b.Parts) == 0 {
		return "", false
	}
	cents, ok := b.UnaccountedCents()
	if !ok {
		return "", false
	}
	if cents == 0 {
		return unaccountedZero, true
	}
	return formatCentsInt(big.NewInt(cents)), true
}

// centsOf rounds a non-negative dollar rational to whole cents, half-up. It is
// the one rounding rule every figure in this file goes through.
func centsOf(dollars *big.Rat) *big.Int {
	cents := new(big.Rat).Mul(dollars, big.NewRat(100, 1))
	rounded, rem := new(big.Int).QuoRem(cents.Num(), cents.Denom(), new(big.Int))
	if new(big.Int).Lsh(rem, 1).Cmp(cents.Denom()) >= 0 {
		rounded.Add(rounded, big.NewInt(1))
	}
	return rounded
}

// formatCentsInt renders whole cents with two decimal places.
func formatCentsInt(cents *big.Int) string {
	whole, frac := new(big.Int).QuoRem(cents, big.NewInt(100), new(big.Int))
	return fmt.Sprintf("%d.%02d", whole, frac)
}

// allocateCents splits a total into per-part cents that add up to the rounded
// total exactly. Each part first takes the floor of its exact cents; the cents
// left over by the total's own rounding go to the parts with the largest
// fractional remainder, ties broken by the part's position. Every part is then
// either its true floor or one cent above it, so no line is misstated and the
// printed lines sum to the printed total.
func allocateCents(parts []*big.Rat) []*big.Int {
	out := make([]*big.Int, len(parts))
	if len(parts) == 0 {
		return out
	}
	total := new(big.Rat)
	used := new(big.Int)
	remainders := make([]*big.Rat, len(parts))
	for i, part := range parts {
		cents := new(big.Rat).Mul(part, big.NewRat(100, 1))
		floor, rem := new(big.Int).QuoRem(cents.Num(), cents.Denom(), new(big.Int))
		out[i] = floor
		remainders[i] = new(big.Rat).SetFrac(rem, cents.Denom())
		used.Add(used, floor)
		total.Add(total, part)
	}
	remaining := new(big.Int).Sub(centsOf(total), used)
	if remaining.Sign() <= 0 {
		return out
	}

	order := make([]int, len(parts))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		return remainders[order[a]].Cmp(remainders[order[b]]) > 0
	})

	// At most one cent per part in the normal case. The loop is bounded so a
	// pathological input still cannot drop cents or spin: any cent that has no
	// part left in a pass goes to the first part.
	for remaining.Sign() > 0 {
		moved := false
		for _, index := range order {
			if remaining.Sign() == 0 {
				break
			}
			out[index].Add(out[index], big.NewInt(1))
			remaining.Sub(remaining, big.NewInt(1))
			moved = true
		}
		if !moved {
			break
		}
	}
	return out
}
