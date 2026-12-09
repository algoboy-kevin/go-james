package status_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/schema"
	"github.com/algoboy-kevin/go-james/internal/status"
)

// TestUnknownRatePrintsQuestion is the A5 money rule at the package boundary:
// a card with no named source is unpriced ("?") and, when the source is the
// problem, carries a refusal. The figure is never a number invented from
// another field. The test also proves the figure comes from the passed rates
// and not from shared state.
func TestUnknownRatePrintsQuestion(t *testing.T) {
	const card = "machines/web-1.yaml"
	cases := []struct {
		name string
		in   status.RateInput
		code string
	}{
		{"no named source", status.RateInput{Hourly: "1.25"}, status.RateSourceCode},
		{"unknown source", status.RateInput{Source: "memory", Hourly: "1.25"}, status.RateSourceCode},
		{"valid source without rate", status.RateInput{Source: "manual"}, ""},
		{"blank rate", status.RateInput{Source: "manual", Hourly: "  "}, ""},
		{"non-numeric rate", status.RateInput{Source: "manual", Hourly: "about a dollar"}, status.RateInvalidCode},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := status.CostPerDay(card, tc.in)
			if got.PerDay != status.Unknown {
				t.Errorf("PerDay = %q, want %q", got.PerDay, status.Unknown)
			}
			if strings.ContainsAny(got.PerDay, "0123456789") {
				t.Errorf("PerDay = %q, want a question mark, never a number", got.PerDay)
			}
			if tc.code == "" {
				if got.Finding != (model.Finding{}) {
					t.Errorf("finding = %+v, want zero", got.Finding)
				}
				return
			}
			assertFinding(t, tc.code, card, "", got.Finding)
		})
	}

	// A real lookup does produce a figure, and it is a pure value.
	first := status.CostPerDay(card, status.RateInput{Source: "manual", Hourly: "1.25"})
	second := status.CostPerDay(card, status.RateInput{Source: "manual", Hourly: "1.25"})
	if first.PerDay != "30.00" || first.PerDay != second.PerDay {
		t.Fatalf("lookup = %q then %q, want 30.00 both times", first.PerDay, second.PerDay)
	}
	first.PerDay = "9.99"
	if third := status.CostPerDay(card, status.RateInput{Source: "manual", Hourly: "1.25"}); third.PerDay != "30.00" {
		t.Errorf("editing one result changed a later call: %q", third.PerDay)
	}
}

// TestRateSourceEnum pins the named-source allow-list: only api, catalog and
// manual are accepted; empty and unknown sources are refused with the stable
// RateSourceCode and the cost stays "?".
func TestRateSourceEnum(t *testing.T) {
	const card = "machines/web-1.yaml"
	for _, source := range status.RateSources() {
		if finding := status.RateSourceFinding(card, source); finding.Code != "" {
			t.Errorf("RateSourceFinding(%q) = %+v, want zero", source, finding)
		}
		if cost := status.CostPerDay(card, status.RateInput{Source: source, Hourly: "1.00"}); cost.PerDay != "24.00" {
			t.Errorf("CostPerDay(%q) = %q, want 24.00", source, cost.PerDay)
		}
	}

	refusals := []string{"", "bogus", "MANUAL", " manual", "manual\n"}
	for _, source := range refusals {
		finding := status.RateSourceFinding(card, source)
		assertFinding(t, status.RateSourceCode, card, "declared.rate_source", finding)
		if finding.Severity != model.SeverityError {
			t.Errorf("finding(%q).Severity = %q, want error", source, finding.Severity)
		}
		cost := status.CostPerDay(card, status.RateInput{Source: source, Hourly: "1.00"})
		if cost.PerDay != status.Unknown {
			t.Errorf("CostPerDay(%q).PerDay = %q, want %q", source, cost.PerDay, status.Unknown)
		}
		if cost.Finding.Code != status.RateSourceCode {
			t.Errorf("CostPerDay(%q) finding = %q, want %q", source, cost.Finding.Code, status.RateSourceCode)
		}
	}

	// RateSources is a fresh slice: editing it cannot change the allow-list.
	allowed := status.RateSources()
	allowed[0] = "bogus"
	if finding := status.RateSourceFinding(card, "api"); finding.Code != "" {
		t.Errorf("editing RateSources changed the allow-list: %+v", finding)
	}
}

// TestStaleFromMaxAge pins the strict boundary: exactly maxAge old is fresh,
// one nanosecond older is stale, an unreadable or missing stamp is stale, and
// a future stamp is fresh. The clock is a parameter, so the boundary is
// testable without time.Now.
func TestStaleFromMaxAge(t *testing.T) {
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name  string
		stamp string
		want  bool
	}{
		{"never observed", "", true},
		{"exactly max age", "2026-11-26T10:00:00Z", false},
		{"one nanosecond older", "2026-11-26T09:59:59.999999999Z", true},
		{"one nanosecond newer", "2026-11-26T10:00:00.000000001Z", false},
		{"just observed", now.Format(time.RFC3339), false},
		{"future stamp", "2026-11-28T10:00:00Z", false},
		{"unreadable stamp", "yesterday", true},
		{"offset zone", "2026-11-26T02:00:00-08:00", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := status.Stale(tc.stamp, 24*time.Hour, now); got != tc.want {
				t.Errorf("Stale(%q) = %v, want %v", tc.stamp, got, tc.want)
			}
		})
	}

	shorter := []struct {
		name  string
		stamp string
		want  bool
	}{
		{"exactly one hour", "2026-11-27T09:00:00Z", false},
		{"one hour plus one nanosecond", "2026-11-27T08:59:59.999999999Z", true},
		{"thirty minutes", "2026-11-27T09:30:00Z", false},
	}
	for _, tc := range shorter {
		t.Run(tc.name, func(t *testing.T) {
			if got := status.Stale(tc.stamp, time.Hour, now); got != tc.want {
				t.Errorf("Stale(%q, 1h) = %v, want %v", tc.stamp, got, tc.want)
			}
		})
	}

	first := status.Stale("2026-11-26T09:59:59Z", time.Hour, now)
	second := status.Stale("2026-11-26T09:59:59Z", time.Hour, now)
	if !first || first != second {
		t.Errorf("Stale is not deterministic: %v then %v", first, second)
	}
}

// TestMismatchDeclaredVsObserved pins the A6 reading rule: a declared build
// tag that differs from the observed running build yields the stable
// mismatch warning; equal tags, a missing expectation and a missing
// observation yield no finding.
func TestMismatchDeclaredVsObserved(t *testing.T) {
	const card = "machines/web-1.yaml"
	cases := []struct {
		name     string
		desired  string
		running  string
		wantCode string
	}{
		{"equal tags", "v1.2.3", "v1.2.3", ""},
		{"both empty", "", "", ""},
		{"no declared build", "", "v1.2.3", ""},
		{"no observed build", "v1.2.3", "", ""},
		{"different tags", "v1.2.3", "v2.0.0", status.MismatchCode},
		{"case differs", "v1.2.3", "V1.2.3", status.MismatchCode},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			finding := status.MismatchFinding(card, tc.desired, tc.running)
			if tc.wantCode == "" {
				if finding != (model.Finding{}) {
					t.Errorf("finding = %+v, want zero", finding)
				}
				return
			}
			assertFinding(t, tc.wantCode, card, "observed.running_build", finding)
			if finding.Severity != model.SeverityWarning {
				t.Errorf("Severity = %q, want warning", finding.Severity)
			}
			if !strings.Contains(finding.Message, tc.desired) || !strings.Contains(finding.Message, tc.running) {
				t.Errorf("Message = %q, want both tags %q and %q", finding.Message, tc.desired, tc.running)
			}
		})
	}
}

// TestRateInvalid pins the refusal for a rate that is present but not a
// number: it is refused with RateInvalidCode and the card stays unpriced.
func TestRateInvalid(t *testing.T) {
	cases := []struct {
		name  string
		field string
		in    status.RateInput
	}{
		{"non-numeric hourly", "declared.hourly_rate", status.RateInput{Source: "manual", Hourly: "about a dollar"}},
		{"negative hourly", "declared.hourly_rate", status.RateInput{Source: "manual", Hourly: "-1"}},
		{"non-numeric monthly", "declared.monthly_rate", status.RateInput{Source: "manual", Monthly: "about a dollar"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := status.CostPerDay("machines/web-1.yaml", tc.in)
			if got.PerDay != status.Unknown {
				t.Errorf("PerDay = %q, want %q", got.PerDay, status.Unknown)
			}
			assertFinding(t, status.RateInvalidCode, "machines/web-1.yaml", tc.field, got.Finding)
		})
	}
}

// TestCostPerDayConversions pins the two calendar conversions and the
// documented hourly-wins rule. The exact rational arithmetic is why a
// 0.0336/hour card reads 0.81/day, not 0.80 or 0.82.
func TestCostPerDayConversions(t *testing.T) {
	cases := []struct {
		name string
		in   status.RateInput
		want string
	}{
		{"hourly", status.RateInput{Source: "manual", Hourly: "1.25"}, "30.00"},
		{"sub-cent hourly", status.RateInput{Source: "api", Hourly: "0.0336"}, "0.81"},
		{"monthly", status.RateInput{Source: "catalog", Monthly: "30"}, "1.00"},
		{"hourly wins when both are set", status.RateInput{Source: "api", Hourly: "1", Monthly: "30"}, "24.00"},
		{"zero rate", status.RateInput{Source: "manual", Hourly: "0"}, "0.00"},
		{"half-up rounding", status.RateInput{Source: "manual", Monthly: "3.75"}, "0.13"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := status.CostPerDay("machines/web-1.yaml", tc.in); got.PerDay != tc.want {
				t.Errorf("CostPerDay = %q, want %q", got.PerDay, tc.want)
			}
		})
	}
}

// TestNoDerivedFieldIsStored reads the shipped card schema and asserts the
// derived figures have no typed counterpart in declared or observed, so a
// status run cannot persist one.
func TestNoDerivedFieldIsStored(t *testing.T) {
	data, err := schema.Bytes(schema.MachineFile)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Declared struct {
			Properties struct {
				PropertyNames struct {
					Enum []string `json:"enum"`
				} `json:"propertyNames"`
			} `json:"properties"`
		} `json:"declared"`
		Observed struct {
			Properties struct {
				PropertyNames struct {
					Enum []string `json:"enum"`
				} `json:"propertyNames"`
			} `json:"properties"`
		} `json:"observed"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	sections := []struct {
		name string
		enum []string
	}{
		{"declared", doc.Declared.Properties.PropertyNames.Enum},
		{"observed", doc.Observed.Properties.PropertyNames.Enum},
	}
	derivedFields := []string{"cost_per_day", "stale", "mismatch"}
	for _, section := range sections {
		for _, derived := range derivedFields {
			for _, present := range section.enum {
				if present == derived {
					t.Errorf("%s schema carries derived field %q", section.name, derived)
				}
			}
		}
	}
}

// assertFinding checks the locating members every refusal carries. It is
// shared by the table tests so no test can accidentally compare a finding
// without checking where it points.
func assertFinding(t *testing.T, code, card, field string, finding model.Finding) {
	t.Helper()
	if finding.Code != code {
		t.Errorf("code = %q, want %q", finding.Code, code)
	}
	if card != "" && finding.Card != card {
		t.Errorf("Card = %q, want %q", finding.Card, card)
	}
	if field != "" && finding.Field != field {
		t.Errorf("Field = %q, want %q", finding.Field, field)
	}
	if finding.Message == "" || finding.Fix == "" {
		t.Errorf("Message/Fix must both be set: %+v", finding)
	}
}

// TestVolumeIsInPerDayWhenPriced is R43.2 at the derived-value boundary. The
// union of the instance and the disk is priced exactly:
//
//	instance  0.05/h  x 24h          = 1.20   /day
//	volume    100 GB x 0.05/GB-month / 30 days = 0.1666…/day
//	total                             = 1.3666… -> 1.37 (half-up to cents)
//
// An undeclared volume type and an unpriced one both leave the total "?":
// the disk is never assumed to be gp3, and an instance-only figure would
// understate the machine instead of showing that its price is unknown.
func TestVolumeIsInPerDayWhenPriced(t *testing.T) {
	const card = "machines/web-1.yaml"
	base := status.RateInput{Source: "manual", Hourly: "0.05"}
	cases := []struct {
		name  string
		in    status.RateInput
		want  string
		code  string
		field string
	}{
		{name: "no disk declared keeps the v1.4.0 figure", in: base, want: "1.20"},
		{
			name: "priced volume is added",
			in:   status.RateInput{Source: "manual", Hourly: "0.05", StorageGB: 100, VolumeType: "gp3", VolumePerGBMonth: "0.05"},
			want: "1.37",
		},
		{
			name: "unpriced volume type is unknown, not the instance figure",
			in:   status.RateInput{Source: "manual", Hourly: "0.05", StorageGB: 100, VolumeType: "gp3"},
			want: status.Unknown,
		},
		{
			name: "undeclared volume type is never assumed",
			in:   status.RateInput{Source: "manual", Hourly: "0.05", StorageGB: 100, VolumePerGBMonth: "0.05"},
			want: status.Unknown,
		},
		{
			name:  "a supplied price that is not a number is refused",
			in:    status.RateInput{Source: "manual", Hourly: "0.05", StorageGB: 100, VolumeType: "gp3", VolumePerGBMonth: "cheap"},
			want:  status.Unknown,
			code:  status.VolumeRateCode,
			field: "volume_price_per_gb_month",
		},
		{
			name: "a disk with no instance rate stays unknown",
			in:   status.RateInput{Source: "manual", StorageGB: 100, VolumeType: "gp3", VolumePerGBMonth: "0.05"},
			want: status.Unknown,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := status.CostPerDay(card, tc.in)
			if got.PerDay != tc.want {
				t.Fatalf("PerDay = %q, want %q", got.PerDay, tc.want)
			}
			if tc.code == "" {
				if got.Finding != (model.Finding{}) {
					t.Errorf("finding = %+v, want zero", got.Finding)
				}
				return
			}
			assertFinding(t, tc.code, card, tc.field, got.Finding)
		})
	}
}
