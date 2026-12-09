package status_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/status"
)

// cents parses a two-place dollar figure the way formatCents prints it.
func cents(t *testing.T, figure string) int64 {
	t.Helper()
	whole, frac, ok := strings.Cut(figure, ".")
	if !ok || len(frac) != 2 {
		t.Fatalf("figure %q is not a two-place dollar amount", figure)
	}
	dollars, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		t.Fatalf("figure %q: %v", figure, err)
	}
	part, err := strconv.ParseInt(frac, 10, 64)
	if err != nil {
		t.Fatalf("figure %q: %v", figure, err)
	}
	return dollars*100 + part
}

// TestBreakdownPartsSumToTotal is R55.1 at the derivation boundary: the parts
// are the bill, and their two-place amounts add up to the rendered total on
// every shape - hourly, monthly, instance-only, instance plus disk - including
// the case where rounding the parts apart would disagree with the total.
func TestBreakdownPartsSumToTotal(t *testing.T) {
	const card = "machines/web-1.yaml"
	gp3 := "0.08"
	cases := []struct {
		name  string
		in    status.RateInput
		total string
		parts []string
	}{
		{
			name:  "hourly only",
			in:    status.RateInput{Source: "manual", Hourly: "0.0108"},
			total: "0.26",
			parts: []string{"0.26"},
		},
		{
			name:  "monthly only",
			in:    status.RateInput{Source: "manual", Monthly: "30"},
			total: "1.00",
			parts: []string{"1.00"},
		},
		{
			// S18's worked example: 0.0108/h x 24 + 10 GB x 0.096/GB-month / 30.
			name: "the spec example",
			in: status.RateInput{
				Source: "catalog", Hourly: "0.0108", InstanceType: "t4g.micro",
				StorageGB: 10, VolumeType: "gp3", VolumePerGBMonth: "0.096",
			},
			total: "0.29",
			parts: []string{"0.26", "0.03"},
		},
		{
			name: "hourly plus a seeded disk",
			in: status.RateInput{
				Source: "manual", Hourly: "0.0108", InstanceType: "t4g.micro",
				StorageGB: 10, VolumeType: "gp3", VolumePerGBMonth: gp3,
			},
			total: "0.29",
			parts: []string{"0.26", "0.03"},
		},
		{
			name: "monthly plus a disk",
			in: status.RateInput{
				Source: "manual", Monthly: "9",
				StorageGB: 10, VolumeType: "gp3", VolumePerGBMonth: gp3,
			},
			total: "0.33",
			parts: []string{"0.30", "0.03"},
		},
		{
			// Two parts of 0.004/day: rounded apart they are 0.00 + 0.00,
			// while the total rounds to 0.01. The allocation must give one part
			// the cent so the printed lines still sum to the printed total.
			name: "two sub-cent parts whose sum rounds up",
			in: status.RateInput{
				Source: "manual", Monthly: "0.12",
				StorageGB: 1, VolumeType: "gp3", VolumePerGBMonth: "0.12",
			},
			total: "0.01",
			parts: []string{"0.01", "0.00"},
		},
		{
			name:  "zero rate",
			in:    status.RateInput{Source: "manual", Hourly: "0"},
			total: "0.00",
			parts: []string{"0.00"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := status.CostBreakdown(card, tc.in)
			if got.Total != tc.total {
				t.Fatalf("Total = %q, want %q", got.Total, tc.total)
			}
			if len(got.Parts) != len(tc.parts) {
				t.Fatalf("Parts = %d, want %d: %+v", len(got.Parts), len(tc.parts), got.Parts)
			}
			var sum int64
			for i, want := range tc.parts {
				if got.Parts[i].Amount != want {
					t.Errorf("part %d (%s) amount = %q, want %q", i, got.Parts[i].Kind, got.Parts[i].Amount, want)
				}
				sum += cents(t, got.Parts[i].Amount)
			}
			if want := cents(t, got.Total); sum != want {
				t.Errorf("sum(parts) = %d cents, total = %d cents: the breakdown does not add up", sum, want)
			}
			if unaccounted, ok := got.Unaccounted(); !ok || unaccounted != "none" {
				t.Errorf("Unaccounted() = %q/%v, want none/true", unaccounted, ok)
			}
		})
	}
}

// TestBreakdownMonthlyUsesTheThirtyDayMonth is S18's open decision: the
// convenience figure is the exact day total on the same 30-day month the
// formula uses, never a second convention (0.2912 x 30 = 8.736 -> 8.74).
func TestBreakdownMonthlyUsesTheThirtyDayMonth(t *testing.T) {
	got := status.CostBreakdown("machines/web-1.yaml", status.RateInput{
		Source: "catalog", Hourly: "0.0108", InstanceType: "t4g.micro",
		StorageGB: 10, VolumeType: "gp3", VolumePerGBMonth: "0.096",
	})
	if got.Total != "0.29" {
		t.Fatalf("Total = %q, want 0.29", got.Total)
	}
	if got.Monthly != "8.74" {
		t.Fatalf("Monthly = %q, want 8.74 (0.2912 x 30)", got.Monthly)
	}
}

// TestBreakdownNamesEveryMissingInput is R55.2/R55.4 at the derivation
// boundary: an unknown total names the input that is absent, and a card that
// names no rate is unpriced without a refusal (the command exits 0).
func TestBreakdownNamesEveryMissingInput(t *testing.T) {
	const card = "machines/web-1.yaml"
	cases := []struct {
		name    string
		in      status.RateInput
		total   string
		missing []string
		code    string
	}{
		{
			name:    "no cost inputs at all",
			in:      status.RateInput{Source: "manual"},
			total:   status.Unknown,
			missing: []string{"hourly_rate", "monthly_rate"},
		},
		{
			name:    "catalog source with no rate and no size",
			in:      status.RateInput{Source: "catalog"},
			total:   status.Unknown,
			missing: []string{"hourly_rate", "monthly_rate", "size"},
		},
		{
			name:    "a declared disk with no type",
			in:      status.RateInput{Source: "manual", Hourly: "1", StorageGB: 10},
			total:   status.Unknown,
			missing: []string{"volume_type"},
		},
		{
			name:    "a disk whose region carries no price",
			in:      status.RateInput{Source: "manual", Hourly: "1", StorageGB: 10, VolumeType: "gp3"},
			total:   status.Unknown,
			missing: []string{"volume_price_per_gb_month"},
		},
		{
			name:    "a declared type with no size",
			in:      status.RateInput{Source: "manual", Hourly: "1", VolumeType: "gp3"},
			total:   "24.00",
			missing: []string{"storage_gb"},
		},
		{
			name:    "no named rate source",
			in:      status.RateInput{Hourly: "1"},
			total:   status.Unknown,
			missing: []string{"rate_source"},
			code:    status.RateSourceCode,
		},
		{
			name:    "a rate that is not a number",
			in:      status.RateInput{Source: "manual", Hourly: "about a dollar"},
			total:   status.Unknown,
			missing: []string{"hourly_rate"},
			code:    status.RateInvalidCode,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := status.CostBreakdown(card, tc.in)
			if got.Total != tc.total {
				t.Errorf("Total = %q, want %q", got.Total, tc.total)
			}
			if strings.Join(got.Missing, ",") != strings.Join(tc.missing, ",") {
				t.Errorf("Missing = %v, want %v", got.Missing, tc.missing)
			}
			if got.Finding.Code != tc.code {
				t.Errorf("finding code = %q, want %q", got.Finding.Code, tc.code)
			}
		})
	}
}

// TestBreakdownAgreesWithCostPerDay keeps the two renderings on one
// derivation: CostPerDay's figure, findings and provenance are exactly the
// breakdown's, so `list` and `show --why` cannot answer differently.
func TestBreakdownAgreesWithCostPerDay(t *testing.T) {
	cases := []status.RateInput{
		{Source: "manual", Hourly: "0.0108"},
		{Source: "manual", Monthly: "9"},
		{Source: "catalog", Hourly: "0.0108", InstanceType: "t4g.micro", StorageGB: 10, VolumeType: "gp3", VolumePerGBMonth: "0.08"},
		{Source: "manual", Hourly: "1", StorageGB: 10},
		{Source: "manual"},
		{Source: "bogus", Hourly: "1"},
	}
	for _, in := range cases {
		cost := status.CostPerDay("machines/web-1.yaml", in)
		got := status.CostBreakdown("machines/web-1.yaml", in)
		if cost.PerDay != got.Total {
			t.Errorf("CostPerDay = %q, Breakdown.Total = %q", cost.PerDay, got.Total)
		}
		if cost.Finding.Code != got.Finding.Code {
			t.Errorf("finding = %q vs %q", cost.Finding.Code, got.Finding.Code)
		}
		if len(cost.Sources) != len(got.Sources) {
			t.Errorf("sources = %v vs %v", cost.Sources, got.Sources)
		}
		for component, want := range cost.Sources {
			if got.Sources[component] != want {
				t.Errorf("source %s = %q, want %q", component, got.Sources[component], want)
			}
		}
	}
}

// TestBreakdownSourcesStayInTheEnum is R55's vocabulary rule: every part's
// source is one of R50's four words, or empty for an unpriced/unattributed
// part - never a fifth spelling.
func TestBreakdownSourcesStayInTheEnum(t *testing.T) {
	got := status.CostBreakdown("machines/web-1.yaml", status.RateInput{
		Source: "manual", Hourly: "0.0108", InstanceType: "t4g.micro",
		StorageGB: 10, VolumeType: "gp3", VolumePerGBMonth: "0.08",
	})
	if len(got.Parts) != 2 {
		t.Fatalf("parts = %d, want instance and storage", len(got.Parts))
	}
	if got.Parts[0].Source != status.PriceSourceManual {
		t.Errorf("instance source = %q, want manual", got.Parts[0].Source)
	}
	for _, part := range got.Parts {
		if !status.IsClosedPriceSource(part.Source) {
			t.Errorf("part %s source %q is outside the closed enum", part.Kind, part.Source)
		}
	}
}
