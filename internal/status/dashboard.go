// Package status holds the read-model's derived-value rules (A5/A7). This
// file adds the pure dashboard and store-health rules used by `status` and
// `doctor`. Like derived.go, it reads no store, file, network or clock of its
// own: every input is a value supplied by the command layer, and no derived
// value or health finding is written back to a card. The injected clock is
// used only to compare against a supplied max-age (A5).
package status

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// Card is one store-relative card path and its decoded value. The command
// layer supplies it; this package never reads the store.
type Card struct {
	Path string
	Card model.Card
}

// Input is one dashboard computation. MaxAge <= 0 disables the stale rule;
// Now is the caller's clock so the boundary is testable without time.Now.
// VolumeRate overrides the wired catalog lookup for this computation; nil uses
// SetVolumeRate's hook, so `status` prices a declared disk from the same table
// `list` and `show` read.
type Input struct {
	Cards      []Card
	MaxAge     time.Duration
	Now        time.Time
	VolumeRate VolumeRateInput
	// StrictPrices is the R50.5 strict mode: every fixture-backed figure is
	// withheld as "?" while the provenance map still says why. It never
	// changes a finding or an exit code.
	StrictPrices bool
}

// VolumeRateInput resolves one volume type's per-GB-month rate for a region.
// The empty string means the type has no known price, which leaves per_day
// UNKNOWN instead of billing a rate nobody supplied.
type VolumeRateInput func(volumeType, region string) string

// volumeRateHook is wired once by the command layer (internal/cmd/catalog.go)
// to the offline catalog. It holds no data of its own, so this package still
// reads no store and no file: it asks its caller for the one price it needs.
var volumeRateHook VolumeRateInput

// SetVolumeRate wires the offline catalog's volume lookup. A nil resolver, and
// a package with none wired at all, leaves every declared disk UNKNOWN.
func SetVolumeRate(fn VolumeRateInput) { volumeRateHook = fn }

// VolumePriceFor returns the card's declared disk price in dollars per GB per
// month from the wired catalog, or "" when the card declares no disk or no
// type, or when the catalog does not price that type in the card's region. The
// region is the card's creation scope; a scopeless card has no region, so only
// a wildcard price can serve it. No default type and no default rate is ever
// substituted.
func VolumePriceFor(card model.Card) string {
	return volumePriceFor(card, volumeRateHook)
}

func volumePriceFor(card model.Card, resolve VolumeRateInput) string {
	if resolve == nil || card.Declared.StorageGB <= 0 {
		return ""
	}
	volumeType := strings.TrimSpace(card.Declared.VolumeType)
	if volumeType == "" {
		return ""
	}
	region := ""
	if card.Scope != nil {
		region = strings.TrimSpace(card.Scope.Region)
	}
	return resolve(volumeType, region)
}

// CountRow is one state and its card count, in deterministic state order.
type CountRow struct {
	State string `json:"state"`
	Count int    `json:"count"`
}

// CostRow is one card's derived cost/day. Finding is nil when the card is
// priced or unpriced without refusal, and non-nil only when the named source
// or a present rate is refused. A pointer is what makes json's omitempty drop
// the member: encoding/json never omits an empty struct value.
type CostRow struct {
	Card    string                 `json:"card"`
	PerDay  string                 `json:"per_day"`
	Source  map[string]PriceSource `json:"price_source,omitempty"`
	Finding *model.Finding         `json:"finding,omitempty"`
}

// Dashboard is the one screen R13 asks for: counts by state, cost, stale
// cards, mismatches and the findings behind them. The next action is added by
// the command layer from gates findings, so this package stays independent of
// gates (gates already imports status).
type Dashboard struct {
	Total      int             `json:"total"`
	Counts     []CountRow      `json:"counts"`
	Costs      []CostRow       `json:"costs"`
	CostTotal  string          `json:"cost_total"`
	Excluded   int             `json:"excluded_fixture"`
	Stale      []string        `json:"stale"`
	Mismatches []string        `json:"mismatches"`
	Findings   []model.Finding `json:"findings"`
}

// Build derives a dashboard from decoded cards. It never edits the supplied
// cards or returns a pointer into them.
func Build(in Input) Dashboard {
	out := Dashboard{}
	counts := make(map[string]int)
	resolve := in.VolumeRate
	if resolve == nil {
		resolve = volumeRateHook
	}
	totalCents := int64(0)
	for _, item := range in.Cards {
		// R51.1/S15 §1: an unbound card counts under its derived state, so a
		// store holding a card from `new` reports one draft rather than a card
		// with no state at all.
		if state := strings.TrimSpace(model.DisplayState(item.Card)); state != "" {
			counts[state]++
		}
		out.Total++

		cost := CostPerDay(item.Path, RateInput{
			Source:           item.Card.Declared.RateSource,
			Hourly:           item.Card.Declared.HourlyRate,
			Monthly:          item.Card.Declared.MonthlyRate,
			StorageGB:        item.Card.Declared.StorageGB,
			VolumeType:       item.Card.Declared.VolumeType,
			VolumePerGBMonth: volumePriceFor(item.Card, resolve),
			InstanceType:     item.Card.Observed.Size,
			Region:           regionOf(item.Card),
		})
		row := CostRow{
			Card:   item.Path,
			PerDay: RenderCost(cost, in.StrictPrices),
			Source: sourcesOrEmpty(cost.Sources),
		}
		if cost.Finding.Code != "" {
			finding := cost.Finding
			row.Finding = &finding
			out.Findings = append(out.Findings, cost.Finding)
		}
		// R50.3: a fleet total sums only cards whose every component is
		// attributed to a probe, an overlay or a manual entry. A fixture-backed
		// estimate is counted separately instead, so a wrong seed can never
		// become the budget.
		if AnyFixture(cost.Sources) {
			out.Excluded++
		} else if cents, ok := perDayCents(cost.PerDay); ok {
			totalCents += cents
		}
		out.Costs = append(out.Costs, row)

		// R51/S15 §2: while a card is a draft no instance-derived judgement is
		// made. Staleness is a statement about an observation a draft does not
		// have, so it is withheld rather than answered "stale"; the same rule
		// covers the declared-vs-observed build pair and the per-workload
		// collection, both of which presuppose an instance to compare against.
		if model.IsDraft(item.Card) {
			continue
		}
		if in.MaxAge > 0 && Stale(LastObservation(item.Card), in.MaxAge, in.Now) {
			out.Stale = append(out.Stale, item.Path)
		}
		if f := MismatchFinding(item.Path, item.Card.Declared.DesiredBuild, item.Card.Observed.RunningBuild); f.Code != "" {
			out.Mismatches = append(out.Mismatches, item.Path)
			out.Findings = append(out.Findings, f)
		}
		// A per-workload drift is the same mismatch for a summary reader
		// (R38/S9 §6): one card name in the list, one finding per workload.
		for _, workload := range item.Card.Observed.Workloads {
			if f := WorkloadMismatchFinding(item.Path, workload.Name, item.Card.Declared.DesiredBuilds[workload.Name], workload.Version); f.Code != "" {
				out.Mismatches = append(out.Mismatches, item.Path)
				out.Findings = append(out.Findings, f)
			}
		}
	}
	out.CostTotal = planFormatCents(totalCents)

	for state, count := range counts {
		out.Counts = append(out.Counts, CountRow{State: state, Count: count})
	}
	sort.Slice(out.Counts, func(i, j int) bool { return out.Counts[i].State < out.Counts[j].State })
	out.Stale = uniqueSorted(out.Stale)
	out.Mismatches = uniqueSorted(out.Mismatches)
	out.Findings = sortFindings(out.Findings)
	return out
}

// regionOf is the card's creation region, or "" for a scopeless card. It is
// the region a catalog row is looked up in; an empty region never guesses one.
func regionOf(card model.Card) string {
	if card.Scope == nil {
		return ""
	}
	return strings.TrimSpace(card.Scope.Region)
}

// sourcesOrEmpty keeps the wire shape an object even for an unpriced card: a
// JSON null would read as "unknown source" instead of "no component".
func sourcesOrEmpty(in map[string]PriceSource) map[string]PriceSource {
	out := make(map[string]PriceSource, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// perDayCents parses a two-place dollars-per-day figure into whole cents. It
// accepts only what formatCents emits, so UNKNOWN ("?") can never sum as 0.
func perDayCents(perDay string) (int64, bool) {
	whole, frac, ok := strings.Cut(strings.TrimSpace(perDay), ".")
	if !ok || whole == "" || len(frac) != 2 {
		return 0, false
	}
	var dollars, cents int64
	if _, err := fmt.Sscanf(whole, "%d", &dollars); err != nil || dollars < 0 {
		return 0, false
	}
	if _, err := fmt.Sscanf(frac, "%d", &cents); err != nil || cents < 0 || cents > 99 {
		return 0, false
	}
	return dollars*100 + cents, true
}

// planFormatCents renders a non-negative whole-cent sum with two places.
func planFormatCents(cents int64) string {
	if cents < 0 {
		cents = 0
	}
	return fmt.Sprintf("%d.%02d", cents/100, cents%100)
}

// LastObservation returns the newest observe timestamp on a card. It applies
// the same rule as gates.lastObservation, which is read-only here: derived.go
// is outside this card's write roots, so the rule is repeated in this file
// rather than by editing the merged file. The clock stays with the caller.
// LastObservation is the newest truthful observe timestamp on a card, or
// an empty string when none exists. Read verbs share this one rule.
func LastObservation(card model.Card) string {
	var latest time.Time
	stamp := ""
	for _, change := range card.ChangeLog {
		if change.Verb != "observe" || strings.TrimSpace(change.At) == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339, strings.TrimSpace(change.At))
		if err != nil {
			continue
		}
		if stamp == "" || at.After(latest) {
			latest, stamp = at, strings.TrimSpace(change.At)
		}
	}
	return stamp
}

func uniqueSorted(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func sortFindings(in []model.Finding) []model.Finding {
	if len(in) == 0 {
		return nil
	}
	out := append([]model.Finding(nil), in...)
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Card != b.Card {
			return a.Card < b.Card
		}
		if a.Field != b.Field {
			return a.Field < b.Field
		}
		if a.Code != b.Code {
			return a.Code < b.Code
		}
		if a.Message != b.Message {
			return a.Message < b.Message
		}
		return a.Fix < b.Fix
	})
	return out
}

// HealthInput is the doctor verb's whole input: store-relative file names and
// their bytes, plus config.yaml bytes. Doctor supplies them; this rule never
// opens a file and never writes one.
type HealthInput struct {
	Files  map[string][]byte
	Config []byte
}

// UnmanagedMarkdown is one file the store does not manage, with the front
// matter it would need. The text is a suggestion only; doctor never applies it.
type UnmanagedMarkdown struct {
	Path        string `json:"path"`
	FrontMatter string `json:"front_matter"`
}

// DuplicateIDPair names two files claiming the same immutable id. The command
// layer turns it into a gates.DuplicateIDGate finding, so the code and fix are
// the merged A6 table's, not a second spelling here.
type DuplicateIDPair struct {
	ID    string `json:"id"`
	Card  string `json:"card"`
	Other string `json:"other"`
}

// HealthReport is doctor's read-only store-health result. SchemaVersion is 0
// when no config was supplied; the refusal for an unsupported version belongs
// to gates.SchemaVersionUnsupportedGate at the command layer.
type HealthReport struct {
	StoreOK        bool                `json:"store_ok"`
	CardCount      int                 `json:"card_count"`
	UnmanagedCount int                 `json:"unmanaged_count"`
	SchemaVersion  int                 `json:"schema_version"`
	Unmanaged      []UnmanagedMarkdown `json:"unmanaged"`
	DuplicateIDs   []DuplicateIDPair   `json:"duplicate_ids"`
}

// Health derives doctor's report from supplied bytes. It reports what it can
// prove: a bad card is skipped, never repaired, and one bad card does not hide
// the rest. No input byte is changed.
func Health(in HealthInput) HealthReport {
	out := HealthReport{StoreOK: true}
	names := make([]string, 0, len(in.Files))
	for name := range in.Files {
		names = append(names, name)
	}
	sort.Strings(names)

	if len(in.Config) != 0 {
		var cfg model.Config
		if len(yamlio.DecodeYAML("config.yaml", in.Config, &cfg)) == 0 {
			out.SchemaVersion = cfg.SchemaVersion
		}
	}

	ids := make(map[string]string, len(names))
	for _, name := range names {
		if name == "config.yaml" {
			continue // config is parsed above, not a machine card
		}
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".yaml" && ext != ".yml" {
			out.UnmanagedCount++
			out.Unmanaged = append(out.Unmanaged, UnmanagedMarkdown{
				Path:        name,
				FrontMatter: suggestedFrontMatter(name),
			})
			continue
		}
		out.CardCount++
		var card model.Card
		if _, findings := yamlio.Decode(name, in.Files[name], &card); len(findings) != 0 || card.ID == "" {
			continue
		}
		if other, seen := ids[card.ID]; seen {
			out.DuplicateIDs = append(out.DuplicateIDs, DuplicateIDPair{ID: card.ID, Card: name, Other: other})
			continue
		}
		ids[card.ID] = name
	}
	return out
}

// suggestedFrontMatter renders a strict-decodable skeleton from the file stem.
// It invents no cost, state, adapter or credential value: those stay blank for
// the owner or an observing verb to fill.
func suggestedFrontMatter(path string) string {
	stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	data, err := yaml.Marshal(&model.Card{ID: stem, Name: stem})
	if err != nil {
		return "---\n---\n"
	}
	return "---\n" + string(data) + "---\n"
}
