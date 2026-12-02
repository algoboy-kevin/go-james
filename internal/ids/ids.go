// Package ids allocates the next-free id for one machine card
// (ARCHITECTURE A10).
//
// It is pure: existing card filenames in, a planned card out. It performs no
// file, network, clock or stdout I/O and holds no package-level mutable
// state. The caller supplies the store path, the adapter and the title; the
// caller renders and writes the card.
//
// D8 (machine ID scheme and filenames) is still open. This package implements
// the proposed `<provider>-<account>-<id>` shape with the two slots the verb
// can actually fill: the adapter (provider) and the title slug. The account
// slot is deliberately absent: neither `new` nor the root command reads an
// account (README's global flags are not registered in cmd/james/root.go), so
// inventing a profile name would put an untrusted value in the id.
package ids

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// MachinesDir is the store-relative directory holding machine cards.
const MachinesDir = "machines"

// FileSuffix is the card file extension. One card per file (PRD §6 rule 1,
// A4); the id is the file stem, which internal/validate requires.
const FileSuffix = ".yaml"

// MaxSlug is the longest slug in characters, cut on a word boundary. It
// mirrors the go-david reference emitter's rule that A10 copies
// (`docs/ARCHITECTURE.md` A10).
const MaxSlug = 48

// Options is the part of one card plan that ids owns.
type Options struct {
	// Adapter is the known adapter name; it prefixes the id.
	Adapter string
	// Title is the human title; its slug is part of the id.
	Title string
	// Store is the absolute store directory that contains machines/.
	Store string
}

// Result is one planned card. No file has been written.
type Result struct {
	// ID is the immutable id, e.g. "aws-prod-web-2".
	ID string
	// Slug is the title's slug: lower-case, non-alphanumerics to '-', ends trimmed.
	Slug string
	// Adapter is the adapter the id belongs to.
	Adapter string
	// Filename is the card file name, e.g. "aws-prod-web-2.yaml".
	Filename string
	// Path is the absolute target, e.g. .../machines/aws-prod-web-2.yaml.
	Path string
}

// Error is a refusal from Plan. Code is a stable identifier and is the finding
// code the verb prints; Message is for humans.
type Error struct {
	Code    string
	Message string
}

// Error implements error.
func (e *Error) Error() string { return e.Message }

// Plan returns the next free id and the path for one card.
//
// existing holds every card filename currently in the store's machines
// directory. The next id is the largest numeric suffix in those filenames
// plus one, so a retired id is never reused and no central counter exists.
//
// A refusal writes nothing: Plan only returns values.
func Plan(existing []string, opts Options) (Result, error) {
	store, err := cleanStore(opts.Store)
	if err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(opts.Adapter) == "" {
		return Result{}, &Error{
			Code:    "missing_adapter",
			Message: "new needs an adapter name",
		}
	}
	if strings.TrimSpace(opts.Title) == "" {
		return Result{}, &Error{
			Code:    "empty_title",
			Message: "new needs a non-empty title",
		}
	}

	adapter := strings.TrimSpace(opts.Adapter)
	slug := Slugify(strings.TrimSpace(opts.Title))
	id := adapter + "-" + slug + "-" + strconv.Itoa(NextID(existing))
	filename := id + FileSuffix
	path, err := Target(store, filepath.Join(MachinesDir, filename))
	if err != nil {
		return Result{}, err
	}
	return Result{ID: id, Slug: slug, Adapter: adapter, Filename: filename, Path: path}, nil
}

// NextID returns the next unused integer id for the given card filenames.
//
// The id of a card is the largest numeric suffix in any filename plus one, so
// `aws-a-1.yaml` and `digitalocean-b-5.yaml` both reserve their numbers and
// the next card is `...-6`. A name without a numeric suffix reserves nothing;
// an exact target path is still refused by the writer.
func NextID(existing []string) int {
	max := 0
	for _, name := range existing {
		stem := strings.TrimSuffix(filepath.Base(filepath.FromSlash(name)), filepath.Ext(name))
		if n, ok := trailingID(stem); ok && n > max {
			max = n
		}
	}
	return max + 1
}

// trailingID returns the positive integer id at the end of a card stem, or
// false when the stem has none.
func trailingID(stem string) (int, bool) {
	if i := strings.LastIndexByte(stem, '-'); i >= 0 && i+1 < len(stem) {
		if n, err := strconv.Atoi(stem[i+1:]); err == nil && n > 0 {
			return n, true
		}
	}
	if n, err := strconv.Atoi(stem); err == nil && n > 0 {
		return n, true
	}
	return 0, false
}

// Slugify lower-cases a title and turns every run of non-ASCII alphanumerics
// into one '-', trimming the ends. It returns "untitled" when the result is
// empty, so a title of punctuation alone still yields a usable id.
//
// Only ASCII letters and digits survive: the id must match the card schema's
// ID pattern, and a non-ASCII letter would break it.
func Slugify(title string) string {
	var b strings.Builder
	prevSep := true
	for _, r := range strings.ToLower(title) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			prevSep = false
		case !prevSep:
			b.WriteByte('-')
			prevSep = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		return "untitled"
	}
	if len(slug) > MaxSlug {
		cut := slug[:MaxSlug]
		// A cut that lands just before a separator is already on a word
		// boundary; otherwise back up to the last separator. A single long
		// word with no separator keeps the hard cap rather than dropping to
		// an empty slug.
		if next := slug[MaxSlug]; next != '-' {
			if i := strings.LastIndexByte(cut, '-'); i > 0 {
				cut = cut[:i]
			}
		}
		slug = strings.Trim(cut, "-")
	}
	return slug
}

// Target resolves a store-relative card path under root and refuses one that
// would leave the store.
//
// It is pure: it resolves strings, not the filesystem. A caller that has a
// symlink at the destination must still check it with os.Lstat (A12); this
// guard is about the name escaping the store, not about links.
func Target(root, rel string) (string, error) {
	cleanRoot := filepath.Clean(root)
	if !filepath.IsAbs(cleanRoot) {
		return "", &Error{
			Code:    "store_unusable",
			Message: fmt.Sprintf("store %q is not an absolute path", root),
		}
	}
	if rel == "" || filepath.IsAbs(filepath.FromSlash(rel)) {
		return "", &Error{
			Code:    "slug_escape",
			Message: fmt.Sprintf("target %q is not a store-relative path", rel),
		}
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", &Error{
			Code:    "slug_escape",
			Message: fmt.Sprintf("target %q escapes the store", rel),
		}
	}
	path := filepath.Join(cleanRoot, clean)
	if !strings.HasPrefix(path, cleanRoot+string(filepath.Separator)) {
		return "", &Error{
			Code:    "slug_escape",
			Message: fmt.Sprintf("target %q escapes the store", rel),
		}
	}
	return path, nil
}

// cleanStore validates the store root before any path is built from it.
func cleanStore(root string) (string, error) {
	clean := filepath.Clean(root)
	if clean == "." || clean == string(filepath.Separator) {
		return "", &Error{
			Code:    "store_unusable",
			Message: fmt.Sprintf("store %q names no card directory", root),
		}
	}
	if !filepath.IsAbs(clean) {
		return "", &Error{
			Code:    "store_unusable",
			Message: fmt.Sprintf("store %q is not an absolute path", root),
		}
	}
	return clean, nil
}
