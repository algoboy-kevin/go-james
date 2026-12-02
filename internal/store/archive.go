// This file holds the export archive builder (R17, ARCHITECTURE A14). It is
// pure: bytes in, bytes out. Walking the store, path safety and the decision
// to write a file belong to internal/cmd/export.go.
package store

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
	"time"
)

// archiveModTime is the fixed timestamp every tar entry carries. A backup that
// embeds the wall clock cannot be compared between two runs, so export writes
// the Unix epoch instead: the archive says what the store holds, never when it
// was copied.
var archiveModTime = time.Unix(0, 0).UTC()

// archiveCompression is pinned rather than left to gzip's default, so a Go
// toolchain change cannot silently change the bytes of the same store.
const archiveCompression = gzip.BestCompression

// ArchiveEntry is one regular file in an export archive. Name is a
// store-relative, slash-separated path ("machines/abc-web.yaml"); Data is the
// file's exact bytes, unaltered.
type ArchiveEntry struct {
	Name string
	Data []byte
}

// ValidateArchiveName enforces the portable-name rule: an entry is a relative,
// slash-separated, already-clean path with no "..", no leading "/" and no
// backslash. A store path that fails it would make the archive machine-
// specific or allow an extraction to write outside its target directory.
func ValidateArchiveName(name string) error {
	switch {
	case name == "":
		return errors.New("archive entry name is empty")
	case name == ".":
		return errors.New("archive entry name is the archive root")
	case strings.HasPrefix(name, "/"):
		return fmt.Errorf("archive entry %q is absolute", name)
	case strings.Contains(name, "\\"):
		return fmt.Errorf("archive entry %q contains a backslash", name)
	case path.Clean(name) != name:
		return fmt.Errorf("archive entry %q is not a clean relative path", name)
	case name == ".." || strings.HasPrefix(name, "../"):
		return fmt.Errorf("archive entry %q escapes the archive root", name)
	}
	return nil
}

// WriteArchive writes every entry to w as one deterministic gzip-compressed
// tar stream and returns an error for an unsafe name, a duplicate name or a
// failed write.
//
// Determinism is the whole point (R17.2): entries are sorted by name, tar
// headers carry a zero modtime with uid/gid 0 and empty owner names, and the
// gzip header carries no name, comment or time. Two calls with the same
// entries therefore produce byte-identical output regardless of input order,
// the machine's clock or the user that ran it.
func WriteArchive(w io.Writer, entries []ArchiveEntry) error {
	sorted := make([]ArchiveEntry, len(entries))
	copy(sorted, entries)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })

	zw, err := gzip.NewWriterLevel(w, archiveCompression)
	if err != nil {
		return fmt.Errorf("start gzip stream: %w", err)
	}
	// Header fields default to empty; set them anyway so a future edit to the
	// zero value cannot leak a file name, a comment or the current time.
	zw.Name = ""
	zw.Comment = ""
	zw.ModTime = time.Time{}
	zw.OS = 255 // unknown platform: an extraction never depends on the exporter's OS

	tw := tar.NewWriter(zw)
	previous := ""
	for i, entry := range sorted {
		if err := ValidateArchiveName(entry.Name); err != nil {
			return err
		}
		if i > 0 && entry.Name == previous {
			return fmt.Errorf("archive entry %q appears twice", entry.Name)
		}
		previous = entry.Name
		header := &tar.Header{
			Typeflag: tar.TypeReg,
			Name:     entry.Name,
			Mode:     0o644,
			Size:     int64(len(entry.Data)),
			ModTime:  archiveModTime,
			Uid:      0,
			Gid:      0,
			Uname:    "",
			Gname:    "",
		}
		if err := tw.WriteHeader(header); err != nil {
			return fmt.Errorf("write archive header for %s: %w", entry.Name, err)
		}
		if _, err := tw.Write(entry.Data); err != nil {
			return fmt.Errorf("write archive body for %s: %w", entry.Name, err)
		}
	}
	if err := tw.Close(); err != nil {
		return fmt.Errorf("finish tar stream: %w", err)
	}
	if err := zw.Close(); err != nil {
		return fmt.Errorf("finish gzip stream: %w", err)
	}
	return nil
}
