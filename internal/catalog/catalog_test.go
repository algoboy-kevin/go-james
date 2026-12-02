package catalog

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/algoboy-kevin/go-james/internal/runner"
)

// specBody is one complete, valid spec used to build strict-validation
// fixtures. Keeping one body makes each mutation isolate exactly one rule.
func specBody(id string) string {
	return fmt.Sprintf(`{"id":%q,"instance_type":%q,"provider":"aws","arch":"arm64","vcpu":2,"ram_mb":2048,"date":"2026-12-01","prices":{"us-east-1":{"hour":0.01,"day":0.24,"source":"test","date":"2026-12-01"}}}`, id, id)
}

func documentWith(body string) string {
	return `{"schema_version":"1.0","source":"test","specs":{"t4g.small":` + body + `}}`
}

func writeTemp(t *testing.T, dir, name, data string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

// TestSeedLoadsAndValidates proves the shipped seed is a valid versioned
// catalog with the breadth R30 needs: >= 8 specs, >= 2 families, and an older
// type alongside a current one.
func TestSeedLoadsAndValidates(t *testing.T) {
	cat, err := Load("specs.json", "")
	if err != nil {
		t.Fatalf("load seed: %v", err)
	}
	if err := cat.Validate(); err != nil {
		t.Fatalf("validate seed: %v", err)
	}
	if cat.SchemaVersion != SchemaVersion {
		t.Fatalf("schema_version = %q, want %q", cat.SchemaVersion, SchemaVersion)
	}
	if cat.Overlay {
		t.Fatal("seed-only load marked as overlay")
	}
	if got := len(cat.Specs); got < 8 {
		t.Fatalf("seed has %d specs, want at least 8", got)
	}
	families := map[string]bool{}
	for id := range cat.Specs {
		families[strings.SplitN(id, ".", 2)[0]] = true
	}
	if len(families) < 2 {
		t.Fatalf("seed has %d families, want at least 2: %v", len(families), families)
	}
	for _, older := range []string{"t3.micro", "m5.large"} {
		if _, ok := cat.Get(older); !ok {
			t.Fatalf("seed is missing older type %q", older)
		}
	}
	for _, id := range cat.KnownIDs() {
		e, _ := cat.Get(id)
		p, ok := e.Price(DefaultRegion)
		if !ok || p.Source == "" || p.Hour <= 0 || p.Day <= 0 {
			t.Fatalf("spec %q has unusable price %+v", id, p)
		}
	}

	fromBytes, err := LoadBytes(EmbeddedSeed(), nil)
	if err != nil {
		t.Fatalf("load embedded seed: %v", err)
	}
	if !reflect.DeepEqual(fromBytes.Specs, cat.Specs) {
		t.Fatal("embedded seed differs from the on-disk seed")
	}
}

// TestStrictValidation makes each strict rule fail on its own, with an error
// that names the offending field (and, where relevant, the spec id).
func TestStrictValidation(t *testing.T) {
	base := specBody("t4g.small")
	tests := []struct {
		name string
		doc  string
		want string
	}{
		{"unknown schema version", strings.Replace(documentWith(base), `"schema_version":"1.0"`, `"schema_version":"2.0"`, 1), "schema_version"},
		{"non-string schema version", strings.Replace(documentWith(base), `"schema_version":"1.0"`, `"schema_version":1`, 1), "schema_version"},
		{"unknown key", documentWith(strings.Replace(base, `"provider":"aws"`, `"provider":"aws","bogus":true`, 1)), "bogus"},
		{"missing vcpu", documentWith(strings.Replace(base, `"vcpu":2,`, "", 1)), "vcpu"},
		{"negative price", documentWith(strings.Replace(base, `"hour":0.01`, `"hour":-0.01`, 1)), "hour"},
		{"id does not match key", documentWith(specBody("t4g.other")), "id"},
		{
			"duplicate spec id",
			`{"schema_version":"1.0","specs":{"t4g.small":` + base + `,"t4g.small":` + base + `}}`,
			"duplicate key",
		},
		{"duplicate price region", documentWith(strings.Replace(base, `"hour":0.01`, `"hour":0.01,"hour":0.02`, 1)), "duplicate key"},
		{"no specs", `{"schema_version":"1.0","specs":{}}`, "specs"},
		{"bad date", documentWith(strings.Replace(base, `"date":"2026-12-01"`, `"date":"12/01/2026"`, 1)), "date"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadBytes([]byte(tc.doc), nil)
			if err == nil {
				t.Fatalf("accepted invalid catalog: %s", tc.doc)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not name %q", err, tc.want)
			}
		})
	}
}

// TestUserOverlay proves the merge is deep and per-region: one overridden
// field leaves the rest of the entry intact, overlay prices win by region,
// and an absent or malformed user file follows the load contract.
func TestUserOverlay(t *testing.T) {
	dir := t.TempDir()
	seed := `{"schema_version":"1.0","source":"seed","specs":{"t4g.small":` + specBody("t4g.small") + `,"m6i.large":` + specBody("m6i.large") + `}}`
	seedPath := writeTemp(t, dir, "seed.json", seed)

	cat, err := Load(seedPath, filepath.Join(dir, "absent.json"))
	if err != nil {
		t.Fatalf("missing overlay must not fail: %v", err)
	}
	if cat.Overlay || cat.Source != "seed" {
		t.Fatalf("seed-only load: overlay=%v source=%q", cat.Overlay, cat.Source)
	}

	overridden := strings.Replace(specBody("t4g.small"), `"vcpu":2`, `"vcpu":8`, 1)
	overridden = strings.Replace(overridden, `"day":0.24`, `"day":0.48`, 1)
	overridden = strings.Replace(overridden, `"source":"test"`, `"source":"owner"`, 1)
	user := `{"schema_version":"1.0","source":"owner-file","overlay":true,"specs":{"t4g.small":` + overridden + `}}`
	userPath := writeTemp(t, dir, "user.json", user)

	cat, err = Load(seedPath, userPath)
	if err != nil {
		t.Fatalf("load overlay: %v", err)
	}
	if !cat.Overlay || cat.Source != "owner-file" {
		t.Fatalf("merged overlay=%v source=%q", cat.Overlay, cat.Source)
	}
	got, ok := cat.Get("t4g.small")
	if !ok {
		t.Fatal("t4g.small lost in merge")
	}
	if got.VCPU != 8 || got.RAMMB != 2048 || got.Arch != "arm64" {
		t.Fatalf("overlay did not preserve untouched fields: %+v", got)
	}
	p, _ := got.Price(DefaultRegion)
	if p.Hour != 0.01 || p.Day != 0.48 || p.Source != "owner" {
		t.Fatalf("overlay price merge wrong: %+v", p)
	}
	other, ok := cat.Get("m6i.large")
	if !ok || other.VCPU != 2 {
		t.Fatalf("untouched spec changed: %+v", other)
	}

	badPath := writeTemp(t, dir, "bad.json", `{"schema_version":"1.0","specs":{`)
	if _, err := Load(seedPath, badPath); err == nil {
		t.Fatal("malformed user overlay was accepted")
	}
}

// TestListGetSetPrice covers the offline read/write surface and its refusals.
func TestListGetSetPrice(t *testing.T) {
	cat, err := LoadEmbedded("")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got := len(cat.List("")); got != len(cat.Specs) {
		t.Fatalf("List(\"\") = %d, want %d", got, len(cat.Specs))
	}
	if got := len(cat.List("aws")); got != len(cat.Specs) {
		t.Fatalf("List(aws) = %d, want %d", got, len(cat.Specs))
	}
	if got := len(cat.List("t4g")); got != 4 {
		t.Fatalf("List(t4g) = %d, want 4", got)
	}
	if got := len(cat.List("absent-family")); got != 0 {
		t.Fatalf("List(absent) = %d, want 0", got)
	}
	if _, ok := cat.Get("no.such.spec"); ok {
		t.Fatal("Get returned a missing spec")
	}
	before, _ := cat.Price("t4g.small", DefaultRegion)
	if err := cat.SetPrice("t4g.small", 0.05); err != nil {
		t.Fatalf("SetPrice: %v", err)
	}
	after, _ := cat.Price("t4g.small", wildcardRegion)
	if after.Hour != 0.05 || math.Abs(after.Day-1.2) > 1e-9 {
		t.Fatalf("SetPrice result = %+v, want hour 0.05 day 1.2", after)
	}
	regional, _ := cat.Price("t4g.small", DefaultRegion)
	if regional != before {
		t.Fatalf("SetPrice rewrote the regional price: %+v -> %+v", before, regional)
	}
	for _, tc := range []struct {
		id    string
		price float64
		code  string
	}{
		{"t4g.small", -1, "invalid_price"},
		{"t4g.small", 0, "invalid_price"},
		{"no.such.spec", 1, "unknown_spec"},
	} {
		err := cat.SetPrice(tc.id, tc.price)
		var ce *Error
		if !errors.As(err, &ce) || ce.Code != tc.code {
			t.Fatalf("SetPrice(%q,%v) = %v, want code %q", tc.id, tc.price, err, tc.code)
		}
	}
}

// countingRunner is the sole provider double. It records every invocation
// so the zero-call contract is an assertion, not a comment.
type countingRunner struct {
	calls  int
	inv    runner.Invocation
	result runner.Result
	err    error
}

func (f *countingRunner) Run(_ context.Context, inv runner.Invocation) (runner.Result, error) {
	f.calls++
	f.inv = inv
	return f.result, f.err
}

// TestRefreshIsTheOnlyProviderPath first drives every read/merge/enrich path
// and asserts zero runner calls, then calls Refresh and asserts the exact
// argv, program literal and timeout.
func TestRefreshIsTheOnlyProviderPath(t *testing.T) {
	dir := t.TempDir()
	seedPath := writeTemp(t, dir, "seed.json", string(EmbeddedSeed()))
	userPath := filepath.Join(dir, "user.json")
	refreshed := `{"schema_version":"1.0","source":"owner-refresh","refresh_at":"2026-12-02","specs":{"t4g.small":{"id":"t4g.small","instance_type":"t4g.small","provider":"aws","arch":"arm64","vcpu":8,"ram_mb":2048,"date":"2026-12-02","prices":{"us-east-1":{"hour":0.03,"day":0.72,"source":"owner-refresh","date":"2026-12-02"}}}}}`
	fake := &countingRunner{result: runner.Result{Stdout: []byte(refreshed)}}

	if _, err := Load(seedPath, userPath); err != nil {
		t.Fatalf("Load: %v", err)
	}
	merged, err := Apply(seedPath, userPath)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	merged.List("aws")
	merged.Get("t4g.small")
	if err := merged.SetPrice("t4g.small", 0.02); err != nil {
		t.Fatalf("SetPrice: %v", err)
	}
	entry, _ := merged.Get("t4g.small")
	if _, err := Enrich(map[string]string{}, entry, DefaultRegion); err != nil {
		t.Fatalf("Enrich: %v", err)
	}
	if fake.calls != 0 {
		t.Fatalf("offline paths called the runner %d times, want 0", fake.calls)
	}

	cat, err := Refresh(context.Background(), fake)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if fake.calls != 1 {
		t.Fatalf("runner calls = %d, want 1", fake.calls)
	}
	if fake.inv.Program != "aws" {
		t.Fatalf("Program = %q, want aws", fake.inv.Program)
	}
	if want := RefreshArgs(); !reflect.DeepEqual(fake.inv.Args, want) {
		t.Fatalf("Args = %v, want %v", fake.inv.Args, want)
	}
	if fake.inv.Timeout != 60*time.Second {
		t.Fatalf("Timeout = %v, want 60s", fake.inv.Timeout)
	}
	got, ok := cat.Get("t4g.small")
	if !ok || got.VCPU != 8 {
		t.Fatalf("refreshed spec was not merged: %+v", got)
	}
	p, _ := got.Price(DefaultRegion)
	if p.Hour != 0.03 || p.Source != "owner-refresh" {
		t.Fatalf("refreshed price was not merged: %+v", p)
	}
	if cat.Source != "owner-refresh" || cat.RefreshAt != "2026-12-02" {
		t.Fatalf("provenance lost: source=%q refresh_at=%q", cat.Source, cat.RefreshAt)
	}
	if _, ok := cat.Get("m6i.large"); !ok {
		t.Fatal("refresh dropped an untouched seed spec")
	}
}

func TestRefreshRefusesFailedProvider(t *testing.T) {
	fake := &countingRunner{result: runner.Result{RC: 1, Stderr: []byte("AccessDenied")}}
	if _, err := Refresh(context.Background(), fake); err == nil || !strings.Contains(err.Error(), "AccessDenied") {
		t.Fatalf("failed provider was not surfaced: %v", err)
	}
	if fake.calls != 1 {
		t.Fatalf("runner calls = %d, want 1", fake.calls)
	}
}

// TestEnrich is the provenance carrier: draft facts come from the entry and
// a missing regional price is a refusal with a fix line, not a blank card.
func TestEnrich(t *testing.T) {
	cat, err := LoadEmbedded("")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	entry, _ := cat.Get("t4g.small")
	fields, err := Enrich(map[string]string{}, entry, DefaultRegion)
	if err != nil {
		t.Fatalf("enrich: %v", err)
	}
	if fields["provider_id"] != entry.ID || fields["size"] != entry.InstanceType {
		t.Fatalf("identity fields = %v", fields)
	}
	for _, want := range []string{"2 vCPU", "2048 MB", "arm64"} {
		if !strings.Contains(fields["specs"], want) {
			t.Fatalf("specs %q does not contain %q", fields["specs"], want)
		}
	}
	price, _ := entry.Price(DefaultRegion)
	if fields["hourly_rate"] != fmt.Sprintf("%v", price.Hour) || fields["rate_source"] != "catalog" {
		t.Fatalf("rate fields = %v", fields)
	}
	if !strings.Contains(fields["how"], "catalog:t4g.small@") {
		t.Fatalf("how = %q, want catalog provenance", fields["how"])
	}

	_, err = Enrich(map[string]string{}, entry, "no-such-region")
	var ce *Error
	if !errors.As(err, &ce) || ce.Code != "catalog_price_missing" || !strings.Contains(ce.Fix, "set-price") {
		t.Fatalf("missing price refusal = %v, want catalog_price_missing with fix line", err)
	}
}
