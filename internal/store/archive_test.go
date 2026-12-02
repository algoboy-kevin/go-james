package store_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/algoboy-kevin/go-james/internal/store"
)

// sampleEntries is a two-file store slice in deliberately unsorted order: the
// builder, not the caller, owns the order inside the archive.
func sampleEntries() []store.ArchiveEntry {
	return []store.ArchiveEntry{
		{Name: "machines/b-web.yaml", Data: []byte("id: b\nname: web\n")},
		{Name: "config.yaml", Data: []byte("schema_version: 1\n")},
	}
}

// readArchive decodes one archive and returns its headers in archive order
// with their bodies keyed by name.
func readArchive(t *testing.T, data []byte) ([]*tar.Header, map[string][]byte) {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	var headers []*tar.Header
	bodies := map[string][]byte{}
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar next: %v", err)
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("tar read %s: %v", header.Name, err)
		}
		// tar.Reader reuses one Header for every entry: copy it before the
		// next call overwrites the fields.
		copied := *header
		headers = append(headers, &copied)
		bodies[header.Name] = body
	}
	return headers, bodies
}

// TestWriteArchiveIsDeterministic is R17.2's core: the same store exports to
// the same bytes twice, whatever order the caller collected the entries in.
func TestWriteArchiveIsDeterministic(t *testing.T) {
	var first, second bytes.Buffer
	if err := store.WriteArchive(&first, sampleEntries()); err != nil {
		t.Fatalf("first write: %v", err)
	}
	reversed := []store.ArchiveEntry{sampleEntries()[1], sampleEntries()[0]}
	if err := store.WriteArchive(&second, reversed); err != nil {
		t.Fatalf("second write: %v", err)
	}
	if !bytes.Equal(first.Bytes(), second.Bytes()) {
		t.Fatalf("two archives over the same entries differ: %d vs %d bytes", first.Len(), second.Len())
	}
	headers, bodies := readArchive(t, first.Bytes())
	if len(headers) != 2 {
		t.Fatalf("archive has %d entries, want 2", len(headers))
	}
	if headers[0].Name != "config.yaml" || headers[1].Name != "machines/b-web.yaml" {
		t.Fatalf("entry order = %q, %q; want sorted", headers[0].Name, headers[1].Name)
	}
	if string(bodies["machines/b-web.yaml"]) != "id: b\nname: web\n" {
		t.Fatalf("body altered in transit: %q", bodies["machines/b-web.yaml"])
	}
}

// TestWriteArchiveHeadersAreFixed pins every header field that could carry a
// machine or a clock into the archive.
func TestWriteArchiveHeadersAreFixed(t *testing.T) {
	var buf bytes.Buffer
	if err := store.WriteArchive(&buf, sampleEntries()); err != nil {
		t.Fatalf("write: %v", err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer zr.Close()
	if !zr.ModTime.IsZero() {
		t.Errorf("gzip header time = %v, want zero", zr.ModTime)
	}
	if zr.OS != 255 {
		t.Errorf("gzip header OS = %d, want 255 (unknown)", zr.OS)
	}
	if zr.Name != "" || zr.Comment != "" {
		t.Errorf("gzip header carries a name/comment: %q %q", zr.Name, zr.Comment)
	}

	headers, _ := readArchive(t, buf.Bytes())
	for _, header := range headers {
		if !header.ModTime.Equal(time.Unix(0, 0)) {
			t.Errorf("%s modtime = %v, want the Unix epoch", header.Name, header.ModTime)
		}
		if header.Uid != 0 || header.Gid != 0 || header.Uname != "" || header.Gname != "" {
			t.Errorf("%s ownership = %d/%d %q/%q, want 0/0 with empty names",
				header.Name, header.Uid, header.Gid, header.Uname, header.Gname)
		}
		if header.Mode != 0o644 || header.Typeflag != tar.TypeReg {
			t.Errorf("%s mode/type = %o/%d, want 644/regular", header.Name, header.Mode, header.Typeflag)
		}
	}
}

// TestValidateArchiveName is the portability guard: nothing absolute, nothing
// that could escape the extraction directory.
func TestValidateArchiveName(t *testing.T) {
	good := []string{"config.yaml", "machines/a-b.yaml", "schema/machine.schema.json"}
	for _, name := range good {
		if err := store.ValidateArchiveName(name); err != nil {
			t.Errorf("ValidateArchiveName(%q) = %v, want nil", name, err)
		}
	}
	bad := []string{
		"", ".", "..", "../escape.yaml", "machines/../../escape.yaml",
		"/etc/passwd", "a//b", "./config.yaml", "machines\\win.yaml",
	}
	for _, name := range bad {
		if err := store.ValidateArchiveName(name); err == nil {
			t.Errorf("ValidateArchiveName(%q) = nil, want an error", name)
		}
	}
}

// TestWriteArchiveRefusesBadEntries proves the builder cannot be talked into
// an unsafe or ambiguous archive by its caller.
func TestWriteArchiveRefusesBadEntries(t *testing.T) {
	cases := map[string][]store.ArchiveEntry{
		"absolute":  {{Name: "/etc/passwd", Data: []byte("x")}},
		"escaping":  {{Name: "../escape.yaml", Data: []byte("x")}},
		"duplicate": {{Name: "config.yaml"}, {Name: "config.yaml"}},
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			err := store.WriteArchive(&buf, entries)
			if err == nil {
				t.Fatalf("WriteArchive accepted %v", entries)
			}
			if name == "duplicate" && !strings.Contains(err.Error(), "twice") {
				t.Errorf("duplicate error = %v, want it to name the duplicate", err)
			}
		})
	}
}
