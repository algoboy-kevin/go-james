// File importops_test.go: the R24 proofs for `james import-ops` (F6, wave 15).
//
// The canned cases drive the real verb with an injected source reader, store
// root and sink, so no case touches ~/.james or starts a child. The last case
// builds a real SQLite fixture with the system sqlite3 and drives the
// production reader through internal/runner: it hashes the source before and
// after, looks for a sidecar, and scans every written card's whole file bytes
// for the fixture's credential values.
package cmd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/opsimport"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

// importOpsSecrets are the credential-shaped values the fixtures carry. A
// written card must not contain any of them, and the verb must never print
// one.
var importOpsSecrets = []string{
	"AKIAIOSFODNN7EXAMPLE",
	"-----BEGIN RSA PRIVATE KEY-----",
	"ghp_0123456789abcdefghijABCDEFGHIJ",
	"hunter2-not-in-a-card",
}

// importOpsRow renders one source row exactly as `.mode json` would.
func importOpsRow(name, state, purpose, notes, keyPointer, address, providerID string) string {
	return fmt.Sprintf(`{"name":%q,"type":"ec2","purpose":%q,"notes":%q,"keep":"keep",`+
		`"key_pointer":%q,"login_user":"ubuntu","ssh_port":22,"route":null,`+
		`"state":%q,"address":%q,"size_slug":"t4g.large","cpu_count":2,"ram_mb":7802,`+
		`"storage_gb":38,"rate_source":null,"provider_id":%q}`,
		name, purpose, notes, keyPointer, state, address, providerID)
}

// importOpsSource is a canned pair of answers: the schema row and the machine
// rows. It replaces the sqlite3 call without weakening a gate.
func importOpsSource(t *testing.T, version int, rows ...string) importOpsQuery {
	t.Helper()
	return func(_ string, sql string) ([]byte, error) {
		switch sql {
		case opsimport.SchemaSQL():
			return []byte(fmt.Sprintf(`[{"user_version":%d}]`, version)), nil
		case opsimport.MachinesSQL():
			if len(rows) == 0 {
				return nil, nil
			}
			return []byte("[" + strings.Join(rows, ",") + "]"), nil
		default:
			t.Fatalf("unexpected source query %q", sql)
			return nil, nil
		}
	}
}

// importOpsRoot returns a store root whose machines/ directory exists, the
// shape `james init` creates.
func importOpsRoot(t *testing.T) (root, machines string) {
	t.Helper()
	root = t.TempDir()
	machines = filepath.Join(root, "machines")
	if err := os.MkdirAll(machines, 0o755); err != nil {
		t.Fatalf("create machines dir: %v", err)
	}
	return root, machines
}

// importOpsRun executes the verb with the given deps and arguments.
func importOpsRun(deps ImportOpsDeps, args ...string) (string, error) {
	return runCommand(newImportOpsVerbWith(deps), args...)
}

// importOpsCode unwraps a verb error to the stable refusal code.
func importOpsCode(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		t.Fatal("import-ops succeeded; want a refusal")
	}
	var refusal *refusalError
	if !errors.As(err, &refusal) {
		t.Fatalf("import-ops error %v (%T) is not a refusal", err, err)
	}
	return refusal.Code
}

// importOpsSourceFile returns an existing path the injected query never opens; the
// verb refuses a missing source before any query, so every canned case needs one.
func importOpsSourceFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ops.db")
	if err := os.WriteFile(path, []byte("injected query; this file is never read"), 0o600); err != nil {
		t.Fatalf("create source placeholder: %v", err)
	}
	return path
}

func TestImportOpsCreatesOneCardPerMachine(t *testing.T) {
	source := importOpsSourceFile(t)
	root, machines := importOpsRoot(t)
	query := importOpsSource(t, opsimport.SchemaVersion,
		importOpsRow("GMS Storage 1", "running", "storage fit test", "", "keys/tokyo.pem", "203.0.113.54", "i-0123456789abcdef0"),
		importOpsRow("Web 2", "stopped", "web tier", "", "keys/web.pem", "", "i-0fedcba9876543210"),
	)
	deps := ImportOpsDeps{Store: root, Query: query}

	out, err := importOpsRun(deps, source)
	if err != nil {
		t.Fatalf("import-ops: %v", err)
	}
	files := adoptFiles(t, machines)
	if len(files) != 2 || files[0] != "gms-storage-1.yaml" || files[1] != "web-2.yaml" {
		t.Fatalf("machines files = %v; want [gms-storage-1.yaml web-2.yaml]", files)
	}

	first := adoptDecode(t, filepath.Join(machines, "gms-storage-1.yaml"))
	if first.ID != "gms-storage-1" || first.Name != "GMS Storage 1" || first.Adapter != "aws" {
		t.Errorf("card identity = (%q, %q, %q); want the machine's own name, slugified, adapter aws", first.ID, first.Name, first.Adapter)
	}
	if first.Declared.Purpose != "storage fit test" || !first.Declared.Keep {
		t.Errorf("declared = %+v; want the source's purpose and keep", first.Declared)
	}
	if first.Declared.KeyPointer != "keys/tokyo.pem" || first.Declared.LoginUser != "ubuntu" || first.Declared.Port != 22 {
		t.Errorf("pointer fields = %+v; want the source's stored pointer, user and port", first.Declared)
	}
	if first.Observed.State != "active" || first.Observed.Address != "203.0.113.54" || first.Observed.Size != "t4g.large" {
		t.Errorf("observed = %+v; want the source's state, address and size", first.Observed)
	}
	if first.Observed.ProviderID != "i-0123456789abcdef0" {
		t.Errorf("provider_id = %q; want the latest incarnation", first.Observed.ProviderID)
	}
	if len(first.ChangeLog) == 0 {
		t.Fatal("card has no change log; every observed fact needs its how")
	}
	for _, change := range first.ChangeLog {
		if change.Verb != "observe" || !strings.Contains(change.How, source) {
			t.Errorf("change %+v; want verb observe and a how naming the source path", change)
		}
		if !strings.Contains(change.How, "sqlite3 -readonly") {
			t.Errorf("change how %q; want the read-only sqlite3 read named", change.How)
		}
	}

	second := adoptDecode(t, filepath.Join(machines, "web-2.yaml"))
	if second.Observed.State != "stopped" {
		t.Errorf("second card state = %q; want stopped", second.Observed.State)
	}
	if !strings.Contains(out, "cards written 2") {
		t.Errorf("stdout = %q; want the written count", out)
	}
}

func TestImportOpsDryRunWritesNothing(t *testing.T) {
	source := importOpsSourceFile(t)
	root, machines := importOpsRoot(t)
	query := importOpsSource(t, opsimport.SchemaVersion,
		importOpsRow("GMS Storage 1", "running", "storage", "", "keys/tokyo.pem", "203.0.113.54", "i-0123456789abcdef0"),
		importOpsRow("Web 2", "stopped", "web", "", "", "", "i-0fedcba9876543210"),
	)
	before := adoptSnapshot(t, root)

	out, err := importOpsRun(ImportOpsDeps{Store: root, Query: query}, source, "--dry-run")
	if err != nil {
		t.Fatalf("import-ops --dry-run: %v", err)
	}
	if files := adoptFiles(t, machines); len(files) != 0 {
		t.Fatalf("dry run wrote %v; want no files", files)
	}
	after := adoptSnapshot(t, root)
	if len(before) != len(after) {
		t.Fatalf("dry run changed the store file count %d -> %d", len(before), len(after))
	}
	for name, sum := range before {
		if after[name] != sum {
			t.Errorf("dry run changed %s", name)
		}
	}
	for _, want := range []string{
		"would write " + filepath.Join(machines, "gms-storage-1.yaml"),
		"would write " + filepath.Join(machines, "web-2.yaml"),
		"cards would be written 2",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry-run stdout %q does not contain %q", out, want)
		}
	}
	if strings.Contains(out, "import-ops: wrote") {
		t.Errorf("dry-run stdout claims a write: %q", out)
	}
}

func TestImportOpsRefusesExistingCard(t *testing.T) {
	source := importOpsSourceFile(t)
	root, machines := importOpsRoot(t)
	// A pre-existing card with the slug the import would use.
	writeCardFile(t, filepath.Join(machines, "gms-storage-1.yaml"), model.Card{
		ID: "gms-storage-1", Name: "GMS Storage 1", Adapter: "aws",
		Observed:  model.ObservedFields{State: "active"},
		ChangeLog: []model.Change{},
	}, "owner note\n")
	before := adoptSnapshot(t, root)

	query := importOpsSource(t, opsimport.SchemaVersion,
		importOpsRow("GMS Storage 1", "running", "storage", "", "", "203.0.113.54", "i-0123456789abcdef0"),
		importOpsRow("Web 2", "stopped", "web", "", "", "", "i-0fedcba9876543210"),
	)
	_, err := importOpsRun(ImportOpsDeps{Store: root, Query: query}, source)
	if code := importOpsCode(t, err); code != importOpsCardExistsCode {
		t.Fatalf("refusal = %q; want %q", code, importOpsCardExistsCode)
	}
	files := adoptFiles(t, machines)
	if len(files) != 1 {
		t.Fatalf("machines files = %v; a refused import writes none of the other cards", files)
	}
	after := adoptSnapshot(t, root)
	for name, sum := range before {
		if after[name] != sum {
			t.Errorf("existing card %s changed after a refused import", name)
		}
	}
	if len(after) != len(before) {
		t.Fatalf("store file count %d -> %d; want unchanged", len(before), len(after))
	}
}

func TestImportOpsSchemaMismatchRefused(t *testing.T) {
	source := importOpsSourceFile(t)
	root, machines := importOpsRoot(t)
	query := importOpsSource(t, opsimport.SchemaVersion+1,
		importOpsRow("GMS Storage 1", "running", "storage", "", "", "", "i-0123456789abcdef0"),
	)
	_, err := importOpsRun(ImportOpsDeps{Store: root, Query: query}, source)
	if code := importOpsCode(t, err); code != opsimport.CodeSchemaUnsupported {
		t.Fatalf("refusal = %q; want %q", code, opsimport.CodeSchemaUnsupported)
	}
	if files := adoptFiles(t, machines); len(files) != 0 {
		t.Fatalf("machines files = %v; a schema mismatch writes nothing", files)
	}
}

// TestImportOpsWholeFileCredentialScan is R24.4's whole-file assertion: every
// written card's bytes are scanned for the source's credential-shaped values,
// not for the fields this test remembered to check.
func TestImportOpsWholeFileCredentialScan(t *testing.T) {
	source := importOpsSourceFile(t)
	root, machines := importOpsRoot(t)
	row := importOpsRow("GMS Storage 1", "running", "aws "+importOpsSecrets[0], importOpsSecrets[1],
		importOpsSecrets[2], "203.0.113.54", "i-0123456789abcdef0")
	// The fourth credential rides in as the login user, so the scrub is
	// exercised on a declared pointer field as well as on free text.
	row = strings.Replace(row, `"login_user":"ubuntu"`, `"login_user":"password=`+importOpsSecrets[3]+`"`, 1)
	query := importOpsSource(t, opsimport.SchemaVersion, row)
	out, err := importOpsRun(ImportOpsDeps{Store: root, Query: query}, source)
	if err != nil {
		t.Fatalf("import-ops: %v", err)
	}
	files := adoptFiles(t, machines)
	if len(files) != 1 {
		t.Fatalf("machines files = %v; want the one card", files)
	}
	data, err := os.ReadFile(filepath.Join(machines, files[0]))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range importOpsSecrets {
		if bytes.Contains(data, []byte(secret)) {
			t.Errorf("card %s contains a source credential value", files[0])
		}
		if strings.Contains(out, secret) {
			t.Errorf("import-ops printed a source credential value")
		}
	}
	if !strings.Contains(out, "credential-shaped values dropped 4") {
		t.Errorf("stdout = %q; want the dropped count as a number", out)
	}
	if !strings.Contains(out, "key pointers dropped 0") {
		t.Errorf("stdout = %q; want the pointer count as a number", out)
	}
}

// TestImportOpsSecondRunWritesNothing proves idempotence against the same
// source: the second run refuses before any write and the store is byte-
// identical.
func TestImportOpsSecondRunWritesNothing(t *testing.T) {
	source := importOpsSourceFile(t)
	root, _ := importOpsRoot(t)
	query := importOpsSource(t, opsimport.SchemaVersion,
		importOpsRow("GMS Storage 1", "running", "storage", "", "keys/tokyo.pem", "203.0.113.54", "i-0123456789abcdef0"),
	)
	if _, err := importOpsRun(ImportOpsDeps{Store: root, Query: query}, source); err != nil {
		t.Fatalf("first import: %v", err)
	}
	before := adoptSnapshot(t, root)

	_, err := importOpsRun(ImportOpsDeps{Store: root, Query: query}, source)
	if code := importOpsCode(t, err); code != importOpsCardExistsCode {
		t.Fatalf("second run refusal = %q; want %q", code, importOpsCardExistsCode)
	}
	after := adoptSnapshot(t, root)
	if len(before) != 1 || len(after) != 1 {
		t.Fatalf("store files before/after = %d/%d; want exactly one card each", len(before), len(after))
	}
	for name, sum := range before {
		if after[name] != sum {
			t.Errorf("card %s changed on the second run", name)
		}
	}
}

// TestImportOpsReadsThroughTheRunner pins the transport: one allowlisted
// sqlite3 program, a read-only argv and an immutable URI, twice (schema then
// machines). It also proves a non-zero exit is refused with no write.
func TestImportOpsReadsThroughTheRunner(t *testing.T) {
	source := importOpsSourceFile(t)
	root, machines := importOpsRoot(t)
	fake := &importOpsRunner{answers: map[string][]byte{
		opsimport.SchemaSQL():   []byte(fmt.Sprintf(`[{"user_version":%d}]`, opsimport.SchemaVersion)),
		opsimport.MachinesSQL(): []byte("[" + importOpsRow("Web 2", "running", "", "", "", "", "i-0123456789abcdef0") + "]"),
	}}
	if _, err := importOpsRun(ImportOpsDeps{Store: root, Runner: fake}, source); err != nil {
		t.Fatalf("import-ops: %v", err)
	}
	if len(fake.calls) != 2 {
		t.Fatalf("runner calls = %d; want one schema read and one machine read", len(fake.calls))
	}
	for _, call := range fake.calls {
		if call.Program != "sqlite3" {
			t.Errorf("program = %q; want the allowlisted sqlite3", call.Program)
		}
		argv := strings.Join(call.Args, " ")
		if !strings.HasPrefix(argv, "-readonly file:") || !strings.Contains(argv, "immutable=1") || !strings.Contains(argv, ".mode json") {
			t.Errorf("argv = %q; want -readonly, an immutable URI and .mode json", argv)
		}
	}

	failing := &importOpsRunner{err: context.DeadlineExceeded}
	_, err := importOpsRun(ImportOpsDeps{Store: root, Runner: failing}, source)
	if code := importOpsCode(t, err); code != opsimport.CodeSourceUnreadable {
		t.Fatalf("failed read refusal = %q; want %q", code, opsimport.CodeSourceUnreadable)
	}
	if files := adoptFiles(t, machines); len(files) != 1 {
		t.Fatalf("machines files = %v; a failed read wrote something", files)
	}
}

// importOpsRunner is the in-memory process seam. It answers by SQL and records
// every invocation.
type importOpsRunner struct {
	answers map[string][]byte
	err     error
	calls   []runner.Invocation
}

func (r *importOpsRunner) Run(_ context.Context, inv runner.Invocation) (runner.Result, error) {
	r.calls = append(r.calls, inv)
	if r.err != nil {
		return runner.Result{}, r.err
	}
	sql := ""
	if len(inv.Args) > 0 {
		sql = inv.Args[len(inv.Args)-1]
	}
	return runner.Result{RC: 0, Stdout: r.answers[sql]}, nil
}

// TestImportOpsRealSQLiteSourceUnchanged is R24.2's proof on a real SQLite
// file: the source's sha256 is identical before and after, no -wal/-shm/
// journal sidecar appears, and a second run writes nothing. It needs the
// system sqlite3 the product itself uses; without it the case is skipped and
// the handoff says so.
func TestImportOpsRealSQLiteSourceUnchanged(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 is not installed; the transport's real-store proof cannot run here")
	}
	source := filepath.Join(t.TempDir(), "ops.db")
	statements := []string{
		`create table card (name text primary key, type text not null, purpose text, notes text, keep text, key_pointer text, login_user text, ssh_port integer, route text, state text, address text, size_slug text, cpu_count integer, ram_mb integer, storage_gb integer, rate_source text)`,
		`create table incarnation (card text, n integer, provider_id text, primary key (card, n))`,
		`insert into card values ('GMS Storage 1','ec2','aws ` + importOpsSecrets[0] + `','` + importOpsSecrets[1] + `','keep','` + importOpsSecrets[2] + `','ubuntu',22,null,'stopped','203.0.113.54','t4g.large',2,7802,38,null)`,
		`insert into incarnation values ('GMS Storage 1',1,'i-080a2beab250eb953')`,
		`pragma user_version = 3`,
	}
	create := exec.Command("sqlite3", append([]string{source}, statements...)...)
	if out, err := create.CombinedOutput(); err != nil {
		t.Fatalf("build fixture store: %v (%s)", err, out)
	}
	before := fileSHA256(t, source)

	root, machines := importOpsRoot(t)
	if _, err := importOpsRun(ImportOpsDeps{Store: root}, source); err != nil {
		t.Fatalf("import-ops from a real store: %v", err)
	}
	cardFiles := adoptFiles(t, machines)
	if len(cardFiles) != 1 {
		t.Fatalf("machines files = %v; want the one card", cardFiles)
	}
	if after := fileSHA256(t, source); after != before {
		t.Fatalf("source sha256 changed: %s -> %s", before, after)
	}
	if sidecars, err := filepath.Glob(source + "-*"); err != nil {
		t.Fatal(err)
	} else if len(sidecars) != 0 {
		t.Fatalf("source grew sidecar files %v; want no -wal/-shm/-journal", sidecars)
	}
	data, err := os.ReadFile(filepath.Join(machines, cardFiles[0]))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range importOpsSecrets {
		if bytes.Contains(data, []byte(secret)) {
			t.Errorf("card %s contains a source credential value", cardFiles[0])
		}
	}

	storeBefore := adoptSnapshot(t, root)
	_, err = importOpsRun(ImportOpsDeps{Store: root}, source)
	if code := importOpsCode(t, err); code != importOpsCardExistsCode {
		t.Fatalf("second run refusal = %q; want %q", code, importOpsCardExistsCode)
	}
	storeAfter := adoptSnapshot(t, root)
	if len(storeBefore) != len(storeAfter) || len(storeAfter) != 1 {
		t.Fatalf("store files before/after = %d/%d; want one unchanged card", len(storeBefore), len(storeAfter))
	}
	for name, sum := range storeBefore {
		if storeAfter[name] != sum {
			t.Errorf("card %s changed on the second run", name)
		}
	}
	if after := fileSHA256(t, source); after != before {
		t.Fatalf("source sha256 changed after the second run: %s -> %s", before, after)
	}
}

// fileSHA256 is the source-store byte fingerprint.
func fileSHA256(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// --- JMS-78: import-ops deliberately writes no scope ----------------------

// TestImportOpsWritesNoScope pins E-2's third arm: the frozen ops store holds
// no account or region column, so an imported card carries no scope block at
// all. Inventing one would store a lie, and a later card must not "helpfully"
// add one. The latest-incarnation provider id mapping still holds.
func TestImportOpsWritesNoScope(t *testing.T) {
	source := importOpsSourceFile(t)
	root, machines := importOpsRoot(t)
	query := importOpsSource(t, opsimport.SchemaVersion,
		importOpsRow("GMS Storage 1", "running", "storage", "", "", "203.0.113.54", "i-0123456789abcdef0"),
	)
	if _, err := importOpsRun(ImportOpsDeps{Store: root, Query: query}, source); err != nil {
		t.Fatalf("import-ops: %v", err)
	}
	files := adoptFiles(t, machines)
	if len(files) != 1 {
		t.Fatalf("machines files = %v; want the one card", files)
	}
	path := filepath.Join(machines, files[0])
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if bytes.Contains(data, []byte("scope:")) {
		t.Fatalf("imported card carries a scope block the frozen source cannot support:\n%s", data)
	}
	card := adoptDecode(t, path)
	if card.Scope != nil {
		t.Errorf("imported card scope = %+v; want nil: the source has no account or region", card.Scope)
	}
	if card.Observed.ProviderID != "i-0123456789abcdef0" {
		t.Errorf("provider_id = %q; want the latest incarnation id", card.Observed.ProviderID)
	}
}

// --- JMS-88: R32.2 — import-ops seeds one incarnation, from the latest id. ---

// TestImportOpsSeedsLatestIncarnation is the importer half of R32.2 on a real
// SQLite source: one machine whose incarnation table lists three ids seeds
// exactly one entry, numbered 1, carrying the highest-numbered (latest) id.
// The source's older ids are neither read into the card nor invented, and the
// card still writes no scope (E-2).
func TestImportOpsSeedsLatestIncarnation(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 is not installed; the two-id source fixture cannot be built here")
	}
	const (
		latestID = "i-0123456789abcdef0"
		olderID1 = "i-0000aaaa1111bbbb"
		olderID2 = "i-0fedcba9876543210"
	)
	source := filepath.Join(t.TempDir(), "ops.db")
	statements := []string{
		`create table card (name text primary key, type text not null, purpose text, notes text, keep text, key_pointer text, login_user text, ssh_port integer, route text, state text, address text, size_slug text, cpu_count integer, ram_mb integer, storage_gb integer, rate_source text)`,
		`create table incarnation (card text, n integer, provider_id text, primary key (card, n))`,
		`insert into card values ('GMS Storage 1','ec2','storage fit test','','keep','keys/tokyo.pem','ubuntu',22,null,'running','203.0.113.54','t4g.large',2,7802,38,null)`,
		// Out of order on purpose: the read must take the highest n, not the
		// last row or the largest-looking string.
		`insert into incarnation values ('GMS Storage 1',3,'` + latestID + `')`,
		`insert into incarnation values ('GMS Storage 1',1,'` + olderID1 + `')`,
		`insert into incarnation values ('GMS Storage 1',2,'` + olderID2 + `')`,
		`pragma user_version = 3`,
	}
	create := exec.Command("sqlite3", append([]string{source}, statements...)...)
	if out, err := create.CombinedOutput(); err != nil {
		t.Fatalf("build fixture store: %v (%s)", err, out)
	}

	root, machines := importOpsRoot(t)
	if _, err := importOpsRun(ImportOpsDeps{Store: root}, source); err != nil {
		t.Fatalf("import-ops from a real store: %v", err)
	}
	files := adoptFiles(t, machines)
	if len(files) != 1 {
		t.Fatalf("machines files = %v; want the one card", files)
	}
	path := filepath.Join(machines, files[0])
	card := adoptDecode(t, path)
	if len(card.Incarnations) != 1 || card.Incarnations[0].N != 1 || card.Incarnations[0].ProviderID != latestID {
		t.Fatalf("incarnations = %+v; want exactly one entry, N 1, id %q (one entry, the latest id)", card.Incarnations, latestID)
	}
	if card.Observed.ProviderID != latestID {
		t.Errorf("observed.provider_id = %q; want the latest incarnation %q", card.Observed.ProviderID, latestID)
	}
	if card.Scope != nil {
		t.Errorf("imported card scope = %+v; want nil: the source has no account or region", card.Scope)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("scope:")) {
		t.Fatalf("imported card carries a scope block the frozen source cannot support:\n%s", data)
	}
	for _, old := range []string{olderID1, olderID2} {
		if bytes.Contains(data, []byte(old)) {
			t.Errorf("imported card carries the historical id %q; the seed is the latest one only", old)
		}
	}
}
