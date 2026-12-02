package model_test

import (
	"testing"

	"github.com/algoboy-kevin/go-james/internal/model"
)

// TestSlug pins the D8 slug rule: lower-case, non-alphanumeric runs collapse
// to one '-', ends trimmed, no invented fallback. Each row names the rule it
// would break, so dropping the collapse, the trim or the empty result fails
// here rather than in a card filename.
func TestSlug(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"already a slug", "gms-storage1-fit", "gms-storage1-fit"},
		{"upper case lowered", "GMS-Storage1", "gms-storage1"},
		{"spaces collapse to one separator", "prod  web   box", "prod-web-box"},
		{"mixed punctuation collapses", "web_1 / prod", "web-1-prod"},
		{"leading separators trimmed", "  --web-1", "web-1"},
		{"trailing separators trimmed", "web-1--  ", "web-1"},
		{"dots and colons split", "db:01.prod", "db-01-prod"},
		{"digits only survive", "2026", "2026"},
		{"non-ASCII has no survivors", "东京 box", "box"},
		{"punctuation only is empty", "  ---  ", ""},
		{"empty is empty", "", ""},
		{"id shape stays an id shape", "i-0123456789abcdef0", "i-0123456789abcdef0"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := model.Slug(tc.in); got != tc.want {
				t.Errorf("Slug(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestSlugHasNoUntitledFallback proves the D8 difference from ids.Slugify: an
// empty slug is reported as empty so the caller refuses, never as a name the
// owner did not choose.
func TestSlugHasNoUntitledFallback(t *testing.T) {
	if got := model.Slug("--"); got != "" {
		t.Fatalf("Slug(--) = %q; want the empty string, not a fallback name", got)
	}
}
