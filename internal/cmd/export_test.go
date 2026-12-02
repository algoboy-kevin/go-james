package cmd

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// exportFixture writes a small but real store: config, schema files and two
// cards. The card shape is the one `james validate` accepts, so the export can
// be untarred and validated by hand.
func exportFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"config.yaml":                "schema_version: 1\nadapters: []\ndefaults:\n  adapter: \"\"\n  max_age: 24h\n  cost_source: catalog\n",
		"schema/machine.schema.json": "{\"type\":\"object\"}\n",
		"machines/abc-web.yaml": `---
id: abc-web
name: web
adapter: aws
declared:
  purpose: fixture
  notes: ""
  keep: false
  key_pointer: ""
  login_user: ""
  port: 0
  route: ""
  hourly_rate: "0.10"
  monthly_rate: ""
  rate_source: manual
  desired_build: ""
observed:
  state: active
  address: 203.0.113.10
  size: t3.micro
  specs: ""
  running_build: ""
  provider_id: i-0abc
change_log:
  - field: state
    verb: observe
    how: fake list instances
    at: 2026-12-01T00:00:00Z
---
# web
`,
		"machines/def-db.yaml": `---
id: def-db
name: db
adapter: digitalocean
declared:
  purpose: fixture db
  notes: ""
  keep: false
  key_pointer: ""
  login_user: ""
  port: 0
  route: ""
  hourly_rate: "0.05"
  monthly_rate: ""
  rate_source: manual
  desired_build: ""
observed:
  state: stopped
  address: 198.51.100.7
  size: s-1vcpu-1gb
  specs: ""
  running_build: ""
  provider_id: "12345678"
change_log:
  - field: state
    verb: observe
    how: fake list droplets
    at: 2026-12-01T00:00:00Z
---
# db
`,
	}
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// runExportVerb runs the real export command with injected writers.
func runExportVerb(t *testing.T, deps ExportDeps, args ...string) (string, error) {
	t.Helper()
	cmd := NewExportVerb(deps)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	return runCommand(cmd, args...)
}

// readExport decodes one export archive into name -> body, in archive order.
func readExport(t *testing.T, path string) ([]string, map[string][]byte) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("gzip %s: %v", path, err)
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	var names []string
	bodies := map[string][]byte{}
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar %s: %v", path, err)
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("tar body %s: %v", path, err)
		}
		names = append(names, header.Name)
		bodies[header.Name] = body
	}
	return names, bodies
}

// TestExportTwoRunsAreByteIdentical is R17.2's acceptance: a fixture store
// exports twice to byte-identical archives, with no clock, owner or path in
// the bytes.
func TestExportTwoRunsAreByteIdentical(t *testing.T) {
	root := exportFixture(t)
	outDir := t.TempDir()
	first, second := filepath.Join(outDir, "first.tar.gz"), filepath.Join(outDir, "second.tar.gz")

	if _, err := runExportVerb(t, ExportDeps{Root: root}, "--out", first); err != nil {
		t.Fatalf("first export: %v", err)
	}
	// tar stores whole seconds, so a clock leaking into the header would still
	// match when both runs land in the same second. Straddle a second boundary
	// so the comparison really discriminates (verified by mutating the fixed
	// modtime to time.Now: this test then fails).
	time.Sleep(1100 * time.Millisecond)
	// A different clock and working directory must not reach the bytes.
	late := func() time.Time { return time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC) }
	if _, err := runExportVerb(t, ExportDeps{
		Root: root, Now: late, WorkDir: func() (string, error) { return t.TempDir(), nil },
	}, "--out", second); err != nil {
		t.Fatalf("second export: %v", err)
	}

	a, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(second)
	if err != nil {
		t.Fatal(err)
	}
	if len(a) == 0 {
		t.Fatal("export wrote an empty archive")
	}
	if !bytes.Equal(a, b) {
		t.Fatalf("two runs over one store differ: %d vs %d bytes", len(a), len(b))
	}
}

// TestExportArchiveIsPortableAndFaithful proves the archive carries exactly
// the store's files, under relative names, with their bytes unaltered.
func TestExportArchiveIsPortableAndFaithful(t *testing.T) {
	root := exportFixture(t)
	out := filepath.Join(t.TempDir(), "store.tar.gz")
	if _, err := runExportVerb(t, ExportDeps{Root: root}, "--out", out); err != nil {
		t.Fatalf("export: %v", err)
	}
	names, bodies := readExport(t, out)

	want := []string{"config.yaml", "machines/abc-web.yaml", "machines/def-db.yaml", "schema/machine.schema.json"}
	if len(names) != len(want) {
		t.Fatalf("archive entries = %v, want %v", names, want)
	}
	if !sort.StringsAreSorted(names) {
		t.Errorf("archive entries are not sorted: %v", names)
	}
	for _, name := range names {
		if strings.HasPrefix(name, "/") || strings.HasPrefix(name, "../") || strings.Contains(name, "..") {
			t.Errorf("archive entry %q is not a portable relative path", name)
		}
	}
	for _, name := range want {
		original, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		got, ok := bodies[name]
		if !ok {
			t.Fatalf("archive is missing %s", name)
		}
		if !bytes.Equal(got, original) {
			t.Errorf("%s changed in transit: %d bytes != %d bytes", name, len(got), len(original))
		}
	}
}

// TestExportRefusesToOverwrite proves the default is no-clobber and that
// --force is the only way to replace an archive.
func TestExportRefusesToOverwrite(t *testing.T) {
	root := exportFixture(t)
	out := filepath.Join(t.TempDir(), "store.tar.gz")
	if err := os.WriteFile(out, []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := runExportVerb(t, ExportDeps{Root: root}, "--out", out)
	var refusal *refusalError
	if !errors.As(err, &refusal) || refusal.Code != "out_exists" {
		t.Fatalf("error = %v (%T), want an out_exists refusal", err, err)
	}
	if data, _ := os.ReadFile(out); string(data) != "keep me" {
		t.Fatalf("refused export rewrote the existing file: %q", data)
	}
	if _, err := runExportVerb(t, ExportDeps{Root: root}, "--out", out, "--force"); err != nil {
		t.Fatalf("export --force: %v", err)
	}
	if data, _ := os.ReadFile(out); string(data) == "keep me" {
		t.Fatal("export --force did not replace the existing file")
	}
}

// TestExportDryRunWritesNothing keeps the preview honest: no file, and the
// line says what would happen.
func TestExportDryRunWritesNothing(t *testing.T) {
	root := exportFixture(t)
	out := filepath.Join(t.TempDir(), "store.tar.gz")
	text, err := runExportVerb(t, ExportDeps{Root: root}, "--out", out, "--dry-run")
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if !strings.Contains(text, "would write 4 file(s)") {
		t.Errorf("dry-run output = %q, want it to count the files", text)
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry run wrote %s", out)
	}
}

// TestExportRefusesSymlink pins the refusal that keeps an archive inside the
// store: a symlink can point anywhere on the machine.
func TestExportRefusesSymlink(t *testing.T) {
	root := exportFixture(t)
	if err := os.Symlink("/etc/hosts", filepath.Join(root, "machines", "escape.yaml")); err != nil {
		t.Fatal(err)
	}
	_, err := runExportVerb(t, ExportDeps{Root: root}, "--out", filepath.Join(t.TempDir(), "store.tar.gz"))
	var refusal *refusalError
	if !errors.As(err, &refusal) || refusal.Code != "symlink_refused" {
		t.Fatalf("error = %v (%T), want a symlink_refused refusal", err, err)
	}
}

// TestExportDefaultNameIsTimestamped pins the ruling's default: a file named
// james-export-<UTC timestamp>.tar.gz in the working directory.
func TestExportDefaultNameIsTimestamped(t *testing.T) {
	root := exportFixture(t)
	workDir := t.TempDir()
	now := func() time.Time { return time.Date(2026, 12, 2, 10, 11, 12, 0, time.UTC) }
	if _, err := runExportVerb(t, ExportDeps{
		Root: root, Now: now, WorkDir: func() (string, error) { return workDir, nil },
	}); err != nil {
		t.Fatalf("export: %v", err)
	}
	want := filepath.Join(workDir, "james-export-20261202T101112Z.tar.gz")
	if info, err := os.Stat(want); err != nil || info.IsDir() {
		t.Fatalf("default archive %s missing: %v", want, err)
	}
}

// TestExportCannotRunWithoutStore is the missing-store precondition: exit 2,
// not a silent empty archive.
func TestExportCannotRunWithoutStore(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent")
	_, err := runExportVerb(t, ExportDeps{Root: missing}, "--out", filepath.Join(t.TempDir(), "store.tar.gz"))
	if err == nil {
		t.Fatal("export accepted a store that does not exist")
	}
	if code := ExitCode(err); code != ExitUsage {
		t.Fatalf("exit = %d, want %d (cannot run)", code, ExitUsage)
	}
}

// TestExportFrontDoorReachable proves the JMS-58 registration: export is on
// the real root exactly once, answers --help there, and has no JSON or stdout
// streaming surface to exempt.
func TestExportFrontDoorReachable(t *testing.T) {
	if n := countRootVerbs("export"); n != 1 {
		t.Fatalf("export appears %d time(s) on the root; want exactly 1", n)
	}
	var stdout, stderr bytes.Buffer
	if code := Execute([]string{"export", "--help"}, &stdout, &stderr); code != ExitOK {
		t.Fatalf("export --help exit = %d; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "portable, deterministic tar.gz backup") {
		t.Errorf("export --help lacks its short description: %q", stdout.String())
	}
	for _, flag := range []string{"out", "dry-run", "force"} {
		if !strings.Contains(stdout.String(), "--"+flag) {
			t.Errorf("export --help does not list --%s: %q", flag, stdout.String())
		}
	}
	if strings.Contains(stdout.String(), "--json") {
		t.Errorf("export --help lists --json; export is text-only: %q", stdout.String())
	}

	root := NewRootCmd(io.Discard, io.Discard)
	found, _, err := root.Find([]string{"export"})
	if err != nil || found == nil || found.Name() != "export" {
		t.Fatalf("export is not reachable on the root: %v", err)
	}
	if found.Flags().Lookup("json") != nil {
		t.Fatal("export on the root carries --json; it writes a file, never stdout")
	}
}

// TestExportRunsThroughTheFrontDoor proves the registered verb really exports:
// HOME points at a fixture store and the only output is one text line.
func TestExportRunsThroughTheFrontDoor(t *testing.T) {
	root := exportFixture(t)
	t.Setenv("HOME", filepath.Dir(root))
	if err := os.Rename(root, filepath.Join(filepath.Dir(root), ".james")); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "store.tar.gz")
	var stdout, stderr bytes.Buffer
	if code := Execute([]string{"export", "--out", out}, &stdout, &stderr); code != ExitOK {
		t.Fatalf("export exit = %d; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if stderr.Len() != 0 {
		t.Errorf("export wrote diagnostics on success: %q", stderr.String())
	}
	lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "export: wrote 4 file(s)") {
		t.Fatalf("export stdout = %q, want one text line", stdout.String())
	}
	names, _ := readExport(t, out)
	if len(names) != 4 {
		t.Fatalf("archive entries = %v, want 4", names)
	}
}
