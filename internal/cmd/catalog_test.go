// JMS-60: front-door tests for the offline catalog verbs. Every case uses an
// embedded seed copy, temp store and injected write sink; no case touches the
// network, the real ~/.james store, a provider or a credential.

package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/algoboy-kevin/go-james/internal/catalog"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

func catalogTestDeps(t *testing.T) (catalogDeps, string) {
	t.Helper()
	root := t.TempDir()
	writes := 0
	deps := catalogDeps{
		store: root,
		now:   func() string { return "2026-12-02T12:00:00Z" },
		writeCard: func(name string, data []byte) error {
			writes++
			path := filepath.Join(root, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			return os.WriteFile(path, data, 0o644)
		},
	}
	t.Cleanup(func() {
		if writes == 0 {
			t.Log("catalog fixture: zero card writes in this case")
		}
	})
	return deps, root
}

func catalogFixtureSeed() string {
	return `{"schema_version":"1.0","source":"fixture-seed","specs":{"t4g.small":{"id":"t4g.small","instance_type":"t4g.small","provider":"aws","arch":"arm64","vcpu":2,"ram_mb":2048,"date":"2026-12-01","prices":{"us-east-1":{"hour":0.01,"day":0.24,"source":"fixture","date":"2026-12-01"},"eu-west-1":{"hour":0.02,"day":0.48,"source":"fixture","date":"2026-12-01"}}}}}`
}

func catalogWriteFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func catalogEnvelopeFields(t *testing.T, text string, wantCommand string, wantFields []string) map[string]json.RawMessage {
	t.Helper()
	if strings.Count(text, "\n") != 1 || !strings.HasSuffix(text, "\n") {
		t.Fatalf("envelope is not one line: %q", text)
	}
	line := []byte(strings.TrimSuffix(text, "\n"))
	if err := output.CheckEnvelope(line, wantCommand); err != nil {
		t.Fatalf("CheckEnvelope(%s): %v", text, err)
	}
	h, fields, err := output.DecodeEnvelope(line)
	if err != nil {
		t.Fatalf("DecodeEnvelope(%s): %v", text, err)
	}
	if !h.OK {
		t.Fatalf("envelope ok = false: %s", text)
	}
	ordered, err := output.Fields(line)
	if err != nil {
		t.Fatalf("Fields(%s): %v", text, err)
	}
	got := make([]string, 0, len(ordered))
	for _, f := range ordered {
		got = append(got, f.Name)
	}
	if len(got) != len(wantFields) {
		t.Fatalf("%s payload = %v, want %v", wantCommand, got, wantFields)
	}
	for i := range wantFields {
		if got[i] != wantFields[i] {
			t.Fatalf("%s payload = %v, want %v", wantCommand, got, wantFields)
		}
	}
	return fields
}

// TestCatalogListFromEmbeddedSeed proves the verb works on a clean store: the
// seed ships inside the binary, so no catalog.json needs to exist.
func TestCatalogListFromEmbeddedSeed(t *testing.T) {
	deps, root := catalogTestDeps(t)
	if _, err := os.Stat(filepath.Join(root, "catalog.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("clean store contains a catalog overlay: %v", err)
	}
	out, err := runCommand(newCatalogListVerb(deps))
	if err != nil {
		t.Fatalf("catalog list: %v", err)
	}
	for _, want := range []string{"t4g.small", "arm64", "seed"} {
		if !strings.Contains(out, want) {
			t.Fatalf("catalog list output %q has no %q", out, want)
		}
	}
	if strings.Contains(out, "user overlay") {
		t.Fatalf("clean store reported an overlay: %q", out)
	}
}

func TestCatalogListJSONEnvelope(t *testing.T) {
	deps, _ := catalogTestDeps(t)
	out, err := runCommand(newCatalogListVerb(deps), "--json")
	if err != nil {
		t.Fatalf("catalog list --json: %v", err)
	}
	catalogEnvelopeFields(t, out, "catalog list", []string{"specs", "findings"})
}

func TestCatalogShowOneSpecJSON(t *testing.T) {
	deps, _ := catalogTestDeps(t)
	out, err := runCommand(newCatalogShowVerb(deps), "t4g.small", "--json")
	if err != nil {
		t.Fatalf("catalog show --json: %v", err)
	}
	fields := catalogEnvelopeFields(t, out, "catalog show", []string{"spec", "source", "findings"})
	var spec catalog.Entry
	if err := json.Unmarshal(fields["spec"], &spec); err != nil {
		t.Fatalf("decode spec: %v", err)
	}
	if spec.ID != "t4g.small" || spec.VCPU != 2 {
		t.Fatalf("spec = %+v, want the t4g.small entry", spec)
	}
}

// TestCatalogSetPriceWritesOverlayOnly is the seed/overlay proof: the seed
// file's bytes are identical before and after, and only the named region's
// price changes in the merged view.
func TestCatalogSetPriceWritesOverlayOnly(t *testing.T) {
	deps, root := catalogTestDeps(t)
	seedPath := filepath.Join(root, "seed.json")
	catalogWriteFile(t, seedPath, catalogFixtureSeed())
	seedBefore, err := os.ReadFile(seedPath)
	if err != nil {
		t.Fatal(err)
	}
	deps.seedPath = seedPath

	if _, err := runCommand(newCatalogSetPriceVerb(deps), "t4g.small",
		"--region", "eu-west-1", "--hourly", "0.05"); err != nil {
		t.Fatalf("catalog set-price: %v", err)
	}
	seedAfter, err := os.ReadFile(seedPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(seedBefore, seedAfter) {
		t.Fatalf("seed file changed: %q -> %q", seedBefore, seedAfter)
	}
	overlayPath := filepath.Join(root, "catalog.json")
	if _, err := os.Stat(overlayPath); err != nil {
		t.Fatalf("no user overlay was written: %v", err)
	}
	merged, err := catalog.Load(seedPath, overlayPath)
	if err != nil {
		t.Fatalf("load merged catalog: %v", err)
	}
	entry, ok := merged.Get("t4g.small")
	if !ok {
		t.Fatal("t4g.small lost in merge")
	}
	eu, ok := entry.Price("eu-west-1")
	if !ok || eu.Hour != 0.05 || math.Abs(eu.Day-1.2) > 1e-9 {
		t.Fatalf("eu-west-1 price = %+v, want hour 0.05 day 1.2", eu)
	}
	us, ok := entry.Price("us-east-1")
	if !ok || us.Hour != 0.01 || us.Day != 0.24 {
		t.Fatalf("us-east-1 price = %+v, want the untouched seed price", us)
	}

	// A second write updates the same overlay; the seed stays byte-identical.
	if _, err := runCommand(newCatalogSetPriceVerb(deps), "t4g.small",
		"--region", "us-east-1", "--hourly", "0.03"); err != nil {
		t.Fatalf("second catalog set-price: %v", err)
	}
	merged, err = catalog.Load(seedPath, overlayPath)
	if err != nil {
		t.Fatal(err)
	}
	entry, _ = merged.Get("t4g.small")
	us, _ = entry.Price("us-east-1")
	eu, _ = entry.Price("eu-west-1")
	if us.Hour != 0.03 || eu.Hour != 0.05 {
		t.Fatalf("merged prices after second write: us=%v eu=%v", us.Hour, eu.Hour)
	}
	seedFinal, _ := os.ReadFile(seedPath)
	if !bytes.Equal(seedBefore, seedFinal) {
		t.Fatal("seed file changed after two set-price calls")
	}
}

func TestCatalogSetPriceRefusesInconsistentMonthly(t *testing.T) {
	deps, root := catalogTestDeps(t)
	seedPath := filepath.Join(root, "seed.json")
	catalogWriteFile(t, seedPath, catalogFixtureSeed())
	deps.seedPath = seedPath
	_, err := runCommand(newCatalogSetPriceVerb(deps), "t4g.small",
		"--region", "eu-west-1", "--hourly", "0.05", "--monthly", "35.00")
	if refusalCode(err) != "monthly_inconsistent" {
		t.Fatalf("refusal = %v (%q), want monthly_inconsistent", err, refusalCode(err))
	}
	if _, statErr := os.Stat(filepath.Join(root, "catalog.json")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("a refused set-price wrote an overlay: %v", statErr)
	}
}

// TestCatalogRefreshIsPathOnly pins the wave-15 ruling: a local file is read,
// a URL is refused, and neither path starts a process or opens a socket.
func TestCatalogRefreshIsPathOnly(t *testing.T) {
	deps, root := catalogTestDeps(t)
	source := filepath.Join(root, "refresh.json")
	catalogWriteFile(t, source, `{"schema_version":"1.0","source":"local-refresh","overlay":true,"specs":{"t4g.small":{"id":"t4g.small","instance_type":"t4g.small","provider":"aws","arch":"arm64","vcpu":4,"ram_mb":4096,"date":"2026-12-02","prices":{"us-east-1":{"hour":0.04,"day":0.96,"source":"local-refresh","date":"2026-12-02"}}}}}`)

	out, err := runCommand(newCatalogRefreshVerb(deps), "--from", source, "--json")
	if err != nil {
		t.Fatalf("catalog refresh --from path: %v", err)
	}
	fields := catalogEnvelopeFields(t, out, "catalog refresh", []string{"specs", "source", "findings"})
	if !strings.Contains(string(fields["source"]), source) {
		t.Fatalf("refresh source = %s, want the path %q", fields["source"], source)
	}

	for _, sourceArg := range []string{"https://example.invalid/catalog.json", "http://example.invalid/catalog.json"} {
		_, err := runCommand(newCatalogRefreshVerb(deps), "--from", sourceArg)
		if refusalCode(err) != "refresh_source_not_a_path" {
			t.Fatalf("URL source %q: refusal %v, want refresh_source_not_a_path", sourceArg, err)
		}
	}
	if _, err := runCommand(newCatalogRefreshVerb(deps), "--from", filepath.Join(root, "absent.json")); refusalCode(err) != "refresh_source_unreadable" {
		t.Fatalf("missing source: refusal %v, want refresh_source_unreadable", err)
	}
	if _, err := runCommand(newCatalogRefreshVerb(deps)); refusalCode(err) != "refresh_source_missing" {
		t.Fatalf("no --from: refusal %v, want refresh_source_missing", err)
	}
}

// TestCatalogApplyFillsDraftAndRefusesOverwrite proves one write on the clean
// path and zero writes when a declared value is already set.
func TestCatalogApplyFillsDraftAndRefusesOverwrite(t *testing.T) {
	deps, root := catalogTestDeps(t)
	name := "machines/draft.yaml"
	card := model.Card{ID: "draft", Name: "draft", Adapter: "aws"}
	writeCatalogCard(t, root, name, card, "# owner note\n")

	reads := 0
	writes := 0
	var written []byte
	deps.readStore = &catalogCountingStore{root: root, reads: &reads}
	deps.writeCard = func(n string, data []byte) error {
		if n != name {
			t.Fatalf("apply wrote %q, want %q", n, name)
		}
		writes++
		written = append([]byte(nil), data...)
		return os.WriteFile(filepath.Join(root, filepath.FromSlash(n)), data, 0o644)
	}
	out, err := runCommand(newCatalogApplyVerb(deps), "t4g.small", name)
	if err != nil {
		t.Fatalf("catalog apply: %v", err)
	}
	if writes != 1 || reads != 1 {
		t.Fatalf("apply reads=%d writes=%d, want 1,1", reads, writes)
	}
	if !strings.Contains(out, "1 card written") {
		t.Fatalf("apply output %q does not report one write", out)
	}
	var got model.Card
	body, findings := yamlio.Decode(name, written, &got)
	if len(findings) != 0 {
		t.Fatalf("applied card does not decode: %v", findings)
	}
	if got.Observed.Size == "" || got.Observed.Specs == "" || got.Declared.HourlyRate == "" {
		t.Fatalf("apply left fields empty: %+v", got)
	}
	if got.Declared.RateSource != "catalog" || got.Observed.ProviderID != "" {
		t.Fatalf("apply filled the wrong fields: declared=%+v observed=%+v", got.Declared, got.Observed)
	}
	if string(body) != "# owner note\n" {
		t.Fatalf("apply lost the card body: %q", body)
	}
	if len(got.ChangeLog) != 1 || got.ChangeLog[0].Verb != "observe" || !strings.HasPrefix(got.ChangeLog[0].How, "catalog:t4g.small@") {
		t.Fatalf("change log = %+v, want one catalog provenance entry", got.ChangeLog)
	}

	// A declared rate is owner intent: apply must refuse before any write.
	declared := model.Card{ID: "owned", Name: "owned", Adapter: "aws",
		Declared: model.DeclaredFields{HourlyRate: "0.99"}}
	writeCatalogCard(t, root, "machines/owned.yaml", declared, "# owned\n")
	before, err := os.ReadFile(filepath.Join(root, "machines", "owned.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = runCommand(newCatalogApplyVerb(deps), "t4g.small", "owned.yaml")
	if refusalCode(err) != "catalog_value_declared" {
		t.Fatalf("declared-value refusal = %v (%q), want catalog_value_declared", err, refusalCode(err))
	}
	if writes != 1 {
		t.Fatalf("refused apply wrote %d time(s), want 1 (the successful case only)", writes)
	}
	after, err := os.ReadFile(filepath.Join(root, "machines", "owned.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("refused apply changed the declared-value card")
	}
}

func writeCatalogCard(t *testing.T, root, name string, card model.Card, body string) {
	t.Helper()
	front, err := yaml.Marshal(&card)
	if err != nil {
		t.Fatal(err)
	}
	data := append([]byte("---\n"), front...)
	data = append(data, []byte("---\n")...)
	data = append(data, body...)
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

type catalogCountingStore struct {
	root  string
	reads *int
}

func (s *catalogCountingStore) List() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(s.root, "machines"))
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			out = append(out, "machines/"+e.Name())
		}
	}
	return out, nil
}

func (s *catalogCountingStore) Read(name string) ([]byte, error) {
	(*s.reads)++
	return os.ReadFile(filepath.Join(s.root, filepath.FromSlash(name)))
}

// TestCatalogVerbFixLinesResolve checks the three new.go fix lines against
// the real command tree, so an error path cannot point at a missing verb.
func TestCatalogVerbFixLinesResolve(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "new.go", nil, 0)
	if err != nil {
		t.Fatalf("parse new.go: %v", err)
	}
	root := NewRootCmd(ioDiscard(), ioDiscard())
	found := 0
	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		value, err := strconvUnquote(lit.Value)
		if err != nil || !strings.Contains(value, "james catalog") {
			return true
		}
		found++
		words := strings.Fields(value)
		for i, word := range words {
			if word != "catalog" || i+1 >= len(words) {
				continue
			}
			verb := strings.Trim(words[i+1], "'\"")
			cmd, _, findErr := root.Find([]string{"catalog", verb})
			if findErr != nil || cmd == nil || cmd.Name() != verb {
				t.Errorf("fix line %q points at a missing catalog verb %q: %v", value, verb, findErr)
			}
		}
		return true
	})
	if found != 3 {
		t.Fatalf("new.go has %d catalog fix lines, want 3", found)
	}
}

func strconvUnquote(value string) (string, error) {
	return strconv.Unquote(value)
}

func ioDiscard() *bytes.Buffer { return &bytes.Buffer{} }

// TestCatalogGroupOnRoot pins the front door itself: one group, five verbs,
// --json only on the three payload verbs and help reachable from NewRootCmd.
func TestCatalogGroupOnRoot(t *testing.T) {
	root := NewRootCmd(ioDiscard(), ioDiscard())
	seen := 0
	for _, command := range root.Commands() {
		if command.Name() == "catalog" {
			seen++
		}
	}
	if seen != 1 {
		t.Fatalf("catalog appears %d time(s) on the root, want 1", seen)
	}
	group, _, err := root.Find([]string{"catalog"})
	if err != nil || group == nil {
		t.Fatalf("catalog is not reachable on the root: %v", err)
	}
	if group.Flags().Lookup("json") != nil {
		t.Fatal("the catalog group carries --json; only payload verbs do")
	}
	wantJSON := map[string]bool{"list": true, "show": true, "refresh": true}
	for _, name := range []string{"list", "show", "set-price", "refresh", "apply"} {
		verb, _, findErr := root.Find([]string{"catalog", name})
		if findErr != nil || verb == nil || verb.Name() != name {
			t.Fatalf("catalog %s is not reachable: %v", name, findErr)
		}
		if hasJSON := verb.Flags().Lookup("json") != nil; hasJSON != wantJSON[name] {
			t.Errorf("catalog %s --json = %v, want %v", name, hasJSON, wantJSON[name])
		}
	}
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"catalog", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatalf("james catalog --help: %v", err)
	}
	help := out.String()
	for _, name := range []string{"list", "show", "set-price", "refresh", "apply"} {
		if !strings.Contains(help, name) {
			t.Errorf("catalog help has no %q: %s", name, help)
		}
	}
	if strings.Contains(help, "url-or-path") {
		t.Fatalf("catalog help still advertises a URL source: %s", help)
	}
}
