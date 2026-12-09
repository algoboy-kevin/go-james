package cmd

import (
	"bytes"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/catalog"
	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/ids"
	"github.com/algoboy-kevin/go-james/internal/validate"
)

// runNew executes the new verb against a temp store and writes through the
// real no-clobber writer. Every path is under t.TempDir(), so no test writes
// to the real ~/.james/.
//
// Since JMS-78 an aws draft needs a named account, so this helper supplies the
// test profile "default" when a case names none: it is the shared entry point
// for cases that only need a valid card (two of its call sites — set_test.go
// and watch_test.go — are outside this card's write roots). A case about the
// account gate itself uses runNewRaw, which supplies nothing.
func runNew(t *testing.T, store string, args ...string) (stdout, stderr string, err error, plans []NewPlan) {
	return runNewWithCatalog(t, store, "", "", withTestAccount(args)...)
}

// withTestAccount prepends the account an aws draft requires when the case did
// not name one. Every other adapter is left exactly as the caller wrote it.
func withTestAccount(args []string) []string {
	draft := false
	for i, arg := range args {
		if arg == "--account" || strings.HasPrefix(arg, "--account=") {
			return args
		}
		if strings.HasPrefix(arg, "--adapter=aws") || (arg == "--adapter" && i+1 < len(args) && args[i+1] == "aws") {
			draft = true
		}
	}
	if !draft {
		return args
	}
	return append([]string{"--account", "default"}, args...)
}

// runNewWithCatalog injects both catalog paths so a spec test can pin the
// offline source while keeping every write under t.TempDir().
func runNewWithCatalog(t *testing.T, store, seedPath, userPath string, args ...string) (stdout, stderr string, err error, plans []NewPlan) {
	t.Helper()
	cmd := newNewVerbWithCatalog(store, listCardNames, func(p NewPlan) error {
		plans = append(plans, p)
		return createNoClobber(p.Path, p.Data)
	}, seedPath, userPath)
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(args)
	err = cmd.Execute()
	// Execute (exit.go) prints refusal text to stderr; the verb only returns
	// it, so a test that runs the verb must print it too.
	if err != nil {
		reportError(&errOut, err)
	}
	return out.String(), errOut.String(), err, plans
}

// newTestStore returns a store with its machines directory already present.
func newTestStore(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	store := filepath.Join(home, ".james")
	if err := os.MkdirAll(filepath.Join(store, ids.MachinesDir), 0o755); err != nil {
		t.Fatalf("create machines dir: %v", err)
	}
	return store
}

// seedCard writes one pre-existing card and returns its path.
func seedCard(t *testing.T, store, name, body string) string {
	t.Helper()
	path := filepath.Join(store, ids.MachinesDir, name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("seed %s: %v", name, err)
	}
	return path
}

// mustReadCard returns the bytes at path and fails the test if it is missing.
func mustReadCard(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}

// TestNewNextFreeId is the A10/A11 acceptance table: one card per run, the
// next free numeric id from the existing filenames, the D8 shape, and no ID
// reuse. Slug rules are pinned from the same titles.
func TestNewNextFreeId(t *testing.T) {
	tests := []struct {
		name     string
		seed     map[string]string
		adapter  string
		title    string
		wantID   string
		wantPath string
	}{
		{
			name:     "empty store",
			adapter:  "aws",
			title:    "prod web",
			wantID:   "aws-prod-web-1",
			wantPath: "aws-prod-web-1.yaml",
		},
		{
			name:    "next after the same machine",
			seed:    map[string]string{"aws-prod-web-1.yaml": "---\nid: aws-prod-web-1\n---\n"},
			adapter: "aws", title: "prod web",
			wantID: "aws-prod-web-2", wantPath: "aws-prod-web-2.yaml",
		},
		{
			name: "next after other adapters",
			seed: map[string]string{
				"aws-a-1.yaml":          "---\nid: aws-a-1\n---\n",
				"digitalocean-b-5.yaml": "---\nid: digitalocean-b-5\n---\n",
			},
			adapter:  "digitalocean",
			title:    "prod web",
			wantID:   "digitalocean-prod-web-6",
			wantPath: "digitalocean-prod-web-6.yaml",
		},
		{
			name:     "slug rules normalise the title",
			adapter:  "aws",
			title:    "  Prod   Web!! ",
			wantID:   "aws-prod-web-1",
			wantPath: "aws-prod-web-1.yaml",
		},
		{
			name:     "punctuation title becomes untitled",
			adapter:  "aws",
			title:    "!!!",
			wantID:   "aws-untitled-1",
			wantPath: "aws-untitled-1.yaml",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := newTestStore(t)
			for name, body := range tc.seed {
				seedCard(t, store, name, body)
			}
			stdout, _, err, plans := runNew(t, store, "--adapter", tc.adapter, tc.title)
			if err != nil {
				t.Fatalf("new: %v", err)
			}
			if len(plans) != 1 {
				t.Fatalf("write plans = %d, want 1", len(plans))
			}
			if plans[0].ID != tc.wantID {
				t.Fatalf("plan id = %q, want %q", plans[0].ID, tc.wantID)
			}
			if !strings.Contains(stdout, plans[0].Path) {
				t.Fatalf("stdout %q does not name %q", stdout, plans[0].Path)
			}

			path := filepath.Join(store, ids.MachinesDir, tc.wantPath)
			if _, err := os.Lstat(path); err != nil {
				t.Fatalf("new did not create %s: %v", path, err)
			}
			doc := frontMatter(t, path)
			if doc["id"] != tc.wantID {
				t.Fatalf("card id = %v, want %q", doc["id"], tc.wantID)
			}
			if doc["adapter"] != tc.adapter {
				t.Fatalf("card adapter = %v, want %q", doc["adapter"], tc.adapter)
			}
			if doc["name"] != strings.TrimSpace(tc.title) {
				t.Fatalf("card name = %v, want %q", doc["name"], tc.title)
			}
			declared, ok := doc["declared"].(map[string]any)
			if !ok || declared["rate_source"] != "manual" {
				t.Fatalf("card rate_source = %v, want manual", doc["declared"])
			}
			if got := findings(t, path); len(got) != 0 {
				t.Fatalf("new card fails validate: %v", got)
			}

			// Existing files keep their bytes and are not rewritten.
			for name, want := range tc.seed {
				if got := string(mustReadCard(t, filepath.Join(store, ids.MachinesDir, name))); got != want {
					t.Fatalf("seeded %s was rewritten: %q", name, got)
				}
			}
			assertNoTempFiles(t, store)
		})
	}
}

// frontMatter decodes the front matter of a rendered card.
func frontMatter(t *testing.T, path string) map[string]any {
	t.Helper()
	data := string(mustReadCard(t, path))
	const open = "---\n"
	if !strings.HasPrefix(data, open) {
		t.Fatalf("card %s does not start with front matter: %q", path, data)
	}
	rest := strings.TrimPrefix(data, open)
	end := strings.Index(rest, "\n---\n")
	if end < 0 {
		t.Fatalf("card %s has no closing front-matter marker: %q", path, data)
	}
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(rest[:end]), &doc); err != nil {
		t.Fatalf("decode card %s: %v", path, err)
	}
	return doc
}

// TestNewRefusals covers the three refusals the verb owns directly: an empty
// title, an unknown adapter and a missing store. Each refusal writes nothing.
func TestNewRefusals(t *testing.T) {
	tests := []struct {
		name     string
		store    func(t *testing.T) string
		args     []string
		wantCode string
	}{
		{
			name:     "empty title",
			store:    newTestStore,
			args:     []string{"--adapter", "aws", "   "},
			wantCode: "empty_title",
		},
		{
			name:     "unknown adapter",
			store:    newTestStore,
			args:     []string{"--adapter", "nope", "prod"},
			wantCode: "unknown_adapter",
		},
		{
			name: "missing store",
			store: func(t *testing.T) string {
				t.Helper()
				return t.TempDir()
			},
			args:     []string{"--adapter", "aws", "prod"},
			wantCode: "store_unusable",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := tc.store(t)
			before := map[string][]byte{}
			names, _ := filepath.Glob(filepath.Join(store, ids.MachinesDir, "*"))
			for _, name := range names {
				if data, err := os.ReadFile(name); err == nil {
					before[name] = data
				}
			}
			stdout, _, err, plans := runNew(t, store, tc.args...)
			if err == nil {
				t.Fatalf("new %v = nil error, stdout %q", tc.args, stdout)
			}
			if got := refusalCode(err); got != tc.wantCode {
				t.Fatalf("refusal code = %q, want %q (err %v)", got, tc.wantCode, err)
			}
			if len(plans) != 0 {
				t.Fatalf("a refusal reached the write sink: %+v", plans)
			}
			for path, want := range before {
				if got, err := os.ReadFile(path); err != nil || string(got) != string(want) {
					t.Fatalf("%s changed after refusal: %q, %v", path, got, err)
				}
			}
			assertNoTempFiles(t, store)
		})
	}
}

// TestNewVerbRefusesExistingCard proves the write path refuses an existing target
// instead of overwriting it, and that two different titles reserve two ids.
func TestNewVerbRefusesExistingCard(t *testing.T) {
	t.Run("existing target is refused", func(t *testing.T) {
		// The allocator counts every existing card, so a target file with a
		// trailing number would be counted and the id would move past it. The
		// path guard is what refuses a name the allocator does not count: a
		// directory at the next target path.
		store := newTestStore(t)
		seedCard(t, store, "aws-prod-web-1.yaml", "a lower id exists, so 2 is next\n")
		blocked := filepath.Join(store, ids.MachinesDir, "aws-prod-web-2.yaml")
		if err := os.MkdirAll(blocked, 0o755); err != nil {
			t.Fatalf("create blocked target: %v", err)
		}

		before, _ := filepath.Glob(filepath.Join(store, ids.MachinesDir, "*"))
		stdout, _, err, plans := runNew(t, store, "--adapter", "aws", "prod web")
		if err == nil {
			t.Fatalf("new over an existing target succeeded: %q", stdout)
		}
		if got := refusalCode(err); got != "path_exists" {
			t.Fatalf("refusal code = %q, want path_exists (err %v)", got, err)
		}
		if len(plans) != 0 {
			t.Fatalf("a refused write reached the sink: %+v", plans)
		}
		entries, err := os.ReadDir(blocked)
		if err != nil || len(entries) != 0 {
			t.Fatalf("blocked target changed: %v, %v", entries, err)
		}
		after, _ := filepath.Glob(filepath.Join(store, ids.MachinesDir, "*"))
		if len(before) != len(after) {
			t.Fatalf("refusal changed the card set: %v -> %v", before, after)
		}
		assertNoTempFiles(t, store)
	})

	t.Run("two titles keep two ids", func(t *testing.T) {
		store := newTestStore(t)
		stdout, _, err, _ := runNew(t, store, "--adapter", "aws", "first")
		if err != nil {
			t.Fatalf("first new: %v", err)
		}
		if !strings.Contains(stdout, "aws-first-1.yaml") {
			t.Fatalf("first new wrote %q", stdout)
		}
		stdout, _, err, _ = runNew(t, store, "--adapter", "aws", "second")
		if err != nil {
			t.Fatalf("second new: %v", err)
		}
		if !strings.Contains(stdout, "aws-second-2.yaml") {
			t.Fatalf("second new wrote %q, want id 2", stdout)
		}
		for _, name := range []string{"aws-first-1.yaml", "aws-second-2.yaml"} {
			if _, err := os.Lstat(filepath.Join(store, ids.MachinesDir, name)); err != nil {
				t.Fatalf("missing %s: %v", name, err)
			}
		}
		assertNoTempFiles(t, store)
	})

}

// TestNewDryRun previews the write without touching the store.
func TestNewDryRun(t *testing.T) {
	store := newTestStore(t)
	path := filepath.Join(store, ids.MachinesDir, "aws-dry-1.yaml")
	stdout, _, err, plans := runNew(t, store, "--adapter", "aws", "--dry-run", "dry")
	if err != nil {
		t.Fatalf("new --dry-run: %v", err)
	}
	if !strings.Contains(stdout, "would write") || !strings.Contains(stdout, path) {
		t.Fatalf("dry-run output %q does not name %q", stdout, path)
	}
	if len(plans) != 0 {
		t.Fatalf("dry-run reached the write sink: %+v", plans)
	}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("dry-run wrote %s (lstat err %v)", path, err)
	}
	assertNoTempFiles(t, store)
}

// TestNewUsageRejectsWrongArity checks the argument contract without touching
// the store.
func TestNewUsageRejectsWrongArity(t *testing.T) {
	for _, args := range [][]string{
		{"--adapter", "aws"},
		{"--adapter", "aws", "one", "two"},
	} {
		store := newTestStore(t)
		_, _, err, plans := runNew(t, store, args...)
		if err == nil {
			t.Fatalf("new %v = nil error", args)
		}
		if got := refusalCode(err); got != "usage" {
			t.Fatalf("new %v refusal code = %q, want usage", args, got)
		}
		if len(plans) != 0 {
			t.Fatalf("a usage refusal reached the sink: %+v", plans)
		}
	}
}

// refusalCode returns the finding code of a returned refusal.
func refusalCode(err error) string {
	var re *refusalError
	if errors.As(err, &re) {
		return re.Code
	}
	return ""
}

func findings(t *testing.T, path string) []string {
	t.Helper()
	out := make([]string, 0, len(validate.Files([]string{path})))
	for _, f := range validate.Files([]string{path}) {
		out = append(out, f.Code+":"+f.Field)
	}
	return out
}

func assertNoTempFiles(t *testing.T, store string) {
	t.Helper()
	leftovers, err := filepath.Glob(filepath.Join(store, ids.MachinesDir, ".james-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("temp files left behind: %v", leftovers)
	}
}

// assertNoProviderPath proves structurally that the new verb cannot call a
// provider: it neither imports the process seam nor names Refresh anywhere.
// The behavioural zero-call assertion lives in internal/catalog's fake-runner
// test; this one pins the command layer so the two cannot drift apart.
func assertNoProviderPath(t *testing.T) {
	t.Helper()
	src, err := os.ReadFile("new.go")
	if err != nil {
		t.Fatalf("read new.go: %v", err)
	}
	file, err := parser.ParseFile(token.NewFileSet(), "new.go", src, 0)
	if err != nil {
		t.Fatalf("parse new.go: %v", err)
	}
	for _, imp := range file.Imports {
		if strings.Contains(imp.Path.Value, "internal/runner") {
			t.Fatalf("new.go imports the process seam: %s", imp.Path.Value)
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if ok && sel.Sel.Name == "Refresh" {
			t.Fatalf("new.go calls Refresh: the draft path must stay offline")
		}
		return true
	})
}

// TestNewVerbWithSpecEnrichesDraft proves a known spec fills the draft's
// size and price fields entirely from the offline catalog. It deliberately
// leaves observed.provider_id empty: a spec id is not an instance id, and a
// draft with one would be read by the sync front door.
func TestNewVerbWithSpecEnrichesDraft(t *testing.T) {
	cat, err := catalog.LoadEmbedded("")
	if err != nil {
		t.Fatalf("load embedded catalog: %v", err)
	}
	entry, ok := cat.Get("t4g.small")
	if !ok {
		t.Fatal("embedded catalog has no t4g.small spec")
	}
	price, ok := entry.Price(catalog.DefaultRegion)
	if !ok {
		t.Fatal("t4g.small has no default-region price")
	}

	store := newTestStore(t)
	_, _, err, plans := runNewWithCatalog(t, store, "", "",
		"--adapter", "aws", "--account", "default", "--spec", "t4g.small", "prod web")
	if err != nil {
		t.Fatalf("new --spec: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("write plans = %d, want 1", len(plans))
	}
	doc := frontMatter(t, plans[0].Path)
	observed, ok := doc["observed"].(map[string]any)
	if !ok {
		t.Fatalf("observed = %v", doc["observed"])
	}
	if observed["provider_id"] != "" {
		t.Fatalf("provider_id = %v, want empty: a catalog spec id is not an instance id", observed["provider_id"])
	}
	if observed["size"] != entry.InstanceType {
		t.Fatalf("size = %v, want %q", observed["size"], entry.InstanceType)
	}
	specs, ok := observed["specs"].(string)
	if !ok {
		t.Fatalf("specs = %v", observed["specs"])
	}
	for _, want := range []string{"2 vCPU", "2048 MB", "arm64"} {
		if !strings.Contains(specs, want) {
			t.Fatalf("specs %q does not contain %q", specs, want)
		}
	}
	declared, ok := doc["declared"].(map[string]any)
	if !ok {
		t.Fatalf("declared = %v", doc["declared"])
	}
	if declared["rate_source"] != "catalog" {
		t.Fatalf("rate_source = %v, want catalog", declared["rate_source"])
	}
	wantRate := strconv.FormatFloat(price.Hour, 'f', -1, 64)
	if declared["hourly_rate"] != wantRate {
		t.Fatalf("hourly_rate = %v, want %q", declared["hourly_rate"], wantRate)
	}
	changes, ok := doc["change_log"].([]any)
	if !ok || len(changes) != 1 {
		t.Fatalf("change_log = %v, want one provenance entry", doc["change_log"])
	}
	change, _ := changes[0].(map[string]any)
	if how, _ := change["how"].(string); how != "james catalog show t4g.small" {
		t.Fatalf("change how = %q, want the catalog show command", how)
	}
	if got := findings(t, plans[0].Path); len(got) != 0 {
		t.Fatalf("enriched card fails validate: %v", got)
	}
	assertNoTempFiles(t, store)
	assertNoProviderPath(t)
}

// TestNewVerbWithSpecCheckIsClean is the end-to-end guard for the seeded
// provenance: a card built by `james new --spec` must pass the whole check
// gate, not only the schema and ownership pass validate.Files runs. gates.Check
// is that full set, including the evidence resolver that refuses a synthesized
// catalog id and price-date how, so a how the gate refuses shows up here.
func TestNewVerbWithSpecCheckIsClean(t *testing.T) {
	store := newTestStore(t)
	_, _, err, plans := runNewWithCatalog(t, store, "", "",
		"--adapter", "aws", "--account", "default", "--spec", "t4g.small", "clean card")
	if err != nil {
		t.Fatalf("new --spec: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("write plans = %d, want 1", len(plans))
	}
	res := gates.Check(gates.Options{Store: dirCheckStore{root: store}})
	if res.Err != nil {
		t.Fatalf("check could not run: %v", res.Err)
	}
	if len(res.Findings) != 0 {
		t.Fatalf("freshly created card fails check: %v", res.Findings)
	}
}

// TestNewVerbWithSpecUnknownRefuses pins the stable refusal and the no-write
// guarantee for an unknown catalog id.
func TestNewVerbWithSpecUnknownRefuses(t *testing.T) {
	store := newTestStore(t)
	_, stderr, err, plans := runNewWithCatalog(t, store, "", "",
		"--adapter", "aws", "--account", "default", "--spec", "definitely.not.a.spec", "prod web")
	if err == nil {
		t.Fatal("unknown spec was accepted")
	}
	if got := refusalCode(err); got != "unknown_spec" {
		t.Fatalf("refusal code = %q, want unknown_spec (err %v)", got, err)
	}
	if !strings.Contains(stderr, "james catalog list") {
		t.Fatalf("refusal has no fix line: %q", stderr)
	}
	if !strings.Contains(stderr, "t4g.small") {
		t.Fatalf("refusal does not list known ids: %q", stderr)
	}
	if len(plans) != 0 {
		t.Fatalf("a refused spec reached the sink: %+v", plans)
	}
	names, _ := filepath.Glob(filepath.Join(store, ids.MachinesDir, "*"))
	if len(names) != 0 {
		t.Fatalf("refusal wrote cards: %v", names)
	}
	assertNoTempFiles(t, store)
	assertNoProviderPath(t)
}

// TestNewVerbWithSpecMissingPriceRefuses proves a missing regional price is a
// clear refusal, not a silently blank rate on the draft.
func TestNewVerbWithSpecMissingPriceRefuses(t *testing.T) {
	store := newTestStore(t)
	_, _, err, plans := runNewWithCatalog(t, store, "", "",
		"--adapter", "aws", "--account", "default", "--spec", "t4g.small", "--region", "no-such-region", "prod web")
	if err == nil {
		t.Fatal("missing regional price was accepted")
	}
	if got := refusalCode(err); got != "catalog_price_missing" {
		t.Fatalf("refusal code = %q, want catalog_price_missing (err %v)", got, err)
	}
	if len(plans) != 0 {
		t.Fatalf("a refused enrichment reached the sink: %+v", plans)
	}
	assertNoProviderPath(t)
}

// TestNewVerbWithoutSpecUnchanged proves the original path never touches the
// catalog: the injected seed and user paths point nowhere, yet new succeeds.
func TestNewVerbWithoutSpecUnchanged(t *testing.T) {
	store := newTestStore(t)
	_, _, err, plans := runNewWithCatalog(t, store,
		filepath.Join(store, "absent-seed.json"), filepath.Join(store, "absent-user.json"),
		"--adapter", "aws", "--account", "default", "plain")
	if err != nil {
		t.Fatalf("new without --spec: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("write plans = %d, want 1", len(plans))
	}
	doc := frontMatter(t, plans[0].Path)
	observed, _ := doc["observed"].(map[string]any)
	if observed["provider_id"] != "" || observed["size"] != "" || observed["specs"] != "" {
		t.Fatalf("draft without --spec was enriched: %v", observed)
	}
	declared, _ := doc["declared"].(map[string]any)
	if declared["rate_source"] != "manual" {
		t.Fatalf("rate_source = %v, want manual", declared["rate_source"])
	}
	if got := findings(t, plans[0].Path); len(got) != 0 {
		t.Fatalf("plain card fails validate: %v", got)
	}
	assertNoTempFiles(t, store)
	assertNoProviderPath(t)
}

// --- JMS-78: scope is written once, at creation ---------------------------

// runNewRaw executes the verb with exactly the flags the case passes: no
// account is supplied for it, so a refusal case proves what the verb itself
// requires rather than what a helper defaulted.
func runNewRaw(t *testing.T, store string, args ...string) (string, error, []NewPlan) {
	t.Helper()
	var plans []NewPlan
	cmd := newNewVerbWithCatalog(store, listCardNames, func(p NewPlan) error {
		plans = append(plans, p)
		return createNoClobber(p.Path, p.Data)
	}, "", "")
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(args)
	err := cmd.Execute()
	if err != nil {
		reportError(&errOut, err)
	}
	return out.String(), err, plans
}

// TestNewWritesScopeOnce proves E-2's first arm: --account and --region become
// the card's creation-only scope, and a scoped card still validates clean.
func TestNewWritesScopeOnce(t *testing.T) {
	store := newTestStore(t)
	_, err, plans := runNewRaw(t, store,
		"--adapter", "aws", "--account", "prod-profile", "--region", "eu-west-1", "prod web")
	if err != nil {
		t.Fatalf("new --account --region: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("write plans = %d, want 1", len(plans))
	}
	raw := string(mustReadCard(t, plans[0].Path))
	if !strings.Contains(raw, "scope:") {
		t.Fatalf("card carries no scope block:\n%s", raw)
	}
	doc := frontMatter(t, plans[0].Path)
	scope, ok := doc["scope"].(map[string]any)
	if !ok {
		t.Fatalf("card scope = %v, want one scope block", doc["scope"])
	}
	if scope["account"] != "prod-profile" || scope["region"] != "eu-west-1" {
		t.Fatalf("scope = %v, want account prod-profile in eu-west-1", scope)
	}
	if got := findings(t, plans[0].Path); len(got) != 0 {
		t.Fatalf("scoped card fails validate: %v", got)
	}
	assertNoTempFiles(t, store)
}

// TestNewScopeFlagContracts pins the E-2 surface: --account exists, --region's
// help text says it now sets both the catalog-price region and the card's
// lifecycle scope, and the account refusal reuses the adapter's stable code.
func TestNewScopeFlagContracts(t *testing.T) {
	cmd := newNewVerbWithCatalog(t.TempDir(), listCardNames, nil, "", "")
	if cmd.Flags().Lookup("account") == nil {
		t.Fatal("new has no --account flag")
	}
	usage := cmd.Flags().Lookup("region").Usage
	for _, want := range []string{"scope", "catalog"} {
		if !strings.Contains(usage, want) {
			t.Fatalf("--region help %q does not name %q", usage, want)
		}
	}
	if got, want := secretScopeCode, adapter.SecretValueCode; got != want {
		t.Fatalf("secret refusal code = %q, want the adapter's stable %q", got, want)
	}
}

// TestNewRefusesAScopeItCannotName is the no-guess gate: an aws draft with no
// no region, or a credential-shaped account is refused with a stable
// code and writes nothing.
func TestNewRefusesAScopeItCannotName(t *testing.T) {
	tests := []struct {
		name string
		args []string
		code string
	}{
		{"empty region", []string{"--adapter", "aws", "--account", "prod-profile", "--region", "", "prod web"}, regionRequiredCode},
		{"secret-shaped account", []string{"--adapter", "aws", "--account", "AKIAIOSFODNN7EXAMPLE", "prod web"}, secretScopeCode},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := newTestStore(t)
			_, err, plans := runNewRaw(t, store, tc.args...)
			if err == nil {
				t.Fatalf("new %v = nil error; want %q", tc.args, tc.code)
			}
			if got := refusalCode(err); got != tc.code {
				t.Fatalf("refusal code = %q, want %q (err %v)", got, tc.code, err)
			}
			if len(plans) != 0 {
				t.Fatalf("a refused draft reached the write sink: %+v", plans)
			}
			names, _ := filepath.Glob(filepath.Join(store, ids.MachinesDir, "*"))
			if len(names) != 0 {
				t.Fatalf("a refused draft wrote %v", names)
			}
			assertNoTempFiles(t, store)
		})
	}
}

// TestNewResolvesDefaultAccountIntoScope proves that omitting --account is not
// a refusal: the documented resolver supplies the account and the card records
// the resolved value once, so billed verbs never need it retyped.
func TestNewResolvesDefaultAccountIntoScope(t *testing.T) {
	store := newTestStore(t)
	_, err, plans := runNewRaw(t, store, "--adapter", "aws", "prod web")
	if err != nil {
		t.Fatalf("new without --account: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("write plans = %d, want 1", len(plans))
	}
	doc := frontMatter(t, plans[0].Path)
	scope, ok := doc["scope"].(map[string]any)
	if !ok {
		t.Fatalf("card scope = %v, want one scope block", doc["scope"])
	}
	if scope["account"] != "default" || scope["region"] == "" {
		t.Fatalf("scope = %v, want resolved account 'default' and a non-empty region", scope)
	}
}

// TestNewHelpDoesNotClaimToCreateAMachine pins R42.1: the help must describe
// scaffolding a card, not creating a machine. The forbidden list is the
// contract — a help line that claims to provision, start or launch an
// instance fails even inside a negation, because a reader scans for the
// machine claim, not for the grammar around it.
func TestNewHelpDoesNotClaimToCreateAMachine(t *testing.T) {
	cmd := newNewVerbWithCatalog(t.TempDir(), listCardNames, nil, "", "")
	cmd.InitDefaultHelpFlag()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	if err := cmd.Help(); err != nil {
		t.Fatalf("help: %v", err)
	}
	help := out.String()
	for _, want := range []string{"scaffold one card for a machine", "print the exact provider command"} {
		if !strings.Contains(help, want) {
			t.Fatalf("new --help does not contain %q:\n%s", want, help)
		}
	}
	lower := strings.ToLower(help)
	for _, forbidden := range []string{"create", "provision", "start an instance", "launch an instance"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("new --help claims %q (a machine-creating verb):\n%s", forbidden, help)
		}
	}
}

// TestNewPrintsTheRealProvisioningNextStep pins R42.2: after a successful new
// the printed next step names the verbs that exist and the field that records
// the instance. It asserts the shipped verbs rather than a guess: 'set' refuses
// provider_id because it is an observed field, so the step uses 'observe',
// which owns it, and 'sync'/'adopt' are the two paths the requirement names.
func TestNewPrintsTheRealProvisioningNextStep(t *testing.T) {
	store := newTestStore(t)
	stdout, _, err, plans := runNew(t, store, "--adapter", "aws", "--account", "default", "next step")
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("write plans = %d, want 1", len(plans))
	}
	id := plans[0].ID
	for _, want := range []string{
		"james observe " + id + " provider_id=<instance-id>",
		"james sync",
		"james adopt <provider-id>",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout %q does not print the next step %q", stdout, want)
		}
	}
	// The next step is output only: the card keeps its shape, gains no
	// provider_id and no change_log entry for it.
	raw := string(mustReadCard(t, plans[0].Path))
	if strings.Contains(raw, "james sync") {
		t.Fatalf("the next step leaked into the card:\n%s", raw)
	}
	doc := frontMatter(t, plans[0].Path)
	observed, _ := doc["observed"].(map[string]any)
	if observed["provider_id"] != "" {
		t.Fatalf("new wrote observed.provider_id = %v", observed["provider_id"])
	}
	if got := findings(t, plans[0].Path); len(got) != 0 {
		t.Fatalf("card after the new next-step print fails validate: %v", got)
	}
}
