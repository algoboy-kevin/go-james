package output_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/output"
)

// vrDocHeader is the register's table header. The card requires it verbatim so
// the document's shape is part of the contract a viewer can parse.
const vrDocHeader = "| verb | envelope keys | source |"

// vrTitleLine is the document's first line. It names the schema version the
// register carries, which is what makes the document stale-safe when the
// contract version moves.
const vrTitleLine = "# JSON contract register — schema v1"

var vrTitlePattern = regexp.MustCompile(`^# .*schema v(\d+)$`)

// vrSeparator matches one markdown rule cell.
var vrSeparator = regexp.MustCompile(`^:?-{3,}:?$`)

// vrTitleVersionOf returns the schema version named in the title.
func vrTitleVersionOf(title string) (int, error) {
	match := vrTitlePattern.FindStringSubmatch(strings.TrimSpace(title))
	if match == nil {
		return 0, fmt.Errorf("title %q does not match %q", title, vrTitlePattern)
	}
	var version int
	if _, err := fmt.Sscanf(match[1], "%d", &version); err != nil {
		return 0, fmt.Errorf("parse version from %q: %w", match[1], err)
	}
	return version, nil
}

// vrRow is one parsed register table row.
type vrRow struct {
	verb   string
	keys   []string
	source string
}

// vrReadDoc reads docs/json-contract.md relative to the package directory.
func vrReadDoc(t *testing.T) string {
	t.Helper()
	path := filepath.Join("..", "..", "docs", "json-contract.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	doc := string(raw)
	// The register is a david supporting document (DOC4), so it carries YAML
	// front matter. The parser below works on the rendered body; skip the
	// front-matter block while keeping the rest byte-for-byte.
	if strings.HasPrefix(doc, "---\n") {
		if close := strings.Index(doc[4:], "\n---\n"); close >= 0 {
			front := doc[4 : 4+close]
			if start := strings.Index(front, "\nbody: |\n"); start >= 0 {
				body := front[start+len("\nbody: |\n"):]
				lines := strings.Split(body, "\n")
				for i, line := range lines {
					lines[i] = strings.TrimPrefix(line, "  ")
				}
				doc = strings.Join(lines, "\n")
			}
		}
	}
	return doc
}

// vrParseTable splits the document into its first line, the header and the rows
// under it. It requires the exact header and rejects a table with the wrong
// cell count, a row outside the table, or a missing table.
func vrParseTable(doc string) (title string, rows []vrRow, err error) {
	lines := strings.Split(doc, "\n")
	if len(lines) == 0 {
		return "", nil, fmt.Errorf("document is empty")
	}
	title = strings.TrimSpace(lines[0])

	idx := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == vrDocHeader {
			idx = i
			break
		}
	}
	if idx < 0 {
		return "", nil, fmt.Errorf("no table header %q in document", vrDocHeader)
	}

	inTable := false
	for _, line := range lines[idx+1:] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			if inTable {
				break // table ends at the first blank line after its rows
			}
			continue
		}
		if !strings.HasPrefix(trimmed, "|") {
			break
		}
		inTable = true
		cells := vrCells(trimmed)
		if len(cells) == 3 && vrIsSeparator(cells) {
			continue
		}
		if len(cells) != 3 {
			return "", nil, fmt.Errorf("table row %q has %d cells, want 3", trimmed, len(cells))
		}
		keys, err := vrSplitKeys(cells[1])
		if err != nil {
			return "", nil, fmt.Errorf("table row %q: %v", trimmed, err)
		}
		rows = append(rows, vrRow{verb: cells[0], keys: keys, source: cells[2]})
	}
	if len(rows) == 0 {
		return "", nil, fmt.Errorf("table has no verb rows")
	}
	return title, rows, nil
}

// vrCells splits one table line into its cells, dropping the empty cells the
// leading and trailing pipes produce.
func vrCells(line string) []string {
	parts := strings.Split(strings.Trim(line, "|"), "|")
	cells := make([]string, 0, len(parts))
	for _, part := range parts {
		cells = append(cells, strings.TrimSpace(part))
	}
	return cells
}

// vrIsSeparator reports whether every cell is a markdown rule cell.
func vrIsSeparator(cells []string) bool {
	for _, cell := range cells {
		if !vrSeparator.MatchString(cell) {
			return false
		}
	}
	return true
}

// vrSplitKeys splits one keys cell into its keys, which are printed in order
// and separated by commas.
func vrSplitKeys(cell string) ([]string, error) {
	parts := strings.Split(cell, ",")
	keys := make([]string, 0, len(parts))
	for _, part := range parts {
		key := strings.TrimSpace(part)
		if key == "" {
			return nil, fmt.Errorf("empty key in %q", cell)
		}
		keys = append(keys, key)
	}
	return keys, nil
}

// TestViewerRegisterMatchesFrozenContract pins the register to the frozen
// contract: the version equals both SchemaVersion and Registry().Version, the
// verb order and payload order equal Registry().Verbs, and each row's keys are
// the shared header followed by that verb's payload keys.
func TestViewerRegisterMatchesFrozenContract(t *testing.T) {
	register := output.ViewerRegister()
	contract := output.Registry()

	if register.Version != output.SchemaVersion {
		t.Fatalf("register version = %d, output.SchemaVersion = %d", register.Version, output.SchemaVersion)
	}
	if register.Version != contract.Version {
		t.Fatalf("register version = %d, contract version = %d", register.Version, contract.Version)
	}
	if !vrSameStrings(register.EnvelopeKeys, []string{"schema", "command", "ok"}) {
		t.Fatalf("register header keys = %v, want the envelope header in printed order", register.EnvelopeKeys)
	}
	if len(register.Verbs) != len(contract.Verbs) {
		t.Fatalf("register has %d verbs, contract has %d", len(register.Verbs), len(contract.Verbs))
	}
	for i, want := range contract.Verbs {
		got := register.Verbs[i]
		if got.Name != want.Name {
			t.Fatalf("register verb %d = %q, contract verb %d = %q", i, got.Name, i, want.Name)
		}
		wantKeys := append(append([]string(nil), register.EnvelopeKeys...), want.Fields...)
		if !vrSameStrings(got.EnvelopeKeys, wantKeys) {
			t.Fatalf("register verb %q keys = %v, contract keys = %v", got.Name, got.EnvelopeKeys, wantKeys)
		}
		if wantG := output.GoldenPath(want.Name); got.GoldenPath != wantG {
			t.Fatalf("register verb %q golden path = %q, want %q", got.Name, got.GoldenPath, wantG)
		}
	}
}

// TestViewerDocMatchesRegister checks the document's table is exactly the
// register: the same verbs in the same order, the same per-verb key list, and a
// source cell that names the contract file and the verb's golden.
func TestViewerDocMatchesRegister(t *testing.T) {
	doc := vrReadDoc(t)
	title, rows, err := vrParseTable(doc)
	if err != nil {
		t.Fatal(err)
	}
	if title != vrTitleLine {
		t.Fatalf("title = %q, want %q", title, vrTitleLine)
	}
	version, err := vrTitleVersionOf(title)
	if err != nil {
		t.Fatalf("title %q: %v", title, err)
	}
	if version != output.SchemaVersion {
		t.Fatalf("title version = %d, output.SchemaVersion = %d", version, output.SchemaVersion)
	}

	register := output.ViewerRegister()
	if len(rows) != len(register.Verbs) {
		t.Fatalf("doc has %d verb rows, register has %d", len(rows), len(register.Verbs))
	}
	for i, want := range register.Verbs {
		got := rows[i]
		if got.verb != want.Name {
			t.Fatalf("doc row %d verb = %q, register verb = %q", i, got.verb, want.Name)
		}
		if !vrSameStrings(got.keys, want.EnvelopeKeys) {
			t.Fatalf("doc row %q keys = %v, register keys = %v", want.Name, got.keys, want.EnvelopeKeys)
		}
		if !strings.Contains(got.source, "internal/output/contract.go") {
			t.Fatalf("doc row %q source = %q, want a citation of internal/output/contract.go", want.Name, got.source)
		}
		if !strings.Contains(got.source, "testdata/json/"+want.Name+".json") {
			t.Fatalf("doc row %q source = %q, want a citation of testdata/json/%s.json", want.Name, got.source, want.Name)
		}
	}
}

// TestViewerDocCitesAuthority checks the document names the authority it
// registers: PRD §10 and §12, the frozen schema in internal/output/contract.go,
// the goldens, and the D5 read-only statement. It also checks the document
// carries no requirement restatement and no criterion id.
func TestViewerDocCitesAuthority(t *testing.T) {
	doc := vrReadDoc(t)
	for _, want := range []string{
		"docs/PRD.md",
		"§10",
		"§12",
		"internal/output/contract.go",
		"testdata/json/",
		"D5",
		"read-only",
		"§11",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("document does not cite %q", want)
		}
	}
	if strings.Contains(strings.ToLower(doc), "shall") {
		t.Errorf("document restates a requirement with the word \"shall\"")
	}
	if strings.Contains(doc, "R12.") {
		t.Errorf("document contains a requirement criterion id")
	}
}

// TestViewerGoldenPointersResolve checks every verb's golden path in the
// register points at a real, non-empty testdata/json file.
func TestViewerGoldenPointersResolve(t *testing.T) {
	register := output.ViewerRegister()
	if len(register.Verbs) == 0 {
		t.Fatal("register is empty; golden pointers proved nothing")
	}
	for _, verb := range register.Verbs {
		path := filepath.Join("..", "..", filepath.FromSlash(verb.GoldenPath))
		info, err := os.Stat(path)
		if err != nil {
			t.Errorf("verb %q golden path %q: %v", verb.Name, verb.GoldenPath, err)
			continue
		}
		if info.IsDir() {
			t.Errorf("verb %q golden path %q is a directory", verb.Name, verb.GoldenPath)
			continue
		}
		if info.Size() == 0 {
			t.Errorf("verb %q golden path %q is empty", verb.Name, verb.GoldenPath)
		}
	}
}

func vrSameStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
