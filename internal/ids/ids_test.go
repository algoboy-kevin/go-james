package ids

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// TestSlugify covers the rule A10 states: lower-case, non-alphanumerics to
// one '-', ends trimmed, "untitled" when empty, cut on a word boundary.
func TestSlugify(t *testing.T) {
	longCut := strings.Repeat("abcdef ", 10) // 60 runes, seven words at the 48-rune cut
	longNoDash := strings.Repeat("x", 60)
	cases := []struct {
		name  string
		title string
		want  string
	}{
		{name: "empty", title: "", want: "untitled"},
		{name: "spaces", title: "   ", want: "untitled"},
		{name: "punctuation only", title: "!!!", want: "untitled"},
		{name: "one word", title: "prod", want: "prod"},
		{name: "two words", title: "prod web", want: "prod-web"},
		{name: "case and runs", title: "  Prod   Web!! ", want: "prod-web"},
		{name: "hyphens collapse", title: "web--server", want: "web-server"},
		{name: "underscores and slashes", title: "web___server/web", want: "web-server-web"},
		{name: "keeps digits", title: "3d-printer", want: "3d-printer"},
		{name: "tabs and newlines", title: "Prod\tWeb\n", want: "prod-web"},
		{name: "non-ascii becomes a separator", title: "café", want: "caf"},
		{name: "cut at a word boundary", title: longCut, want: strings.Repeat("abcdef-", 6) + "abcdef"},
		{name: "cut with no dash keeps the hard cap", title: longNoDash, want: strings.Repeat("x", MaxSlug)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Slugify(tc.title); got != tc.want {
				t.Fatalf("Slugify(%q) = %q, want %q", tc.title, got, tc.want)
			}
		})
	}
}

// TestNextID checks that the largest numeric suffix in any existing card
// reserves its number, across adapters and file layouts, and that no central
// counter exists.
func TestNextID(t *testing.T) {
	cases := []struct {
		name     string
		existing []string
		want     int
	}{
		{name: "empty store", existing: nil, want: 1},
		{name: "one card", existing: []string{"aws-a-1.yaml"}, want: 2},
		{name: "next after two", existing: []string{"aws-a-1.yaml", "aws-a-02.yaml"}, want: 3},
		{name: "reserves across adapters", existing: []string{"aws-a-1.yaml", "digitalocean-b-5.yaml"}, want: 6},
		{name: "bare numeric name", existing: []string{"123.yaml"}, want: 124},
		{name: "no numeric suffix", existing: []string{"my-machine.yaml"}, want: 1},
		{name: "zero is not an id", existing: []string{"aws-a-0.yaml"}, want: 1},
		{name: "overflow is ignored", existing: []string{"aws-a-99999999999999999999.yaml"}, want: 1},
		{name: "duplicate names", existing: []string{"aws-a-1.yaml", "aws-a-1.yaml"}, want: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NextID(tc.existing); got != tc.want {
				t.Fatalf("NextID(%v) = %d, want %d", tc.existing, got, tc.want)
			}
		})
	}
}

// TestTargetRefusesEscapingPaths pins the store boundary: a name with '..',
// a separator or a leading slash must be refused, not silently joined.
func TestTargetRefusesEscapingPaths(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		name    string
		rel     string
		want    string
		wantErr bool
	}{
		{name: "plain", rel: "machines/a.yaml", want: filepath.Join(root, "machines", "a.yaml")},
		{name: "dot segment", rel: "machines/./a.yaml", want: filepath.Join(root, "machines", "a.yaml")},
		{name: "parent", rel: "../evil.yaml", wantErr: true},
		{name: "parent inside machines", rel: "machines/../../evil.yaml", wantErr: true},
		{name: "absolute", rel: "/etc/passwd", wantErr: true},
		{name: "empty", rel: "", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Target(root, tc.rel)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Target(%q, %q) = %q, want a refusal", root, tc.rel, got)
				}
				var planErr *Error
				if !errors.As(err, &planErr) {
					t.Fatalf("Target(%q, %q) error %v, want *ids.Error", root, tc.rel, err)
				}
				if planErr.Code != "slug_escape" && planErr.Code != "store_unusable" {
					t.Fatalf("Target(%q, %q) code = %q, want slug_escape/store_unusable", root, tc.rel, planErr.Code)
				}
				return
			}
			if err != nil {
				t.Fatalf("Target(%q, %q): %v", root, tc.rel, err)
			}
			if got != tc.want {
				t.Fatalf("Target(%q, %q) = %q, want %q", root, tc.rel, got, tc.want)
			}
		})
	}
}

func TestTargetRefusesRelativeRoot(t *testing.T) {
	if got, err := Target("store", "a.yaml"); err == nil || got != "" {
		t.Fatalf("Target(relative root) = %q, %v; want an empty path and a refusal", got, err)
	}
}

// TestPlanComposesOneCard checks the shape of one plan: adapter, slug, id,
// file name and path all follow the D8 design choice, and the next number
// comes from the existing files.
func TestPlanComposesOneCard(t *testing.T) {
	store := t.TempDir()
	tests := []struct {
		name     string
		existing []string
		adapter  string
		title    string
		wantID   string
		wantSlug string
	}{
		{name: "first card", existing: nil, adapter: "aws", title: "prod web", wantID: "aws-prod-web-1", wantSlug: "prod-web"},
		{name: "next card", existing: []string{"aws-prod-web-1.yaml"}, adapter: "aws", title: "prod web", wantID: "aws-prod-web-2", wantSlug: "prod-web"},
		{name: "title casing is normalised", existing: nil, adapter: "digitalocean", title: "Prod  Web", wantID: "digitalocean-prod-web-1", wantSlug: "prod-web"},
		{name: "punctuation becomes untitled", existing: nil, adapter: "aws", title: "!!!", wantID: "aws-untitled-1", wantSlug: "untitled"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := Plan(tc.existing, Options{Adapter: tc.adapter, Title: tc.title, Store: store})
			if err != nil {
				t.Fatalf("Plan: %v", err)
			}
			if plan.ID != tc.wantID {
				t.Fatalf("ID = %q, want %q", plan.ID, tc.wantID)
			}
			if plan.Slug != tc.wantSlug {
				t.Fatalf("Slug = %q, want %q", plan.Slug, tc.wantSlug)
			}
			if plan.Adapter != tc.adapter {
				t.Fatalf("Adapter = %q, want %q", plan.Adapter, tc.adapter)
			}
			if plan.Filename != plan.ID+FileSuffix {
				t.Fatalf("Filename = %q, want %q", plan.Filename, plan.ID+FileSuffix)
			}
			if plan.Path != filepath.Join(store, MachinesDir, plan.Filename) {
				t.Fatalf("Path = %q, want %q", plan.Path, filepath.Join(store, MachinesDir, plan.Filename))
			}
		})
	}
}

// TestPlanRefusals checks the four refusals the acceptance names. A refusal
// returns no result and no error path that a caller could write from.
func TestPlanRefusals(t *testing.T) {
	store := t.TempDir()
	tests := []struct {
		name     string
		existing []string
		opts     Options
		wantCode string
	}{
		{
			name:     "empty title",
			existing: nil,
			opts:     Options{Adapter: "aws", Title: "   ", Store: store},
			wantCode: "empty_title",
		},
		{
			name:     "missing adapter",
			existing: nil,
			opts:     Options{Adapter: "  ", Title: "prod", Store: store},
			wantCode: "missing_adapter",
		},
		{
			name:     "relative store",
			existing: nil,
			opts:     Options{Adapter: "aws", Title: "prod", Store: "store"},
			wantCode: "store_unusable",
		},
		{
			name:     "slug escapes the store",
			existing: nil,
			opts:     Options{Adapter: "../../evil", Title: "prod", Store: store},
			wantCode: "slug_escape",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := Plan(tc.existing, tc.opts)
			if err == nil {
				t.Fatalf("Plan = %+v, want a refusal", plan)
			}
			var planErr *Error
			if !errors.As(err, &planErr) {
				t.Fatalf("Plan error %v, want *ids.Error", err)
			}
			if planErr.Code != tc.wantCode {
				t.Fatalf("Plan code = %q, want %q (message %q)", planErr.Code, tc.wantCode, planErr.Message)
			}
			if plan != (Result{}) {
				t.Fatalf("Plan = %+v, want the zero result on a refusal", plan)
			}
		})
	}
}
