package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
)

// listFilterCardYAML renders one stored card for the list-filter tests. The
// scope block is optional, so the same helper produces the scopeless card a
// v1.2.1 store carries. The single observe change-log entry is the only
// truthful source of the stale rule, so it is what the fixture varies.
func listFilterCardYAML(id, adapter, state, account, region string, observedAt time.Time) string {
	scope := ""
	if account != "" || region != "" {
		scope = fmt.Sprintf("scope:\n  account: %s\n  region: %s\n", account, region)
	}
	changeLog := "change_log: []\n"
	if !observedAt.IsZero() {
		changeLog = fmt.Sprintf("change_log:\n  - field: state\n    verb: observe\n    how: hermes ops show\n    at: %q\n",
			observedAt.UTC().Format(time.RFC3339))
	}
	return fmt.Sprintf(`---
id: %s
name: %s
adapter: %s
declared:
  purpose: test
  login_user: ubuntu
  port: 22
  hourly_rate: "0.10"
  rate_source: manual
observed:
  state: %s
  address: 10.0.0.8
  provider_id: i-fixture
%s%s---
`, id, id, adapter, state, scope, changeLog)
}

// listFilterDeps is a three-card store that partitions every filter under test:
// alpha (dev-profile/us-east-1, observed an hour ago), beta (prod-profile/
// eu-west-1, observed two days ago) and legacy (no scope at all, observed an
// hour ago). The clock is fixed, so "stale" is a property of the fixture.
func listFilterDeps() ReadDeps {
	now := time.Unix(watchNow, 0)
	files := map[string][]byte{
		"machines/alpha.yaml": []byte(listFilterCardYAML("alpha", "aws", "active", "dev-profile", "us-east-1", now.Add(-time.Hour))),
		"machines/beta.yaml":  []byte(listFilterCardYAML("beta", "digitalocean", "stopped", "prod-profile", "eu-west-1", now.Add(-48*time.Hour))),
		"machines/legacy.yaml": []byte(listFilterCardYAML(
			"legacy", "aws", "active", "", "", now.Add(-time.Hour))),
	}
	return ReadDeps{
		Store:  watchMemStore{files: files},
		Now:    func() time.Time { return now },
		MaxAge: 24 * time.Hour,
	}
}

// listWireRow is the row the "list" envelope carries. It is spelled here, not
// taken from listRow, so the test proves the emitted JSON and not the type.
type listWireRow struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Adapter    string `json:"adapter"`
	State      string `json:"state"`
	Account    string `json:"account"`
	Region     string `json:"region"`
	Path       string `json:"path"`
	CostPerDay string `json:"cost_per_day"`
	Size       string `json:"size"`
	Specs      string `json:"specs"`
	// StorageGB and VolumeType are absent (zero) on a card that declares no
	// disk; the absence itself is asserted against the raw JSON, not here.
	StorageGB  int    `json:"storage_gb"`
	VolumeType string `json:"volume_type"`
	Stale      bool   `json:"stale"`
}

// runListVerb executes `james list` exactly as the root does: cobra's usage and
// error printing are silenced, so only the verb's own stdout reaches the test.
func runListVerb(t *testing.T, deps ReadDeps, args ...string) (string, error) {
	t.Helper()
	command := NewListVerb(deps)
	command.SilenceUsage = true
	command.SilenceErrors = true
	var out bytes.Buffer
	command.SetOut(&out)
	command.SetArgs(args)
	err := command.Execute()
	return out.String(), err
}

// runListJSON runs the verb with --json and decodes the cards member. A
// finding is reported through the error, not hidden here.
func runListJSON(t *testing.T, deps ReadDeps, args ...string) ([]listWireRow, []model.Finding, error) {
	t.Helper()
	stdout, err := runListVerb(t, deps, append([]string{"--json"}, args...)...)
	if stdout == "" {
		return nil, nil, err
	}
	if _, fields, decodeErr := output.DecodeEnvelope([]byte(stdout)); decodeErr != nil {
		t.Fatalf("decode list envelope: %v; stdout=%q", decodeErr, stdout)
	} else {
		var rows []listWireRow
		if unmarshalErr := json.Unmarshal(fields["cards"], &rows); unmarshalErr != nil {
			t.Fatalf("decode cards: %v; raw=%s", unmarshalErr, fields["cards"])
		}
		var findings []model.Finding
		if raw, ok := fields["findings"]; ok {
			if unmarshalErr := json.Unmarshal(raw, &findings); unmarshalErr != nil {
				t.Fatalf("decode findings: %v; raw=%s", unmarshalErr, raw)
			}
		}
		return rows, findings, err
	}
	return nil, nil, err
}

// mustListRows is runListJSON for a case that must succeed.
func mustListRows(t *testing.T, deps ReadDeps, args ...string) []listWireRow {
	t.Helper()
	rows, findings, err := runListJSON(t, deps, args...)
	if err != nil {
		t.Fatalf("list %v: %v", args, err)
	}
	if len(findings) != 0 {
		t.Fatalf("list %v: findings = %+v, want none on this fixture", args, findings)
	}
	return rows
}

func sortedRowIDs(rows []listWireRow) []string {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	sort.Strings(ids)
	return ids
}

// TestListScopeFilters is the composable-scope half of JMS-82: --account and
// --region match the card's creation scope exactly, both together must agree,
// and a scopeless card is excluded whenever either is set — never given an
// invented account or region from config.
func TestListScopeFilters(t *testing.T) {
	deps := listFilterDeps()
	cases := []struct {
		name string
		args []string
		want []string
	}{
		{"account", []string{"--account", "dev-profile"}, []string{"alpha"}},
		{"region", []string{"--region", "eu-west-1"}, []string{"beta"}},
		{"account and region that agree", []string{"--account", "dev-profile", "--region", "us-east-1"}, []string{"alpha"}},
		{"account and region that disagree select nothing", []string{"--account", "prod-profile", "--region", "us-east-1"}, nil},
		{"composes with the adapter filter", []string{"--adapter", "aws", "--account", "dev-profile"}, []string{"alpha"}},
		{"composes with the state filter", []string{"--state", "stopped", "--region", "eu-west-1"}, []string{"beta"}},
		{"no scope filter lists every card", nil, []string{"alpha", "beta", "legacy"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rows := mustListRows(t, deps, tc.args...)
			if got := sortedRowIDs(rows); !sameStrings(got, tc.want) {
				t.Fatalf("list %v ids = %v, want %v", tc.args, got, tc.want)
			}
		})
	}

	// The scopeless card is the one a scope filter must never admit: it has no
	// truthful location, so it cannot match an account or a region.
	for _, args := range [][]string{{"--account", "dev-profile"}, {"--region", "us-east-1"}} {
		for _, row := range mustListRows(t, deps, args...) {
			if row.ID == "legacy" {
				t.Fatalf("list %v admitted the scopeless card: %+v", args, row)
			}
		}
	}
}

// TestListRowCarriesScopeAndPath pins the one row shape both surfaces carry:
// the creation scope, the store-relative path and the stale marker, with empty
// values (not a default) for a card that has no scope.
func TestListRowCarriesScopeAndPath(t *testing.T) {
	deps := listFilterDeps()
	rows := mustListRows(t, deps)
	byID := make(map[string]listWireRow, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}
	if len(byID) != 3 {
		t.Fatalf("rows = %+v, want one row per card", rows)
	}
	alpha := byID["alpha"]
	if alpha.Account != "dev-profile" || alpha.Region != "us-east-1" {
		t.Fatalf("alpha scope = %q/%q, want dev-profile/us-east-1", alpha.Account, alpha.Region)
	}
	if alpha.Path != "machines/alpha.yaml" {
		t.Fatalf("alpha path = %q, want machines/alpha.yaml", alpha.Path)
	}
	if alpha.CostPerDay != "2.40" {
		t.Fatalf("alpha cost_per_day = %q, want 2.40", alpha.CostPerDay)
	}
	if alpha.Stale {
		t.Fatalf("alpha observed an hour ago is marked stale: %+v", alpha)
	}
	legacy := byID["legacy"]
	if legacy.Account != "" || legacy.Region != "" {
		t.Fatalf("scopeless card invented a scope: %+v", legacy)
	}
	if legacy.Path != "machines/legacy.yaml" {
		t.Fatalf("legacy path = %q, want machines/legacy.yaml", legacy.Path)
	}
	if !byID["beta"].Stale {
		t.Fatalf("beta observed two days ago is not marked stale: %+v", byID["beta"])
	}
}

// TestListStaleAndKeepPartition proves the two freshness filters read the same
// stale set the status verb derives: they partition the fixture, and asking for
// both is a contradiction that selects nothing rather than an error.
func TestListStaleAndKeepPartition(t *testing.T) {
	deps := listFilterDeps()
	stale := sortedRowIDs(mustListRows(t, deps, "--stale"))
	keep := sortedRowIDs(mustListRows(t, deps, "--keep"))
	if !sameStrings(stale, []string{"beta"}) {
		t.Fatalf("--stale ids = %v, want [beta]", stale)
	}
	if !sameStrings(keep, []string{"alpha", "legacy"}) {
		t.Fatalf("--keep ids = %v, want [alpha legacy]", keep)
	}

	rows, findings, err := runListJSON(t, deps, "--stale", "--keep")
	if err != nil {
		t.Fatalf("--stale --keep returned an error: %v; a contradiction selects zero rows", err)
	}
	if len(rows) != 0 || len(findings) != 0 {
		t.Fatalf("--stale --keep rows = %+v findings = %+v, want both empty", rows, findings)
	}

	// The same contradiction narrows a real selection to nothing, not to one
	// half of it.
	if rows := mustListRows(t, deps, "--keep", "--stale", "--account", "dev-profile"); len(rows) != 0 {
		t.Fatalf("--keep --stale --account dev-profile rows = %+v, want none", rows)
	}
}

// listTextRows parses the one-line-per-card text surface back into the wire
// row, so the text and JSON surfaces are compared field-for-field instead of
// by substring.
func listTextRows(t *testing.T, text string) map[string]listWireRow {
	t.Helper()
	rows := make(map[string]listWireRow)
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "card ") {
			t.Fatalf("text row %q does not start with \"card \"", line)
		}
		columns := strings.Split(line, "  ")
		row := listWireRow{ID: strings.TrimPrefix(columns[0], "card ")}
		for _, column := range columns[1:] {
			key, value, ok := strings.Cut(column, "=")
			if !ok {
				t.Fatalf("text column %q is not key=value in %q", column, line)
			}
			switch key {
			case "name":
				row.Name = value
			case "adapter":
				row.Adapter = value
			case "state":
				row.State = value
			case "account":
				row.Account = value
			case "region":
				row.Region = value
			case "path":
				row.Path = value
			case "per_day":
				row.CostPerDay = value
			case "stale":
				if value != "true" && value != "false" {
					t.Fatalf("stale column %q in %q is not bool-shaped", value, line)
				}
				row.Stale = value == "true"
			default:
				t.Fatalf("unknown text column %q in %q", key, line)
			}
		}
		if row.Path == "" {
			t.Fatalf("text row %q carries no path", line)
		}
		rows[row.Path] = row
	}
	return rows
}

// TestListJSONRowsMatchText is the "same rows on both surfaces" requirement:
// the text line and the JSON object hold the same facts for the same card, so
// neither surface can drift from the other.
func TestListJSONRowsMatchText(t *testing.T) {
	deps := listFilterDeps()
	for _, args := range [][]string{nil, {"--keep"}, {"--account", "dev-profile"}} {
		jsonRows, findings, err := runListJSON(t, deps, args...)
		if err != nil {
			t.Fatalf("list %v --json: %v", args, err)
		}
		if len(findings) != 0 {
			t.Fatalf("list %v --json: findings = %+v", args, findings)
		}
		text, err := runListVerb(t, deps, args...)
		if err != nil {
			t.Fatalf("list %v: %v", args, err)
		}
		textRows := listTextRows(t, text)
		if len(textRows) != len(jsonRows) {
			t.Fatalf("list %v text rows = %d, json rows = %d", args, len(textRows), len(jsonRows))
		}
		for _, row := range jsonRows {
			textRow, ok := textRows[row.Path]
			if !ok {
				t.Fatalf("list %v: json row %q has no text row", args, row.Path)
			}
			if textRow != row {
				t.Fatalf("list %v: text row %+v != json row %+v", args, textRow, row)
			}
		}
	}
}

// TestListFiltersDoNotHideStoreFindings pins the rule that filtering narrows
// the rows only: a card the decoder rejects still yields its finding, even when
// the filter would have excluded it and even when both freshness filters are
// asked for at once and select nothing.
func TestListFiltersDoNotHideStoreFindings(t *testing.T) {
	deps := listFilterDeps()
	deps.Store.(watchMemStore).files["machines/broken.yaml"] = []byte("---\nid: [not, a, string]\nname: broken\nadapter: aws\n---\n")

	rows, findings, err := runListJSON(t, deps, "--account", "dev-profile")
	if got := ExitCode(err); got != ExitFindings {
		t.Fatalf("list --account with a broken card exit = %d, want %d (err %v)", got, ExitFindings, err)
	}
	if !sameStrings(sortedRowIDs(rows), []string{"alpha"}) {
		t.Fatalf("rows = %+v, want only alpha", rows)
	}
	if len(findings) == 0 {
		t.Fatalf("the broken card's finding was hidden by the account filter")
	}
	if findings[0].Card != "machines/broken.yaml" || findings[0].Code != "invalid_yaml" {
		t.Fatalf("finding = %+v, want invalid_yaml on machines/broken.yaml", findings[0])
	}

	text, err := runListVerb(t, deps, "--stale", "--keep")
	if got := ExitCode(err); got != ExitFindings {
		t.Fatalf("list --stale --keep with a broken card exit = %d, want %d", got, ExitFindings)
	}
	if strings.Contains(text, "card ") {
		t.Fatalf("--stale --keep emitted rows: %q", text)
	}
	if !strings.Contains(text, "machines/broken.yaml") || !strings.Contains(text, "invalid_yaml") {
		t.Fatalf("--stale --keep dropped the store finding: %q", text)
	}
}

// listShapeCard renders one stored card whose observed section carries the
// machine shape when size and specs are given, and omits both members when
// they are empty — the two cards R37 contrasts.
func listShapeCard(id, size, specs string) string {
	shape := ""
	if size != "" || specs != "" {
		shape = fmt.Sprintf("  size: %s\n  specs: %s\n", size, specs)
	}
	return fmt.Sprintf(`---
id: %s
name: %s
adapter: aws
declared:
  purpose: test
  login_user: ubuntu
  port: 22
  hourly_rate: "0.10"
  rate_source: manual
observed:
  state: active
  address: 10.0.0.8
%schange_log: []
---
`, id, id, shape)
}

// listShapeDeps is a two-card store: "shaped" observed a size and specs,
// "plain" never observed them. Everything else about the two cards is equal,
// so the tests below attribute a difference to the shape members alone. The
// clock is fixed, so both rows share one stale verdict.
func listShapeDeps() ReadDeps {
	return ReadDeps{
		Store: watchMemStore{files: map[string][]byte{
			"machines/shaped.yaml": []byte(listShapeCard("shaped", "t4g.large", "2 vCPU / 7802 MiB")),
			"machines/plain.yaml":  []byte(listShapeCard("plain", "", "")),
		}},
		Now:    func() time.Time { return time.Unix(watchNow, 0) },
		MaxAge: 24 * time.Hour,
	}
}

func rowsByID(rows []listWireRow) map[string]listWireRow {
	byID := make(map[string]listWireRow, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}
	return byID
}

// TestListRowCarriesObservedShape is R37.1: every row copies `size` and `specs`
// verbatim out of that card's observed section, so a fleet reader needs one
// `list` rather than one `show` per tile.
func TestListRowCarriesObservedShape(t *testing.T) {
	byID := rowsByID(mustListRows(t, listShapeDeps()))
	shaped, ok := byID["shaped"]
	if !ok {
		t.Fatalf("rows = %+v, want one row per card", byID)
	}
	if shaped.Size != "t4g.large" || shaped.Specs != "2 vCPU / 7802 MiB" {
		t.Fatalf("shaped row size=%q specs=%q, want the card's observed values verbatim", shaped.Size, shaped.Specs)
	}
}

// TestListRowUnobservedShapeIsEmptyString is R37.2: a card that never observed
// the shape reports "" for both members — never null, and never a value the
// catalog could have supplied.
func TestListRowUnobservedShapeIsEmptyString(t *testing.T) {
	stdout, err := runListVerb(t, listShapeDeps(), "--json")
	if err != nil {
		t.Fatalf("list --json: %v", err)
	}
	_, fields, err := output.DecodeEnvelope([]byte(stdout))
	if err != nil {
		t.Fatalf("decode list envelope: %v; stdout=%q", err, stdout)
	}
	var wire []map[string]json.RawMessage
	if err := json.Unmarshal(fields["cards"], &wire); err != nil {
		t.Fatalf("decode cards: %v; raw=%s", err, fields["cards"])
	}
	var plain map[string]json.RawMessage
	for _, row := range wire {
		var id string
		if err := json.Unmarshal(row["id"], &id); err != nil {
			t.Fatalf("decode row id: %v", err)
		}
		if id == "plain" {
			plain = row
		}
	}
	if plain == nil {
		t.Fatalf("no plain row in %s", fields["cards"])
	}
	if string(plain["size"]) != `""` || string(plain["specs"]) != `""` {
		t.Fatalf("plain row size=%s specs=%s, want empty JSON strings, never null", plain["size"], plain["specs"])
	}
}

// listTextFor runs the text `list` surface over one card, observed with the
// given shape. One card keeps the comparison free of the store's line order.
func listTextFor(t *testing.T, size, specs string) string {
	t.Helper()
	deps := ReadDeps{
		Store:  watchMemStore{files: map[string][]byte{"machines/one.yaml": []byte(listShapeCard("one", size, specs))}},
		Now:    func() time.Time { return time.Unix(watchNow, 0) },
		MaxAge: 24 * time.Hour,
	}
	out, err := runListVerb(t, deps)
	if err != nil {
		t.Fatalf("list size=%q specs=%q: %v", size, specs, err)
	}
	return out
}

// TestListTextSurfaceIgnoresShape is R37.3: the two new members live on the
// JSON row only, so the human `list` surface is byte-identical whether or not
// a card observed a shape.
func TestListTextSurfaceIgnoresShape(t *testing.T) {
	withShape := listTextFor(t, "t4g.large", "2 vCPU / 7802 MiB")
	withoutShape := listTextFor(t, "", "")
	if withShape != withoutShape {
		t.Fatalf("list text changed with the observed shape:\nwith=%q\nwithout=%q", withShape, withoutShape)
	}
	if strings.Contains(withShape, "t4g.large") || strings.Contains(withShape, "2 vCPU") {
		t.Fatalf("the text surface printed the shape: %q", withShape)
	}
}

// listDiskObservedSpecs is go-james#132's observed string: it denies the disk
// the card separately declares. R48 keeps it, byte for byte.
const listDiskObservedSpecs = "2 vCPU / 1024 MB RAM / arm64 / unspecified disk"

// listDiskCard renders one stored card whose declared block carries the disk
// pair when storageGB is positive, and omits both members otherwise. hourly is
// the declared hourly rate; empty leaves the card unpriced, so its day cost is
// "?". The observed specs string is the caller's, unmodified.
func listDiskCard(id string, storageGB int, volumeType, hourly string) string {
	disk := ""
	if storageGB > 0 {
		disk = fmt.Sprintf("  storage_gb: %d\n  volume_type: %s\n", storageGB, volumeType)
	}
	rate := "  rate_source: manual\n"
	if hourly != "" {
		rate = fmt.Sprintf("  hourly_rate: %q\n  rate_source: manual\n", hourly)
	}
	return fmt.Sprintf(`---
id: %s
name: %s
adapter: aws
declared:
  purpose: test
  login_user: ubuntu
  port: 22
%s%sobserved:
  state: active
  address: 10.0.0.8
  size: t4g.large
  specs: %s
change_log: []
---
`, id, id, rate, disk, listDiskObservedSpecs)
}

// listDiskDeps is the R48 pair: "declared" carries the disk go-james#132
// charges for, "bare" declares none and has no rate, so its day cost stays "?".
func listDiskDeps() ReadDeps {
	return ReadDeps{
		Store: watchMemStore{files: map[string][]byte{
			"machines/declared.yaml": []byte(listDiskCard("declared", 10, "gp3", "0.10")),
			"machines/bare.yaml":     []byte(listDiskCard("bare", 0, "", "")),
		}},
		Now:    func() time.Time { return time.Unix(watchNow, 0) },
		MaxAge: 24 * time.Hour,
	}
}

// listRawRows decodes the cards member as raw key/value maps, so a test can
// assert a key is ABSENT rather than merely zero.
func listRawRows(t *testing.T, deps ReadDeps) map[string]map[string]json.RawMessage {
	t.Helper()
	stdout, err := runListVerb(t, deps, "--json")
	if err != nil {
		t.Fatalf("list --json: %v; stdout=%q", err, stdout)
	}
	_, fields, err := output.DecodeEnvelope([]byte(stdout))
	if err != nil {
		t.Fatalf("decode list envelope: %v; stdout=%q", err, stdout)
	}
	var wire []map[string]json.RawMessage
	if err := json.Unmarshal(fields["cards"], &wire); err != nil {
		t.Fatalf("decode cards: %v; raw=%s", err, fields["cards"])
	}
	byID := make(map[string]map[string]json.RawMessage, len(wire))
	for _, row := range wire {
		var id string
		if err := json.Unmarshal(row["id"], &id); err != nil {
			t.Fatalf("decode row id: %v", err)
		}
		byID[id] = row
	}
	return byID
}

// TestListRowCarriesDeclaredDisk is R48.1/R48.2: the row carries the declared
// disk under the names `show --json` uses, and `specs` is still the stored
// observation verbatim — declaring a disk never rewrites it (S14 §1).
func TestListRowCarriesDeclaredDisk(t *testing.T) {
	row, ok := listRawRows(t, listDiskDeps())["declared"]
	if !ok {
		t.Fatalf("no declared row in the envelope")
	}
	if got := string(row["storage_gb"]); got != "10" {
		t.Errorf("row storage_gb = %s, want the integer 10", got)
	}
	if got := string(row["volume_type"]); got != `"gp3"` {
		t.Errorf("row volume_type = %s, want \"gp3\"", got)
	}
	wantSpecs, err := json.Marshal(listDiskObservedSpecs)
	if err != nil {
		t.Fatalf("marshal want specs: %v", err)
	}
	if got := string(row["specs"]); got != string(wantSpecs) {
		t.Errorf("row specs = %s, want the stored observation verbatim %s", got, wantSpecs)
	}
}

// TestListRowOmitsUndeclaredDisk is R48.1/R48.4: a card that declares no disk
// carries neither key — no null, no zero, no empty string — and its day cost
// stays "?", to which nothing invents a zero.
func TestListRowOmitsUndeclaredDisk(t *testing.T) {
	row, ok := listRawRows(t, listDiskDeps())["bare"]
	if !ok {
		t.Fatalf("no bare row in the envelope")
	}
	for _, absent := range []string{"storage_gb", "volume_type"} {
		if got, present := row[absent]; present {
			t.Errorf("a card that declares no disk emitted %s=%s", absent, got)
		}
	}
	if got := string(row["cost_per_day"]); got != `"?"` {
		t.Errorf("bare cost_per_day = %s, want \"?\"", got)
	}
	if got := string(row["specs"]); got != string(mustJSON(t, listDiskObservedSpecs)) {
		t.Errorf("bare specs = %s, want the stored observation verbatim", got)
	}
}

func mustJSON(t *testing.T, value string) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal %q: %v", value, err)
	}
	return data
}

// TestShowAndListAgreeOnDeclaredDisk is R48.3: one card, both views, one pair.
// `list --json` reads the row, `show` reads the declared block and the human
// storage line, and neither may contradict the other.
func TestShowAndListAgreeOnDeclaredDisk(t *testing.T) {
	deps := listDiskDeps()
	row, ok := listRawRows(t, deps)["declared"]
	if !ok {
		t.Fatalf("no declared row in the envelope")
	}

	showJSON, err := runShowCapture(t, deps, "declared", "--json")
	if err != nil {
		t.Fatalf("show --json: %v; stdout=%q", err, showJSON)
	}
	var declared map[string]json.RawMessage
	if err := json.Unmarshal(decodeShowCard(t, showJSON)["declared"], &declared); err != nil {
		t.Fatalf("decode show declared: %v", err)
	}
	if got, want := string(declared["storage_gb"]), string(row["storage_gb"]); got != want {
		t.Errorf("show declared.storage_gb = %s, list storage_gb = %s", got, want)
	}
	if got, want := string(declared["volume_type"]), string(row["volume_type"]); got != want {
		t.Errorf("show declared.volume_type = %s, list volume_type = %s", got, want)
	}

	showText, err := runShowCapture(t, deps, "declared")
	if err != nil {
		if _, ok := err.(*readExit); !ok {
			t.Fatalf("show: %v; stdout=%q", err, showText)
		}
	}
	if !strings.Contains(showText, "storage: 10 GB gp3\n") {
		t.Errorf("show did not render the declared disk: %q", showText)
	}
	if strings.Contains(showText, "unspecified disk") {
		t.Errorf("show printed the observation as the disk: %q", showText)
	}
}
