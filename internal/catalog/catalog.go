// Package catalog is the offline instance-spec catalog (R30 / JMS-38 ruling 7).
//
// A versioned seed is embedded in the binary; an optional user overlay is read
// from a caller-supplied path. Both are decoded strictly, validated, then
// deep-merged with the user's values winning per spec, per volume type and per
// price region. A read creates no file; enrichment is pure. Refresh is the only
// provider path and an explicit owner action through internal/runner.
package catalog

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/algoboy-kevin/go-james/internal/runner"
)

// SchemaVersion is the exact catalog schema version this binary understands.
// There is no coercion: an unknown version is refused, and a bump needs an
// explicit migration, never a silent upgrade.
const SchemaVersion = "1.0"

// DefaultRegion is the region a caller gets when it names none.
const DefaultRegion = "us-east-1"

// wildcardRegion is the fallback region for a price, mirroring the reference
// plugin's region -> "*" -> none resolution.
const wildcardRegion = "*"

// rateSource is the declared rate source written by Enrich.
const rateSource = "catalog"

// driverTimeout is the per-call deadline for an explicit refresh.
const driverTimeout = 60 * time.Second

//go:embed specs.json
var seedBytes []byte

// EmbeddedSeed returns a copy of the version-controlled seed. The seed is
// compiled in so draft enrichment never needs to locate a source-tree file.
func EmbeddedSeed() []byte { return append([]byte(nil), seedBytes...) }

// Price is one region's regional price metadata. Day is hour * 24; a missing
// stopped_day is represented by nil, not by zero.
type Price struct {
	Hour       float64  `json:"hour"`
	Day        float64  `json:"day"`
	StoppedDay *float64 `json:"stopped_day,omitempty"`
	Source     string   `json:"source"`
	Date       string   `json:"date"`
}

// Entry is one instance spec. ID is the stable key, InstanceType is the
// provider's size slug, and Prices is keyed by region (or "*" as fallback).
type Entry struct {
	ID           string           `json:"id"`
	InstanceType string           `json:"instance_type"`
	Provider     string           `json:"provider"`
	Arch         string           `json:"arch,omitempty"`
	VCPU         int              `json:"vcpu"`
	RAMMB        int              `json:"ram_mb"`
	DiskGB       *int             `json:"disk_gb,omitempty"`
	Date         string           `json:"date"`
	Prices       map[string]Price `json:"prices"`
}

// Price resolves a region to its own price, then to the wildcard price.
func (e Entry) Price(region string) (Price, bool) {
	if p, ok := e.Prices[region]; ok {
		return p, true
	}
	if p, ok := e.Prices[wildcardRegion]; ok {
		return p, true
	}
	return Price{}, false
}

// Catalog is one validated, merged catalog; Overlay records whether a user file
// took part in the merge, and Source/RefreshAt carry provenance.
type Catalog struct {
	SchemaVersion string                 `json:"schema_version"`
	Specs         map[string]Entry       `json:"specs"`
	VolumeTypes   map[string]VolumeEntry `json:"volume_types,omitempty"`
	Source        string                 `json:"source,omitempty"`
	RefreshAt     string                 `json:"refresh_at,omitempty"`
	Overlay       bool                   `json:"overlay,omitempty"`
}

// Error is a stable, machine-readable refusal. Code is the value callers
// branch on; Message and Fix are already ordered for an A7 refusal line.
type Error struct {
	Code    string
	Message string
	Fix     string
}

func (e *Error) Error() string { return e.Message }

// document is the strict on-disk shape; every nested spec, volume type and price rejects unknown keys.
type document struct {
	SchemaVersion string                     `json:"schema_version"`
	Specs         map[string]json.RawMessage `json:"specs"`
	VolumeTypes   map[string]json.RawMessage `json:"volume_types,omitempty"`
	Source        string                     `json:"source,omitempty"`
	RefreshAt     string                     `json:"refresh_at,omitempty"`
	Overlay       bool                       `json:"overlay,omitempty"`
}

// Load reads the seed and optional user overlay, validates, merges and
// re-validates them. A missing file is no error; a malformed one is.
func Load(seedPath, userPath string) (*Catalog, error) {
	seed, err := os.ReadFile(seedPath)
	if err != nil {
		return nil, fmt.Errorf("catalog: read seed %q: %w", seedPath, err)
	}
	user, err := readOptional(userPath)
	if err != nil {
		return nil, err
	}
	return LoadBytes(seed, user)
}

// LoadEmbedded is the offline path: the embedded seed plus an optional overlay.
func LoadEmbedded(userPath string) (*Catalog, error) {
	user, err := readOptional(userPath)
	if err != nil {
		return nil, err
	}
	return LoadBytes(EmbeddedSeed(), user)
}

// Apply is the read side of catalog apply: the merged catalog, no provider call.
func Apply(seedPath, userPath string) (*Catalog, error) { return Load(seedPath, userPath) }

func readOptional(path string) ([]byte, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err == nil {
		return data, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return nil, fmt.Errorf("catalog: read user overlay %q: %w", path, err)
}

// LoadBytes is the pure core of Load: strict decode, validate, deep merge,
// validate the merged result. It reads no path and starts no process.
func LoadBytes(seed, user []byte) (*Catalog, error) {
	base, err := parseDocument(seed, "seed")
	if err != nil {
		return nil, err
	}
	if len(user) == 0 {
		if err := base.Validate(); err != nil {
			return nil, err
		}
		base.Overlay = false
		return base, nil
	}
	overlay, err := parseDocument(user, "user overlay")
	if err != nil {
		return nil, err
	}
	merged := merge(base, overlay)
	if err := merged.Validate(); err != nil {
		return nil, err
	}
	return merged, nil
}

// Validate checks every rule on an already-decoded catalog. Errors name the
// offending spec id and field; they never collapse to a bare "invalid catalog".
func (c *Catalog) Validate() error {
	if c == nil {
		return fmt.Errorf("catalog: nil catalog")
	}
	if c.SchemaVersion != SchemaVersion {
		return fmt.Errorf("catalog: field %q: version %q is not supported; exact match %q required",
			"schema_version", c.SchemaVersion, SchemaVersion)
	}
	if len(c.Specs) == 0 && len(c.VolumeTypes) == 0 {
		return fmt.Errorf("catalog: field %q: no specs or volume types; a catalog must have at least one entry", "specs")
	}
	if err := c.validateVolumeTypes(); err != nil {
		return err
	}
	for _, id := range sortedIDs(c.Specs) {
		e := c.Specs[id]
		if id == "" || strings.TrimSpace(id) != id {
			return fmt.Errorf("catalog: spec %q field %q: id must be a non-empty trimmed string", id, "id")
		}
		if e.ID != id {
			return fmt.Errorf("catalog: spec %q field %q: %q does not match its key", id, "id", e.ID)
		}
		if e.InstanceType == "" {
			return fmt.Errorf("catalog: spec %q field %q: instance type is required", id, "instance_type")
		}
		if e.Provider == "" {
			return fmt.Errorf("catalog: spec %q field %q: provider is required", id, "provider")
		}
		if e.Arch != "" && strings.TrimSpace(e.Arch) == "" {
			return fmt.Errorf("catalog: spec %q field %q: arch may be empty but not blank", id, "arch")
		}
		if e.VCPU < 0 {
			return fmt.Errorf("catalog: spec %q field %q: must be non-negative, got %d", id, "vcpu", e.VCPU)
		}
		if e.RAMMB < 0 {
			return fmt.Errorf("catalog: spec %q field %q: must be non-negative, got %d", id, "ram_mb", e.RAMMB)
		}
		if e.DiskGB != nil && *e.DiskGB < 0 {
			return fmt.Errorf("catalog: spec %q field %q: must be non-negative, got %d", id, "disk_gb", *e.DiskGB)
		}
		if err := validateDate(e.Date); err != nil {
			return fmt.Errorf("catalog: spec %q field %q: %v", id, "date", err)
		}
		for _, region := range sortedRegions(e.Prices) {
			p := e.Prices[region]
			if region == "" || strings.TrimSpace(region) != region {
				return fmt.Errorf("catalog: spec %q field %q: region key must be non-empty and trimmed", id, "prices.region")
			}
			if !finitePositive(p.Hour) {
				return fmt.Errorf("catalog: spec %q field %q: must be a finite positive number, got %v", id, "prices."+region+".hour", p.Hour)
			}
			if !finitePositive(p.Day) {
				return fmt.Errorf("catalog: spec %q field %q: must be a finite positive number, got %v", id, "prices."+region+".day", p.Day)
			}
			if p.StoppedDay != nil && !finiteNonNegative(*p.StoppedDay) {
				return fmt.Errorf("catalog: spec %q field %q: must be a finite non-negative number, got %v", id, "prices."+region+".stopped_day", *p.StoppedDay)
			}
			if strings.TrimSpace(p.Source) == "" {
				return fmt.Errorf("catalog: spec %q field %q: source is required", id, "prices."+region+".source")
			}
			if err := validateDate(p.Date); err != nil {
				return fmt.Errorf("catalog: spec %q field %q: %v", id, "prices."+region+".date", err)
			}
		}
	}
	return nil
}

// List returns matching entries sorted by id. An empty filter lists all;
// otherwise a filter matches a provider exactly or an id substring.
func (c *Catalog) List(filter string) []Entry {
	if c == nil {
		return nil
	}
	out := make([]Entry, 0, len(c.Specs))
	for _, id := range sortedIDs(c.Specs) {
		e := c.Specs[id]
		if filter == "" || strings.EqualFold(e.Provider, filter) || strings.Contains(strings.ToLower(id), strings.ToLower(filter)) {
			out = append(out, cloneEntry(e))
		}
	}
	return out
}

// Get returns a copy of one entry by stable id.
func (c *Catalog) Get(id string) (Entry, bool) {
	if c == nil {
		return Entry{}, false
	}
	e, ok := c.Specs[id]
	if !ok {
		return Entry{}, false
	}
	return cloneEntry(e), true
}

// Price resolves a spec's regional price through the wildcard fallback.
func (c *Catalog) Price(id, region string) (Price, bool) {
	e, ok := c.Get(id)
	if !ok {
		return Price{}, false
	}
	return e.Price(region)
}

// InstanceSource returns the raw `source` string of the catalog row that prices
// instanceType in region, or "" when no row prices it (R50/S14 §3). It matches
// the stable spec id first and the provider's instance_type second, because a
// card records the observed size while the catalog keys rows by spec id. The
// raw string is classified by the caller; an unattributable row stays visible
// rather than being guessed at here.
func (c *Catalog) InstanceSource(instanceType, region string) string {
	if c == nil {
		return ""
	}
	key := strings.TrimSpace(instanceType)
	if key == "" {
		return ""
	}
	if entry, ok := c.Get(key); ok {
		if price, priced := entry.Price(strings.TrimSpace(region)); priced {
			return price.Source
		}
		return ""
	}
	for _, id := range sortedIDs(c.Specs) {
		entry := c.Specs[id]
		if entry.InstanceType != key {
			continue
		}
		if price, priced := entry.Price(strings.TrimSpace(region)); priced {
			return price.Source
		}
	}
	return ""
}

// VolumeSource returns the raw `source` string of the catalog row that prices a
// volume type in region, or "" when the type or region is unpriced.
func (c *Catalog) VolumeSource(volumeType, region string) string {
	if c == nil {
		return ""
	}
	price, ok := c.VolumePrice(strings.TrimSpace(volumeType), strings.TrimSpace(region))
	if !ok {
		return ""
	}
	return price.Source
}

// KnownIDs returns all stable ids in sorted order, for refusal messages.
func (c *Catalog) KnownIDs() []string { return sortedIDs(c.Specs) }

// SetPrice sets the wildcard hourly price of one spec, recomputing day as
// hour * 24. It refuses an unknown id or a non-positive price and leaves the
// catalog untouched when it refuses. It writes no file.
func (c *Catalog) SetPrice(id string, price float64) error {
	if c == nil {
		return fmt.Errorf("catalog: nil catalog")
	}
	e, ok := c.Specs[id]
	if !ok {
		return &Error{
			Code:    "unknown_spec",
			Message: fmt.Sprintf("unknown spec %q: known specs are %s", id, strings.Join(c.KnownIDs(), ", ")),
			Fix:     "run 'james catalog list' to see the known specs",
		}
	}
	if !finitePositive(price) {
		return &Error{
			Code:    "invalid_price",
			Message: fmt.Sprintf("spec %q: price %v must be a finite positive number", id, price),
			Fix:     "pass a positive --hour value",
		}
	}
	p := e.Prices[wildcardRegion]
	p.Hour = price
	p.Day = price * 24
	if strings.TrimSpace(p.Source) == "" {
		p.Source = "set-price"
	}
	if p.Date == "" {
		p.Date = e.Date
	}
	if e.Prices == nil {
		e.Prices = map[string]Price{}
	}
	e.Prices[wildcardRegion] = p
	c.Specs[id] = e
	return c.Validate()
}

// RefreshArgs returns the explicit argv for an AWS refresh. With no caller
// args it uses the pinned default; otherwise the caller's argv follows the
// fixed profile prefix. The program literal is always "aws".
func RefreshArgs(args ...string) []string {
	argv := []string{"--profile", "default"}
	if len(args) == 0 {
		return append(argv, "ec2", "describe-instance-types", "--output", "json")
	}
	return append(argv, args...)
}

// Refresh is the only provider path in the catalog. It is an explicit owner
// action: callers must never invoke it from new, list, show, set-price or
// apply. The runner result must be a catalog-shaped JSON document; it is
// validated and deep-merged over the embedded seed, and returned without
// writing a file.
func Refresh(ctx context.Context, r runner.Runner, args ...string) (*Catalog, error) {
	if r == nil {
		return nil, &Error{
			Code:    "runner_unavailable",
			Message: "catalog refresh has no runner",
			Fix:     "rebuild james with the process seam wired",
		}
	}
	res, err := r.Run(ctx, runner.Invocation{
		Program: "aws",
		Args:    RefreshArgs(args...),
		Timeout: driverTimeout,
	})
	if err != nil {
		return nil, fmt.Errorf("catalog: refresh: %w", err)
	}
	if res.RC != 0 {
		return nil, fmt.Errorf("catalog: refresh: aws exited %d: %s", res.RC, strings.TrimSpace(string(res.Stderr)))
	}
	overlay, err := parseDocument(res.Stdout, "refresh result")
	if err != nil {
		return nil, err
	}
	base, err := LoadBytes(EmbeddedSeed(), nil)
	if err != nil {
		return nil, err
	}
	merged := merge(base, overlay)
	merged.Source = overlay.Source
	if merged.Source == "" {
		merged.Source = "refresh"
	}
	merged.RefreshAt = overlay.RefreshAt
	if err := merged.Validate(); err != nil {
		return nil, err
	}
	return merged, nil
}

// Enrich fills catalog-derived facts into a flat map of card field names. It
// is pure string work: no file read, no provider call, no process spawn. A
// missing regional price is a refusal with a fix line, never a silent blank.
func Enrich(card map[string]string, spec Entry, region string) (map[string]string, error) {
	price, ok := spec.Price(region)
	if !ok {
		return nil, &Error{
			Code:    "catalog_price_missing",
			Message: fmt.Sprintf("spec %q has no price for region %q", spec.ID, region),
			Fix:     fmt.Sprintf("run 'james catalog set-price %s --region %s --hourly N' to set a price", spec.ID, region),
		}
	}
	out := make(map[string]string, len(card)+7)
	for k, v := range card {
		out[k] = v
	}
	disk := "unspecified"
	if spec.DiskGB != nil {
		disk = strconv.Itoa(*spec.DiskGB) + " GB"
	}
	out["provider_id"] = spec.ID
	out["size"] = spec.InstanceType
	out["specs"] = fmt.Sprintf("%d vCPU / %d MB RAM / %s / %s disk", spec.VCPU, spec.RAMMB, spec.Arch, disk)
	out["hourly_rate"] = strconv.FormatFloat(price.Hour, 'f', -1, 64)
	out["rate_source"] = rateSource
	// The how names a command the operator can run: the evidence resolver
	// accepts a command reference, not a synthesized catalog id plus price
	// date. `james catalog show` prints the spec and, per region, the price
	// source and date, so the provenance stays checkable.
	out["how"] = "james catalog show " + spec.ID
	return out, nil
}

// parseDocument strictly decodes and validates one catalog document.
func parseDocument(data []byte, label string) (*Catalog, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("catalog: %s: empty document", label)
	}
	var doc document
	if err := decodeStrict(data, &doc); err != nil {
		return nil, fmt.Errorf("catalog: %s: %w", label, err)
	}
	if doc.SchemaVersion != SchemaVersion {
		return nil, fmt.Errorf("catalog: %s field %q: version %q is not supported; exact match %q required",
			label, "schema_version", doc.SchemaVersion, SchemaVersion)
	}
	if len(doc.Specs) == 0 && len(doc.VolumeTypes) == 0 {
		return nil, fmt.Errorf("catalog: %s field %q: no specs or volume types; a catalog must have at least one entry", label, "specs")
	}
	c := &Catalog{
		SchemaVersion: doc.SchemaVersion,
		Specs:         make(map[string]Entry, len(doc.Specs)),
		Source:        doc.Source,
		RefreshAt:     doc.RefreshAt,
		Overlay:       doc.Overlay,
	}
	volumes, err := parseVolumeTypes(doc.VolumeTypes, label)
	if err != nil {
		return nil, err
	}
	c.VolumeTypes = volumes
	for _, id := range rawKeys(doc.Specs) {
		raw := doc.Specs[id]
		if id == "" || strings.TrimSpace(id) != id {
			return nil, fmt.Errorf("catalog: %s spec %q field %q: id must be a non-empty trimmed string", label, id, "id")
		}
		var fields map[string]json.RawMessage
		if err := decodeStrict(raw, &fields); err != nil {
			return nil, fmt.Errorf("catalog: %s spec %q: %w", label, id, err)
		}
		if err := requireKeys(fields, "id", "instance_type", "provider", "vcpu", "ram_mb", "date", "prices"); err != nil {
			return nil, fmt.Errorf("catalog: %s spec %q: %w", label, id, err)
		}
		var e Entry
		if err := decodeStrict(raw, &e); err != nil {
			return nil, fmt.Errorf("catalog: %s spec %q: %w", label, id, err)
		}
		if e.ID != id {
			return nil, fmt.Errorf("catalog: %s spec %q field %q: %q does not match its key", label, id, "id", e.ID)
		}
		var rawPrices map[string]json.RawMessage
		if err := decodeStrict(fields["prices"], &rawPrices); err != nil {
			return nil, fmt.Errorf("catalog: %s spec %q field %q: %w", label, id, "prices", err)
		}
		if len(rawPrices) == 0 {
			return nil, fmt.Errorf("catalog: %s spec %q field %q: prices may be empty only as an absent region map", label, id, "prices")
		}
		e.Prices = make(map[string]Price, len(rawPrices))
		for _, region := range rawKeys(rawPrices) {
			var priceFields map[string]json.RawMessage
			if err := decodeStrict(rawPrices[region], &priceFields); err != nil {
				return nil, fmt.Errorf("catalog: %s spec %q field %q: %w", label, id, "prices."+region, err)
			}
			if err := requireKeys(priceFields, "hour", "day", "source", "date"); err != nil {
				return nil, fmt.Errorf("catalog: %s spec %q field %q: %w", label, id, "prices."+region, err)
			}
			var p Price
			if err := decodeStrict(rawPrices[region], &p); err != nil {
				return nil, fmt.Errorf("catalog: %s spec %q field %q: %w", label, id, "prices."+region, err)
			}
			e.Prices[region] = p
		}
		c.Specs[id] = e
	}
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("catalog: %s: %w", label, err)
	}
	return c, nil
}

// decodeStrict rejects unknown fields and duplicate object keys, and requires
// a single JSON value with no trailing content.
func decodeStrict(data []byte, dst any) error {
	if err := rejectDuplicateKeys(data); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("unexpected trailing JSON value")
		}
		return err
	}
	return nil
}

// rejectDuplicateKeys walks the JSON token stream so a duplicate spec id or
// price region cannot hide behind encoding/json's last-value-wins behaviour.
func rejectDuplicateKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	var walk func() error
	walk = func() error {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		delim, ok := tok.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for dec.More() {
				key, err := dec.Token()
				if err != nil {
					return err
				}
				name, ok := key.(string)
				if !ok {
					return fmt.Errorf("object key is not a string")
				}
				if seen[name] {
					return fmt.Errorf("duplicate key %q", name)
				}
				seen[name] = true
				if err := walk(); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		case '[':
			for dec.More() {
				if err := walk(); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		default:
			return fmt.Errorf("unexpected JSON delimiter %q", delim)
		}
	}
	return walk()
}

func requireKeys(fields map[string]json.RawMessage, names ...string) error {
	for _, name := range names {
		value, ok := fields[name]
		if !ok || len(bytes.TrimSpace(value)) == 0 || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return fmt.Errorf("field %q is required", name)
		}
	}
	return nil
}

func rawKeys(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedIDs(m map[string]Entry) []string {
	out := make([]string, 0, len(m))
	for id := range m {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func sortedRegions(m map[string]Price) []string {
	out := make([]string, 0, len(m))
	for region := range m {
		out = append(out, region)
	}
	sort.Strings(out)
	return out
}

func cloneEntry(e Entry) Entry {
	out := e
	if e.DiskGB != nil {
		disk := *e.DiskGB
		out.DiskGB = &disk
	}
	if e.Prices != nil {
		out.Prices = make(map[string]Price, len(e.Prices))
		for region, p := range e.Prices {
			clone := p
			if p.StoppedDay != nil {
				stopped := *p.StoppedDay
				clone.StoppedDay = &stopped
			}
			out.Prices[region] = clone
		}
	}
	return out
}

// merge applies the overlay entry by entry and price region by price region.
// Only present overlay values win; absent ones keep the seed's value.
func merge(base, overlay *Catalog) *Catalog {
	out := &Catalog{
		SchemaVersion: base.SchemaVersion,
		Specs:         make(map[string]Entry, len(base.Specs)+len(overlay.Specs)),
		VolumeTypes:   mergeVolumeTypes(base.VolumeTypes, overlay.VolumeTypes),
		Source:        base.Source,
		RefreshAt:     base.RefreshAt,
		Overlay:       true,
	}
	for id, e := range base.Specs {
		out.Specs[id] = cloneEntry(e)
	}
	for id, e := range overlay.Specs {
		if current, ok := out.Specs[id]; ok {
			out.Specs[id] = overlayEntry(current, e)
			continue
		}
		out.Specs[id] = cloneEntry(e)
	}
	if overlay.Source != "" {
		out.Source = overlay.Source
	}
	if overlay.RefreshAt != "" {
		out.RefreshAt = overlay.RefreshAt
	}
	return out
}

func overlayEntry(base, over Entry) Entry {
	out := cloneEntry(base)
	if over.ID != "" {
		out.ID = over.ID
	}
	if over.InstanceType != "" {
		out.InstanceType = over.InstanceType
	}
	if over.Provider != "" {
		out.Provider = over.Provider
	}
	if over.Arch != "" {
		out.Arch = over.Arch
	}
	if over.VCPU != 0 {
		out.VCPU = over.VCPU
	}
	if over.RAMMB != 0 {
		out.RAMMB = over.RAMMB
	}
	if over.DiskGB != nil {
		disk := *over.DiskGB
		out.DiskGB = &disk
	}
	if over.Date != "" {
		out.Date = over.Date
	}
	if len(over.Prices) != 0 {
		if out.Prices == nil {
			out.Prices = map[string]Price{}
		}
		for region, p := range over.Prices {
			clone := p
			if p.StoppedDay != nil {
				stopped := *p.StoppedDay
				clone.StoppedDay = &stopped
			}
			out.Prices[region] = clone
		}
	}
	return out
}

func finitePositive(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}

func finiteNonNegative(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

func validateDate(value string) error {
	if value == "" {
		return fmt.Errorf("date is required")
	}
	parsed, err := time.Parse("2006-01-02", value)
	if err != nil {
		return fmt.Errorf("%q is not a YYYY-MM-DD date", value)
	}
	if parsed.Format("2006-01-02") != value {
		return fmt.Errorf("%q is not a YYYY-MM-DD date", value)
	}
	return nil
}
