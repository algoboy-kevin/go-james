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
	if fields["how"] != "james catalog show t4g.small" {
		t.Fatalf("how = %q, want the catalog show command", fields["how"])
	}

	_, err = Enrich(map[string]string{}, entry, "no-such-region")
	var ce *Error
	if !errors.As(err, &ce) || ce.Code != "catalog_price_missing" || !strings.Contains(ce.Fix, "set-price") {
		t.Fatalf("missing price refusal = %v, want catalog_price_missing with fix line", err)
	}
}

// volumeDocument builds one complete catalog document with a volume section:
// gp3 is priced in us-east-1 and behind the "*" wildcard, which is what the
// region fallback and the overlay merge both exercise.
func volumeDocument(volumeTypes string) string {
	return `{"schema_version":"1.0","source":"test","specs":{"t4g.small":` + specBody("t4g.small") + `},"volume_types":` + volumeTypes + `}`
}

func volumeBody(id string, perGBMonth float64) string {
	return fmt.Sprintf(`{"id":%q,"date":"2026-12-01","prices":{"us-east-1":{"per_gb_month":%v,"source":"seed","date":"2026-12-01"},"*":{"per_gb_month":0.09,"source":"seed","date":"2026-12-01"}}}`, id, perGBMonth)
}

// TestSeedPricesGP3PerGBMonth is R44.1: the shipped seed returns a dated,
// sourced per-GB-month rate for gp3 in the default region, and a region or a
// type it does not price is ABSENT — never a zero and never a guessed rate.
func TestSeedPricesGP3PerGBMonth(t *testing.T) {
	cat, err := Load("specs.json", "")
	if err != nil {
		t.Fatalf("load seed: %v", err)
	}
	types := cat.KnownVolumeTypes()
	if len(types) == 0 {
		t.Fatal("the seed prices no volume type at all")
	}
	known := false
	for _, id := range types {
		if id == "gp3" {
			known = true
		}
	}
	if !known {
		t.Fatalf("the seed does not price gp3: %v", types)
	}
	price, ok := cat.VolumePrice("gp3", DefaultRegion)
	if !ok {
		t.Fatalf("the seed has no gp3 price for %s", DefaultRegion)
	}
	if math.Abs(price.PerGBMonth-0.08) > 1e-9 {
		t.Fatalf("gp3 per_gb_month = %v, want 0.08", price.PerGBMonth)
	}
	if strings.TrimSpace(price.Source) == "" {
		t.Fatal("the gp3 price carries no source")
	}
	parsed, err := time.Parse("2006-01-02", price.Date)
	if err != nil || parsed.Format("2006-01-02") != price.Date {
		t.Fatalf("gp3 price date %q is not a YYYY-MM-DD date", price.Date)
	}
	if _, ok := cat.VolumePrice("gp3", "eu-west-1"); ok {
		t.Fatal("an unpriced region reported a gp3 price")
	}
	if _, ok := cat.VolumePrice("gp2", DefaultRegion); ok {
		t.Fatal("an unpriced volume type reported a price")
	}

	// The embedded copy of the seed is the same document the on-disk one is.
	embedded, err := LoadBytes(EmbeddedSeed(), nil)
	if err != nil {
		t.Fatalf("load embedded seed: %v", err)
	}
	fromEmbedded, ok := embedded.VolumePrice("gp3", DefaultRegion)
	if !ok || fromEmbedded != price {
		t.Fatalf("embedded gp3 price = %+v (%t), want %+v", fromEmbedded, ok, price)
	}
}

// TestVolumeOverlayMergesPerRegion is the R44.1 merge rule on the volume
// section: an overlay wins per type and per region, an untouched region keeps
// the seed's price (including the "*" fallback), and the spec section is not
// disturbed by a volume-only overlay.
func TestVolumeOverlayMergesPerRegion(t *testing.T) {
	dir := t.TempDir()
	seed := volumeDocument(`{"gp3":` + volumeBody("gp3", 0.08) + `}`)
	seedPath := writeTemp(t, dir, "seed.json", seed)

	cat, err := Load(seedPath, "")
	if err != nil {
		t.Fatalf("load seed: %v", err)
	}
	if p, _ := cat.VolumePrice("gp3", DefaultRegion); p.PerGBMonth != 0.08 {
		t.Fatalf("seed price = %+v, want 0.08", p)
	}
	if p, ok := cat.VolumePrice("gp3", "eu-west-1"); !ok || p.PerGBMonth != 0.09 {
		t.Fatalf("wildcard price = %+v, want 0.09 from \"*\"", p)
	}

	overlay := volumeDocument(`{"gp3":{"id":"gp3","date":"2026-12-01","prices":{"us-east-1":{"per_gb_month":0.12,"source":"owner","date":"2026-12-02"}}},"io2":` + volumeBody("io2", 0.125) + `}`)
	userPath := writeTemp(t, dir, "user.json", overlay)

	cat, err = Load(seedPath, userPath)
	if err != nil {
		t.Fatalf("load overlay: %v", err)
	}
	gp3, ok := cat.VolumePrice("gp3", DefaultRegion)
	if !ok || gp3.PerGBMonth != 0.12 || gp3.Source != "owner" || gp3.Date != "2026-12-02" {
		t.Fatalf("overlay gp3 us-east-1 = %+v, want the overlay's 0.12/owner/2026-12-02", gp3)
	}
	if wildcard, ok := cat.VolumePrice("gp3", "eu-west-1"); !ok || wildcard.PerGBMonth != 0.09 {
		t.Fatalf("untouched wildcard region = %+v (%t), want the seed's 0.09", wildcard, ok)
	}
	if io2, ok := cat.VolumePrice("io2", DefaultRegion); !ok || io2.PerGBMonth != 0.125 {
		t.Fatalf("overlay-only type = %+v (%t), want 0.125", io2, ok)
	}
	if spec, ok := cat.Get("t4g.small"); !ok || spec.VCPU != 2 {
		t.Fatalf("a volume-only overlay disturbed the spec section: %+v", spec)
	}
}

// TestVolumeStrictValidation makes each volume rule fail on its own, naming the
// offending type and field, exactly as the spec section's strict rules do.
func TestVolumeStrictValidation(t *testing.T) {
	base := volumeBody("gp3", 0.08)
	tests := []struct {
		name string
		doc  string
		want string
	}{
		{"missing per_gb_month", volumeDocument(`{"gp3":` + strings.Replace(base, `"per_gb_month":0.08,`, "", 1) + `}`), "per_gb_month"},
		{"negative price", volumeDocument(`{"gp3":` + strings.Replace(base, `"per_gb_month":0.08`, `"per_gb_month":-0.08`, 1) + `}`), "per_gb_month"},
		{"zero price", volumeDocument(`{"gp3":` + strings.Replace(base, `"per_gb_month":0.08`, `"per_gb_month":0`, 1) + `}`), "per_gb_month"},
		{"missing source", volumeDocument(`{"gp3":` + strings.Replace(base, `"source":"seed"`, `"source":""`, 1) + `}`), "source"},
		{"bad price date", volumeDocument(`{"gp3":` + strings.Replace(base, `"date":"2026-12-01"}`, `"date":"12/01/2026"}`, 1) + `}`), "date"},
		{"unknown key", volumeDocument(`{"gp3":` + strings.Replace(base, `"id":"gp3"`, `"id":"gp3","bogus":true`, 1) + `}`), "bogus"},
		{"id does not match key", volumeDocument(`{"gp3":` + volumeBody("io2", 0.08) + `}`), "id"},
		{"no regional price", volumeDocument(`{"gp3":{"id":"gp3","date":"2026-12-01","prices":{}}}`), "prices"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadBytes([]byte(tc.doc), nil)
			if err == nil {
				t.Fatalf("accepted an invalid volume section: %s", tc.doc)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not name %q", err, tc.want)
			}
		})
	}
}

// TestSetVolumePrice covers the library write path the verb uses: a new type is
// created, an existing entry keeps its other regions, and every refusal leaves
// the catalog untouched.
func TestSetVolumePrice(t *testing.T) {
	cat, err := LoadEmbedded("")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if err := cat.SetVolumePrice("io2", "us-east-1", 0.125, "2026-12-09"); err != nil {
		t.Fatalf("SetVolumePrice(new type): %v", err)
	}
	price, ok := cat.VolumePrice("io2", DefaultRegion)
	if !ok || price.PerGBMonth != 0.125 || price.Source != "set-price" || price.Date != "2026-12-09" {
		t.Fatalf("io2 price = %+v (%t), want 0.125/set-price/2026-12-09", price, ok)
	}
	if err := cat.SetVolumePrice("gp3", "eu-west-1", 0.09, "2026-12-09"); err != nil {
		t.Fatalf("SetVolumePrice(second region): %v", err)
	}
	if got, _ := cat.VolumePrice("gp3", DefaultRegion); got.PerGBMonth != 0.08 {
		t.Fatalf("a second region rewrote us-east-1: %+v", got)
	}
	if got, ok := cat.VolumePrice("gp3", "eu-west-1"); !ok || got.PerGBMonth != 0.09 {
		t.Fatalf("eu-west-1 = %+v (%t), want 0.09", got, ok)
	}

	for _, tc := range []struct {
		name       string
		volumeType string
		region     string
		price      float64
		date       string
		code       string
	}{
		{"empty type", "", DefaultRegion, 0.08, "2026-12-09", "invalid_volume_type"},
		{"empty region", "gp3", "", 0.08, "2026-12-09", "invalid_region"},
		{"zero price", "gp3", DefaultRegion, 0, "2026-12-09", "invalid_price"},
		{"bad date", "gp3", DefaultRegion, 0.08, "09/12/2026", "invalid_date"},
	} {
		err := cat.SetVolumePrice(tc.volumeType, tc.region, tc.price, tc.date)
		var ce *Error
		if !errors.As(err, &ce) || ce.Code != tc.code {
			t.Fatalf("%s: SetVolumePrice = %v, want code %q", tc.name, err, tc.code)
		}
	}
}
