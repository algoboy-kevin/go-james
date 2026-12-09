// JMS-119 / R65 and R66: the catalog's two views must agree about a price's
// per-region source, and an image recorded by `catalog set-image` must be
// reachable where an operator looks.
//
// Every case runs the real verbs against a temp store and the embedded seed; no
// case touches the network, the real ~/.james store, a provider or a credential.
package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// catalogLine returns the first line of out with the given prefix, or "".
func catalogLine(out, prefix string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	return ""
}

// catalogLastField returns the space-separated trailing field of one output line.
func catalogLastField(t *testing.T, line string) string {
	t.Helper()
	fields := strings.Fields(line)
	if len(fields) == 0 {
		t.Fatalf("line %q has no fields", line)
	}
	return fields[len(fields)-1]
}

// listRowPriceSource reads the source `catalog list` prints after the rate:
// "<id>  ...  0.0136/h  <source>  image=<state>". It stops at the trailing image
// column, and it keeps a source that itself contains a space ("user overlay")
// intact instead of splitting on whitespace.
func listRowPriceSource(t *testing.T, line string) string {
	t.Helper()
	const sep = "/h  "
	idx := strings.Index(line, sep)
	if idx < 0 {
		t.Fatalf("list row %q carries no rate column", line)
	}
	rest := line[idx+len(sep):]
	if cut := strings.Index(rest, "  image="); cut >= 0 {
		rest = rest[:cut]
	}
	return rest
}

// showRegionSource reads the source `catalog show` prints for one region:
// "price us-east-1: 0.0136/h (0.3264/day, synthetic-seed-fixture, 2026-12-01)".
func showRegionSource(t *testing.T, showOut, region string) string {
	t.Helper()
	line := catalogLine(showOut, "price "+region+": ")
	if line == "" {
		t.Fatalf("catalog show printed no price for %s: %q", region, showOut)
	}
	open := strings.Index(line, " (")
	if open < 0 || !strings.HasSuffix(line, ")") {
		t.Fatalf("price line %q is not 'price R: H/h (D/day, source, date)'", line)
	}
	parts := strings.Split(strings.TrimSuffix(line[open+2:], ")"), ", ")
	if len(parts) != 3 {
		t.Fatalf("price line %q has %d parenthesised parts, want 3", line, len(parts))
	}
	return parts[1]
}

// catalogOverlayWithExtraRegion is the reproduction's store: t4g.micro keeps
// exactly the seed's us-east-1 price and gains a second region, so the merged
// entry differs from the shipped seed while the price under test does not.
func catalogOverlayWithExtraRegion(t *testing.T, root string) {
	t.Helper()
	const overlay = `{
  "schema_version": "1.0",
  "source": "user overlay",
  "overlay": true,
  "specs": {
    "t4g.micro": {
      "id": "t4g.micro",
      "instance_type": "t4g.micro",
      "provider": "aws",
      "arch": "arm64",
      "vcpu": 2,
      "ram_mb": 1024,
      "date": "2026-12-01",
      "prices": {
        "us-east-1": {"hour": 0.0136, "day": 0.3264, "source": "synthetic-seed-fixture", "date": "2026-12-01"},
        "eu-west-1": {"hour": 0.0140, "day": 0.336, "source": "set-price", "date": "2026-12-09"}
      }
    }
  }
}
`
	catalogWriteFile(t, filepath.Join(root, "catalog.json"), overlay)
}

// TestR65ListRendersThePerRegionSourceShowPrints is R65.1: for the same spec and
// region, the source `catalog list` prints is the source `catalog show` prints.
func TestR65ListRendersThePerRegionSourceShowPrints(t *testing.T) {
	deps, root := catalogTestDeps(t)
	catalogOverlayWithExtraRegion(t, root)

	show, err := runCommand(newCatalogShowVerb(deps), "t4g.micro")
	if err != nil {
		t.Fatalf("catalog show t4g.micro: %v", err)
	}
	showSource := showRegionSource(t, show, "us-east-1")
	if showSource != "synthetic-seed-fixture" {
		t.Fatalf("show us-east-1 source = %q, want the seed fixture (premise of R65)", showSource)
	}

	list, err := runCommand(newCatalogListVerb(deps))
	if err != nil {
		t.Fatalf("catalog list: %v", err)
	}
	row := catalogLine(list, "t4g.micro  ")
	if row == "" {
		t.Fatalf("catalog list has no t4g.micro row: %q", list)
	}
	if got := listRowPriceSource(t, row); got != showSource {
		t.Fatalf("list source = %q, show source = %q; R65.1 wants the same per-region source", got, showSource)
	}
	if !strings.Contains(row, "0.0136/h") {
		t.Fatalf("t4g.micro row %q does not carry the us-east-1 rate", row)
	}

	// The same equality must hold for an overlay-written region: this is what
	// separates "reads the per-region entry" from "hardcodes the seed's source".
	if _, err := runCommand(newCatalogSetPriceVerb(deps), "t4g.micro",
		"--region", "eu-west-1", "--hourly", "0.05"); err != nil {
		t.Fatalf("catalog set-price: %v", err)
	}
	show, err = runCommand(newCatalogShowVerb(deps), "t4g.micro")
	if err != nil {
		t.Fatalf("catalog show after set-price: %v", err)
	}
	if got := showRegionSource(t, show, "eu-west-1"); got != "set-price" {
		t.Fatalf("show eu-west-1 source = %q, want set-price", got)
	}
	list, err = runCommand(newCatalogListVerb(deps), "--region", "eu-west-1")
	if err != nil {
		t.Fatalf("catalog list --region eu-west-1: %v", err)
	}
	row = catalogLine(list, "t4g.micro  ")
	if row == "" {
		t.Fatalf("catalog list has no t4g.micro row: %q", list)
	}
	if got := listRowPriceSource(t, row); got != "set-price" {
		t.Fatalf("list eu-west-1 source = %q, want the set-price overlay source", got)
	}
}

// TestR65SeedOnlyStoreNeverPrintsUserOverlay is R65.2: a store whose only price
// is the embedded seed fixture does not present that price as user-supplied.
func TestR65SeedOnlyStoreNeverPrintsUserOverlay(t *testing.T) {
	deps, root := catalogTestDeps(t)
	if _, err := os.Stat(filepath.Join(root, "catalog.json")); !os.IsNotExist(err) {
		t.Fatalf("the clean-store case must not carry an overlay: %v", err)
	}

	list, err := runCommand(newCatalogListVerb(deps))
	if err != nil {
		t.Fatalf("catalog list: %v", err)
	}
	if strings.Contains(list, "user overlay") {
		t.Fatalf("a seed-only store printed the overlay header: %q", list)
	}
	show, err := runCommand(newCatalogShowVerb(deps), "t4g.micro")
	if err != nil {
		t.Fatalf("catalog show t4g.micro: %v", err)
	}
	showSource := showRegionSource(t, show, "us-east-1")
	if showSource == "user overlay" {
		t.Fatalf("show presented the seed price as user-supplied: %q", show)
	}
	row := catalogLine(list, "t4g.micro  ")
	if row == "" {
		t.Fatalf("catalog list has no t4g.micro row: %q", list)
	}
	if got := listRowPriceSource(t, row); got != showSource {
		t.Fatalf("list source = %q, show source = %q; R65.2 wants the seed's own source", got, showSource)
	}
}

// TestR66ShowImageKeyPrintsTheRecord is R66.1: the key `set-image` wrote is the
// key `catalog show` accepts, and it prints the id, source, date and scope.
func TestR66ShowImageKeyPrintsTheRecord(t *testing.T) {
	store := newTestStore(t)
	deps := setImageDeps(store, "2026-12-09T10:11:12Z")
	if _, err := runCommand(newCatalogSetImageVerb(deps),
		"--region", "us-east-1", "--arch", "arm64", "--ami", "ami-0123456789abcdef0",
		"--how", "aws ec2 describe-images --owners amazon"); err != nil {
		t.Fatalf("set-image: %v", err)
	}

	out, err := runCommand(newCatalogShowVerb(catalogDeps{store: store}), "aws/us-east-1/arm64")
	if err != nil {
		t.Fatalf("catalog show aws/us-east-1/arm64: %v", err)
	}
	wantLines := []string{
		"image: aws/us-east-1/arm64",
		"adapter: aws",
		"region: us-east-1",
		"arch: arm64",
		"id: ami-0123456789abcdef0",
		"source: aws ec2 describe-images --owners amazon",
		"date: 2026-12-09",
	}
	gotLines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if !slices.Equal(gotLines, wantLines) {
		t.Fatalf("catalog show = %q, want %q", gotLines, wantLines)
	}

	// --json keeps the verb's frozen three members and puts the record under
	// `spec`; the fact's file is the `source` member, as with seed/overlay.
	js, err := runCommand(newCatalogShowVerb(catalogDeps{store: store}), "aws/us-east-1/arm64", "--json")
	if err != nil {
		t.Fatalf("catalog show aws/us-east-1/arm64 --json: %v", err)
	}
	fields := catalogEnvelopeFields(t, js, "catalog show", []string{"spec", "source", "findings"})
	var record catalogImageRecord
	if err := json.Unmarshal(fields["spec"], &record); err != nil {
		t.Fatalf("decode image record: %v", err)
	}
	if record.Key != "aws/us-east-1/arm64" || record.ID != "ami-0123456789abcdef0" ||
		record.Source != "aws ec2 describe-images --owners amazon" || record.Date != "2026-12-09" {
		t.Fatalf("image record = %+v, want the recorded key, id, source and date", record)
	}
}

// TestR66ListReportsEachSpecsImageState is R66.2: the per-spec row says whether
// an image exists for that spec's region and architecture.
func TestR66ListReportsEachSpecsImageState(t *testing.T) {
	store := newTestStore(t)
	deps := setImageDeps(store, "2026-12-09T10:11:12Z")
	if _, err := runCommand(newCatalogSetImageVerb(deps),
		"--region", "us-east-1", "--arch", "arm64", "--ami", "ami-0123456789abcdef0",
		"--how", "aws ec2 describe-images --owners amazon"); err != nil {
		t.Fatalf("set-image: %v", err)
	}

	out, err := runCommand(newCatalogListVerb(catalogDeps{store: store}))
	if err != nil {
		t.Fatalf("catalog list: %v", err)
	}
	armRow := catalogLine(out, "t4g.micro  ")
	if armRow == "" {
		t.Fatalf("catalog list has no t4g.micro row: %q", out)
	}
	if got := catalogLastField(t, armRow); got != "image=ami-0123456789abcdef0" {
		t.Fatalf("t4g.micro image column = %q, want the recorded arm64 image", got)
	}
	x86Row := catalogLine(out, "t3.micro  ")
	if x86Row == "" {
		t.Fatalf("catalog list has no t3.micro row: %q", out)
	}
	if got := catalogLastField(t, x86Row); got != "image=missing" {
		t.Fatalf("t3.micro image column = %q, want image=missing (no x86_64 image)", got)
	}

	// The JSON row carries the same fact, plus the key it was resolved for.
	js, err := runCommand(newCatalogListVerb(catalogDeps{store: store}), "--json")
	if err != nil {
		t.Fatalf("catalog list --json: %v", err)
	}
	fields := catalogEnvelopeFields(t, js, "catalog list", []string{"specs", "findings"})
	var rows []catalogSpecRow
	if err := json.Unmarshal(fields["specs"], &rows); err != nil {
		t.Fatalf("decode spec rows: %v", err)
	}
	byID := map[string]catalogSpecRow{}
	for _, row := range rows {
		byID[row.ID] = row
	}
	if got := byID["t4g.micro"]; got.ImageState != "recorded" || got.ImageID != "ami-0123456789abcdef0" ||
		got.ImageKey != "aws/us-east-1/arm64" {
		t.Fatalf("t4g.micro JSON row = %+v, want a recorded aws/us-east-1/arm64 image", got)
	}
	if got := byID["t3.micro"]; got.ImageState != "missing" || got.ImageID != "" {
		t.Fatalf("t3.micro JSON row = %+v, want a missing image", got)
	}
}

// TestR66MissingImageNamesTheRecordingVerb is R66.3: an unrecorded image is
// reported as missing on both views, naming `catalog set-image` and its flags.
func TestR66MissingImageNamesTheRecordingVerb(t *testing.T) {
	store := newTestStore(t)
	deps := catalogDeps{store: store}

	out, err := runCommand(newCatalogListVerb(deps))
	if err != nil {
		t.Fatalf("catalog list: %v", err)
	}
	if !strings.Contains(out, "image=missing") {
		t.Fatalf("an empty image table was not reported as missing: %q", out)
	}
	// The absent record is named and the recording verb is printed with the
	// flags it needs: one footer for the table, not a sentence per row.
	if !strings.Contains(out, "james catalog set-image") {
		t.Fatalf("the missing-image report does not name the recording verb: %q", out)
	}
	for _, flag := range []string{"--ami", "--region", "--arch", "--how"} {
		if !strings.Contains(out, flag) {
			t.Fatalf("the missing-image report does not name %q: %q", flag, out)
		}
	}

	// The key form names the missing record and the flags that would create it,
	// instead of answering "unknown spec".
	_, err = runCommand(newCatalogShowVerb(deps), "aws/eu-west-1/arm64")
	if refusalCode(err) != "image_missing" {
		t.Fatalf("show unrecorded key: refusal %v (%q), want image_missing", err, refusalCode(err))
	}
	// The fix line is a separate surface from the message; an operator reads
	// both, so both are checked through the one printer.
	var buf bytes.Buffer
	reportError(&buf, err)
	msg := buf.String()
	for _, want := range []string{"james catalog set-image", "--ami", "--region", "--arch", "--how", "aws/eu-west-1/arm64"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("image_missing refusal %q does not name %q", msg, want)
		}
	}
}
