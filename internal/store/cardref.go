// Card references for the write verbs (R49, S14 §2). A reference is a
// store-relative name - `machines/<id>.yaml` or a bare `<id>.yaml` - never a
// host path. This file is pure string work: it computes the absolute path a
// reference names and refuses one that leaves `machines/`; whether a card
// exists at that path is the caller's check, so no byte is read or written
// here.
package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/algoboy-kevin/go-james/internal/ids"
)

// Reference refusals. They are sentinels so a command can map each onto one
// stable code and one message without matching on text.
var (
	// ErrRefEmpty is a blank reference: it names no card.
	ErrRefEmpty = errors.New("card reference is empty")
	// ErrRefAbsolute is a host path: a reference is never absolute, so the
	// verb cannot be pointed at a file outside the store.
	ErrRefAbsolute = errors.New("card reference is an absolute path")
	// ErrRefEscapes is a reference whose path leaves `machines/` - a `..`
	// segment, or anything that cleans to the store root or above it.
	ErrRefEscapes = errors.New("card reference escapes the store's machines directory")
	// ErrRefNotCard is a reference that names a directory rather than a card
	// file. The read verbs list only files directly in `machines/`, so a
	// nested name could never resolve there either.
	ErrRefNotCard = errors.New("card reference does not name a card file")
)

// CheckRef refuses the reference shapes a write verb may never follow, before
// any I/O: an empty name, an absolute path, or a `..` segment. It is the
// shape half of CardPath, exported for a verb that also accepts the read
// verbs' looser spellings (a bare file name, a stem or an id) and only needs
// to prove the reference cannot leave the store.
func CheckRef(ref string) error {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return ErrRefEmpty
	}
	if strings.ContainsRune(trimmed, 0) {
		return fmt.Errorf("%w: %q", ErrRefEscapes, trimmed)
	}
	// Absolute forms are refused before Clean can fold them: a reference is a
	// name inside the store, so a leading slash (or a Windows volume) is never
	// a spelling this verb accepts. Both separators are checked so the rule
	// does not depend on the build's OS.
	if filepath.IsAbs(trimmed) || filepath.VolumeName(trimmed) != "" ||
		strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, `\`) {
		return fmt.Errorf("%w: %q", ErrRefAbsolute, trimmed)
	}
	for _, segment := range strings.Split(filepath.ToSlash(trimmed), "/") {
		if segment == ".." {
			return fmt.Errorf("%w: %q", ErrRefEscapes, trimmed)
		}
	}
	return nil
}

// CardPath resolves a user-typed card reference against root and returns the
// absolute path of the card file it names inside <root>/machines.
//
// It refuses, before any I/O, an absolute path and any `..` segment, then
// proves the cleaned result still sits directly in <root>/machines. A caller
// therefore cannot widen what a write verb may touch by naming a path: the one
// directory a reference can reach is the store's own card directory.
func CardPath(root, ref string) (string, error) {
	if err := CheckRef(ref); err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(ref)
	machines := filepath.Join(root, ids.MachinesDir)

	slashed := filepath.ToSlash(trimmed)
	name := slashed
	if !strings.Contains(name, "/") {
		name = ids.MachinesDir + "/" + name
	}
	path := filepath.Join(root, filepath.FromSlash(name))

	rel, err := filepath.Rel(machines, path)
	if err != nil || filepath.IsAbs(rel) || rel == ".." ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %q", ErrRefEscapes, trimmed)
	}
	if rel == "." || strings.Contains(rel, string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %q", ErrRefNotCard, trimmed)
	}
	// A card is a YAML file (the read verbs decode only .yaml/.yml), so a
	// reference to any other name cannot be the card the caller meant.
	switch strings.ToLower(filepath.Ext(rel)) {
	case ".yaml", ".yml":
	default:
		return "", fmt.Errorf("%w: %q", ErrRefNotCard, trimmed)
	}
	return path, nil
}
