package model

import "strings"

// Slug renders a human machine name in the one filename-safe form the store
// uses (PRD §19 D8, ruled by the owner 2026-12-02): lower-case ASCII letters
// and digits survive, every run of any other character collapses to one '-',
// and both ends are trimmed. Two names that differ only in case, spacing or
// punctuation therefore slugify to the same value, which is what lets `adopt`
// refuse a collision instead of suffixing a second card.
//
// It deliberately has no fallback. `ids.Slugify` returns "untitled" for an
// empty result because `new` must always allocate an id; a card name is
// human-chosen, so an empty slug is returned as "" and the caller refuses.
// An id-derived name invented here would be a name nobody chose (D8).
func Slug(name string) string {
	var b strings.Builder
	separator := true // true keeps a leading separator out of the result
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			separator = false
		case !separator:
			b.WriteByte('-')
			separator = true
		}
	}
	return strings.Trim(b.String(), "-")
}
