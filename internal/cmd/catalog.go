// Command james: the offline instance-catalog front door (R30 / JMS-60).
//
// The catalog package owns the seed, the overlay, validation, merge and the
// pure enrichment. This file owns only the CLI: argument/flag parsing, the
// store paths, the one user-overlay write and the three versioned --json
// payloads. No verb here starts a process or opens a socket: refresh reads a
// LOCAL file, because R19 bans network I/O outside the runner seam and no
// test can exercise a live fetch.
package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/catalog"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/status"
	"regexp"
)

const catalogName = "catalog"

// monthlyHours is the only rate consistency rule the overlay needs: a month
// is 30 days of 24 hours. --monthly is checked, never stored; the catalog
// schema carries hour and day only.
const monthlyHours = 24 * 30

// catalogDeps is the seam set that keeps every path inside a temp store. The
// zero store resolves to ~/.james at run time; the zero seed uses the embedded
// seed. A nil readStore/writeCard resolves to the real store reader/writer.
type catalogDeps struct {
	store     string
	seedPath  string
	readStore ReadStore
	writeCard func(name string, data []byte) error
	now       func() string
}

func defaultCatalogDeps() catalogDeps {
	return catalogDeps{
		writeCard: func(name string, data []byte) error { return storeWriter{}.Write(name, data) },
		now:       func() string { return time.Now().UTC().Format(time.RFC3339) },
	}
}

// NewCatalogVerb registers the catalog group on the root command. It has no
// --json of its own: only the three payload verbs under it do.
func NewCatalogVerb() *cobra.Command {
	return newCatalogVerb(defaultCatalogDeps())
}

func newCatalogVerb(d catalogDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   catalogName,
		Short: "list, inspect and maintain the offline instance catalog",
	}
	cmd.AddCommand(
		newCatalogListVerb(d),
		newCatalogShowVerb(d),
		newCatalogSetPriceVerb(d),
		newCatalogSetImageVerb(d),
		newCatalogShowImageVerb(d),
		newCatalogRefreshVerb(d),
		newCatalogApplyVerb(d),
	)
	return cmd
}

// overlayPath is the one user-writable catalog path: <store>/catalog.json.
// The embedded seed is never a write target.
func (d catalogDeps) overlayPath() (string, error) {
	root := d.store
	if root == "" {
		resolved, err := resolveStore("")
		if err != nil {
			return "", err
		}
		root = resolved
	}
	if !filepath.IsAbs(root) {
		return "", fmt.Errorf("catalog store %q is not an absolute path", root)
	}
	return filepath.Join(root, "catalog.json"), nil
}

func (d catalogDeps) seedBytes() ([]byte, error) {
	if d.seedPath == "" {
		return catalog.EmbeddedSeed(), nil
	}
	return os.ReadFile(d.seedPath)
}

func (d catalogDeps) load() (*catalog.Catalog, error) {
	overlay, err := d.overlayPath()
	if err != nil {
		return nil, err
	}
	if d.seedPath == "" {
		return catalog.LoadEmbedded(overlay)
	}
	return catalog.Load(d.seedPath, overlay)
}

func (d catalogDeps) seedCatalog() (*catalog.Catalog, error) {
	if d.seedPath == "" {
		return catalog.LoadBytes(catalog.EmbeddedSeed(), nil)
	}
	return catalog.Load(d.seedPath, "")
}

// catalogRefuse is the single refusal shape: one text diagnostic on stderr
// through reportError, or one refusal envelope on stdout when --json was
// asked for. The envelope message names the verb so a viewer can route it.
func catalogRefuse(c *cobra.Command, verb string, asJSON bool, code, message, fix string) error {
	if asJSON {
		finding := output.Finding{Code: code, Message: verb + ": " + message, Fix: fix}
		if err := emitEnvelope(c, verb, false, finding, 1); err != nil {
			return err
		}
		return &verbError{name: verb, err: &exitStatus{code: 1}}
	}
	return &verbError{name: verb, err: &refusalError{Code: code, Message: message, Fix: fix}}
}

func catalogJSON(c *cobra.Command, verb string) (bool, error) {
	asJSON, err := c.Flags().GetBool("json")
	if err != nil {
		return false, &verbError{name: verb, err: err}
	}
	return asJSON, nil
}

// catalogSpecRow is the list/refresh row: the fields R30 asks for plus the
// entry's provenance. `source` says seed or user overlay, not the rate's
// provider, so a viewer never mistakes an overlay for a cloud read.
// `price_source` is the per-region entry's own source, which is the string
// `catalog show` prints for that region (R65.1). `image_*` carries the spec's
// image state for the listed region and the spec's architecture (R66.2).
type catalogSpecRow struct {
	ID           string  `json:"id"`
	InstanceType string  `json:"instance_type"`
	Provider     string  `json:"provider"`
	Arch         string  `json:"arch"`
	VCPU         int     `json:"vcpu"`
	RAMMB        int     `json:"ram_mb"`
	DiskGB       *int    `json:"disk_gb,omitempty"`
	PriceHour    float64 `json:"price_hour"`
	Source       string  `json:"source"`
	PriceSource  string  `json:"price_source"`
	ImageKey     string  `json:"image_key,omitempty"`
	ImageID      string  `json:"image_id,omitempty"`
	ImageState   string  `json:"image_state,omitempty"`
}

func catalogRows(cat, seed *catalog.Catalog, region string) []catalogSpecRow {
	rows := make([]catalogSpecRow, 0, len(cat.Specs))
	for _, entry := range cat.List("") {
		price, priced := entry.Price(region)
		priceSource := price.Source
		if !priced {
			// No per-region entry and no wildcard: there is no provenance to
			// print, and a blank column reads as a missing value rather than
			// as an unpriced spec.
			priceSource = "unpriced"
		}
		rows = append(rows, catalogSpecRow{
			ID:           entry.ID,
			InstanceType: entry.InstanceType,
			Provider:     entry.Provider,
			Arch:         entry.Arch,
			VCPU:         entry.VCPU,
			RAMMB:        entry.RAMMB,
			DiskGB:       entry.DiskGB,
			PriceHour:    price.Hour,
			Source:       catalogEntrySource(cat, seed, entry.ID),
			PriceSource:  priceSource,
		})
	}
	return rows
}

// annotateCatalogImages fills each row's image state for the listed region and
// the spec's own architecture, so `catalog list` answers the same question
// `james new` asks when it resolves an image (R66.2). A row whose arch the table
// does not price is "missing", never silently blank.
func annotateCatalogImages(rows []catalogSpecRow, table *catalog.ImageTable, region string) {
	for i := range rows {
		rows[i].ImageKey = catalog.ImageKey(rows[i].Provider, region, rows[i].Arch)
		if entry, ok := table.Entry(rows[i].Provider, region, rows[i].Arch); ok {
			rows[i].ImageID = entry.ID
			rows[i].ImageState = "recorded"
			continue
		}
		rows[i].ImageID = ""
		rows[i].ImageState = "missing"
	}
}

// imageColumn is the trailing list column: the recorded id, "missing", or "" for
// a row that was not annotated (the refresh preview).
func (r catalogSpecRow) imageColumn() string {
	switch {
	case r.ImageID != "":
		return "image=" + r.ImageID
	case r.ImageState == "missing":
		return "image=missing"
	default:
		return ""
	}
}

// catalogEntrySource compares a merged entry with the shipped seed rather
// than trusting the document's overlay bit: an overlay may be present but
// leave a given spec untouched.
func catalogEntrySource(cat, seed *catalog.Catalog, id string) string {
	entry, ok := cat.Get(id)
	if !ok {
		return ""
	}
	if seed == nil {
		return "seed"
	}
	shipped, ok := seed.Get(id)
	if !ok || reflect.DeepEqual(entry, shipped) {
		return "seed"
	}
	return "user overlay"
}

func catalogDisk(entry catalog.Entry) string {
	if entry.DiskGB == nil {
		return "unspecified"
	}
	return fmt.Sprintf("%d GB", *entry.DiskGB)
}

func knownOrNone(ids []string) string {
	if len(ids) == 0 {
		return "none"
	}
	return strings.Join(ids, ", ")
}

// catalogVolumeSource mirrors catalogEntrySource for the volume section: a
// merged entry identical to the shipped seed is "seed" whatever the document's
// overlay bit says, so a viewer never mistakes an overlay for shipped data.
func catalogVolumeSource(cat, seed *catalog.Catalog, id string) string {
	entry, ok := cat.VolumeType(id)
	if !ok {
		return ""
	}
	if seed == nil {
		return "seed"
	}
	shipped, ok := seed.VolumeType(id)
	if !ok || reflect.DeepEqual(entry, shipped) {
		return "seed"
	}
	return "user overlay"
}

// showVolumeType prints one volume type the way instance rates print: per
// region, the rate, its source and its date (R44.4). The rate is per GB per
// month because that is the one granularity the catalog carries (S11 §5.1).
func showVolumeType(c *cobra.Command, verb string, asJSON bool, entry catalog.VolumeEntry, source string) error {
	if asJSON {
		return emitEnvelope(c, verb, true, nil, ExitOK,
			output.Field{Name: "spec", Value: entry},
			output.Field{Name: "source", Value: source},
			output.Field{Name: "findings", Value: []output.Finding{}},
		)
	}
	fmt.Fprintf(c.OutOrStdout(), "volume_type: %s\ndate: %s\nsource: %s\n", entry.ID, entry.Date, source)
	regions := make([]string, 0, len(entry.Prices))
	for region := range entry.Prices {
		regions = append(regions, region)
	}
	sort.Strings(regions)
	for _, region := range regions {
		price := entry.Prices[region]
		fmt.Fprintf(c.OutOrStdout(), "volume %s: %.4f/GB-month (%s, %s)\n",
			region, price.PerGBMonth, price.Source, price.Date)
	}
	return nil
}

// newCatalogListVerb builds `james catalog list [--json] [--region r]`.
func newCatalogListVerb(d catalogDeps) *cobra.Command {
	verb := catalogName + " list"
	cmd := &cobra.Command{Use: "list", Short: "list the offline instance specs", Args: cobra.NoArgs}
	cmd.Flags().String("region", catalog.DefaultRegion, "region whose price is shown")
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope")
	cmd.RunE = func(c *cobra.Command, args []string) error {
		asJSON, err := catalogJSON(c, verb)
		if err != nil {
			return err
		}
		region, err := c.Flags().GetString("region")
		if err != nil {
			return &verbError{name: verb, err: err}
		}
		cat, err := d.load()
		if err != nil {
			return catalogRefuse(c, verb, asJSON, "catalog_unreadable", err.Error(),
				"check the offline catalog file, or run 'james catalog list --json' to inspect the seed")
		}
		seed, err := d.seedCatalog()
		if err != nil {
			return catalogRefuse(c, verb, asJSON, "catalog_unreadable", err.Error(),
				"check the shipped seed and run 'james catalog list' again")
		}
		path, err := d.imagesPath()
		if err != nil {
			return catalogRefuse(c, verb, asJSON, "image_table_unreadable", err.Error(),
				"run 'james init' first, then check the store directory is readable")
		}
		images, err := catalog.LoadImages(path)
		if err != nil {
			return catalogRefuse(c, verb, asJSON, "image_table_invalid", err.Error(),
				"fix or remove "+path+", then run 'james catalog list' again")
		}
		rows := catalogRows(cat, seed, region)
		annotateCatalogImages(rows, images, region)
		if asJSON {
			return emitEnvelope(c, verb, true, nil, ExitOK,
				output.Field{Name: "specs", Value: rows},
				output.Field{Name: "findings", Value: []output.Finding{}},
			)
		}
		missing := 0
		for _, row := range rows {
			// The rate's provenance is the per-region entry's source, the same
			// string `catalog show` prints for that region (R65.1); the image
			// stays a trailing column so the pinned columns keep their shape.
			line := fmt.Sprintf("%s  %s  %s  %d vCPU / %d MB RAM / %s  %.4f/h  %s",
				row.ID, row.InstanceType, row.Provider, row.VCPU, row.RAMMB,
				row.Arch, row.PriceHour, row.PriceSource)
			if column := row.imageColumn(); column != "" {
				line += "  " + column
			}
			fmt.Fprintln(c.OutOrStdout(), line)
			if row.ImageState == "missing" {
				missing++
			}
		}
		if missing != 0 {
			// R66.3: the absent record is named, and the verb that creates one
			// is printed with the flags it needs, once for the whole table.
			fmt.Fprintf(c.OutOrStdout(),
				"image: %d spec(s) have no image recorded for %s; record one with "+
					"'james catalog set-image --adapter <adapter> --region %s --arch <arch> --ami <id> --how \"<command>\"'\n",
				missing, region, region)
		}
		return nil
	}
	return cmd
}

// newCatalogShowVerb builds `james catalog show <spec-id> [--json]`.
func newCatalogShowVerb(d catalogDeps) *cobra.Command {
	verb := catalogName + " show"
	cmd := &cobra.Command{Use: "show <spec-id|volume-type>", Short: "print one offline spec or volume type in full", Args: cobra.ExactArgs(1)}
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope")
	cmd.RunE = func(c *cobra.Command, args []string) error {
		asJSON, err := catalogJSON(c, verb)
		if err != nil {
			return err
		}
		cat, err := d.load()
		if err != nil {
			return catalogRefuse(c, verb, asJSON, "catalog_unreadable", err.Error(),
				"check the offline catalog file and run 'james catalog list' to see the seed")
		}
		seed, err := d.seedCatalog()
		if err != nil {
			return catalogRefuse(c, verb, asJSON, "catalog_unreadable", err.Error(),
				"check the shipped seed and run 'james catalog list' again")
		}
		entry, ok := cat.Get(args[0])
		if !ok {
			// R44.4: a volume type is shown by the same verb, so an operator
			// reads the rate the bill was computed from beside the instance
			// prices. The frozen envelope keeps its three members; the volume
			// entry is the entity under `spec`.
			if volume, priced := cat.VolumeType(args[0]); priced {
				return showVolumeType(c, verb, asJSON, volume, catalogVolumeSource(cat, seed, volume.ID))
			}
			// R66.1: an image is addressed by the key set-image wrote, so the
			// one input that decides what OS boots is reachable here too.
			if adapterName, region, arch, isKey := catalogImageKeyParts(args[0]); isKey {
				return showCatalogImage(c, verb, asJSON, d, adapterName, region, arch)
			}
			return catalogRefuse(c, verb, asJSON, "unknown_spec",
				fmt.Sprintf("unknown spec or volume type %q: known specs are %s; known volume types are %s; image keys are <adapter>/<region>/<arch>",
					args[0], knownOrNone(cat.KnownIDs()), knownOrNone(cat.KnownVolumeTypes())),
				"run 'james catalog list' to choose a known spec")
		}
		source := catalogEntrySource(cat, seed, entry.ID)
		if asJSON {
			return emitEnvelope(c, verb, true, nil, ExitOK,
				output.Field{Name: "spec", Value: entry},
				output.Field{Name: "source", Value: source},
				output.Field{Name: "findings", Value: []output.Finding{}},
			)
		}
		fmt.Fprintf(c.OutOrStdout(), "id: %s\ninstance_type: %s\nprovider: %s\narch: %s\n"+
			"vcpu: %d\nram_mb: %d\ndisk: %s\nsource: %s\n",
			entry.ID, entry.InstanceType, entry.Provider, entry.Arch,
			entry.VCPU, entry.RAMMB, catalogDisk(entry), source)
		regions := make([]string, 0, len(entry.Prices))
		for region := range entry.Prices {
			regions = append(regions, region)
		}
		sort.Strings(regions)
		for _, region := range regions {
			price := entry.Prices[region]
			fmt.Fprintf(c.OutOrStdout(), "price %s: %.4f/h (%.4f/day, %s, %s)\n",
				region, price.Hour, price.Day, price.Source, price.Date)
		}
		return nil
	}
	return cmd
}

// catalogOverlayDoc is the on-disk shape of the user overlay. A generated
// overlay always carries a full spec entry, so the strict decoder can see
// every required field; absent overlay fields keep the seed's value at merge.
// The volume section follows the same rule: one complete entry per type.
type catalogOverlayDoc struct {
	SchemaVersion string                         `json:"schema_version"`
	Source        string                         `json:"source,omitempty"`
	RefreshAt     string                         `json:"refresh_at,omitempty"`
	Overlay       bool                           `json:"overlay,omitempty"`
	Specs         map[string]catalog.Entry       `json:"specs,omitempty"`
	VolumeTypes   map[string]catalog.VolumeEntry `json:"volume_types,omitempty"`
}

// newCatalogSetPriceVerb builds the text-only overlay write verb. It never
// edits the embedded seed and never writes a card. S11 §5.2: the volume form
// sits beside the instance form on this one verb, sharing the region flag, the
// validation and the refusal shape — a second verb would be a second surface
// for a write path that is already reachable.
func newCatalogSetPriceVerb(d catalogDeps) *cobra.Command {
	verb := catalogName + " set-price"
	cmd := &cobra.Command{
		Use:   "set-price <spec-id|volume-type>",
		Short: "set an instance's hourly price or a volume type's per-GB-month price in the user overlay",
		Args:  cobra.ExactArgs(1),
	}
	cmd.Flags().String("region", catalog.DefaultRegion, "region whose price is set")
	cmd.Flags().Float64("hourly", 0, "instance form: positive hourly rate")
	cmd.Flags().Float64("monthly", 0, "instance form: optional monthly rate; must equal hourly * 720")
	cmd.Flags().Float64("per-gb-month", 0, "volume form: positive per-GB-month rate")
	cmd.RunE = func(c *cobra.Command, args []string) error {
		region, err := c.Flags().GetString("region")
		if err != nil {
			return &verbError{name: verb, err: err}
		}
		hourly, err := c.Flags().GetFloat64("hourly")
		if err != nil {
			return &verbError{name: verb, err: err}
		}
		perGBMonth, err := c.Flags().GetFloat64("per-gb-month")
		if err != nil {
			return &verbError{name: verb, err: err}
		}
		hourlyForm := c.Flags().Changed("hourly")
		volumeForm := c.Flags().Changed("per-gb-month")
		if hourlyForm == volumeForm {
			return catalogRefuse(c, verb, false, "price_form_required",
				"set-price needs exactly one price form: --hourly for an instance spec, --per-gb-month for a volume type",
				"pass --hourly N (instance) or --per-gb-month N (volume), not both")
		}
		if volumeForm {
			if c.Flags().Changed("monthly") {
				return catalogRefuse(c, verb, false, "monthly_inconsistent",
					"--monthly is an instance rate; a volume price is already per GB per month",
					"omit --monthly and pass --per-gb-month N")
			}
			if math.IsNaN(perGBMonth) || math.IsInf(perGBMonth, 0) || perGBMonth <= 0 {
				return catalogRefuse(c, verb, false, "price_invalid",
					fmt.Sprintf("per-GB-month price %v must be a finite positive number", perGBMonth),
					"pass a positive --per-gb-month value")
			}
		} else {
			if math.IsNaN(hourly) || math.IsInf(hourly, 0) || hourly <= 0 {
				return catalogRefuse(c, verb, false, "price_invalid",
					fmt.Sprintf("price %v must be a finite positive number", hourly),
					"pass a positive --hourly value")
			}
			if c.Flags().Changed("monthly") {
				monthly, err := c.Flags().GetFloat64("monthly")
				if err != nil {
					return &verbError{name: verb, err: err}
				}
				if math.IsNaN(monthly) || math.IsInf(monthly, 0) ||
					math.Abs(monthly-hourly*monthlyHours) > 0.01 {
					return catalogRefuse(c, verb, false, "monthly_inconsistent",
						fmt.Sprintf("monthly %v is not consistent with hourly %v (expected %.2f)", monthly, hourly, hourly*monthlyHours),
						"omit --monthly; james derives day = hour * 24 and month = hour * 720")
				}
			}
		}
		path, err := d.overlayPath()
		if err != nil {
			return catalogRefuse(c, verb, false, "overlay_path_invalid", err.Error(),
				"run 'james init' first, or pass an absolute store path")
		}
		seed, err := d.seedBytes()
		if err != nil {
			return catalogRefuse(c, verb, false, "seed_unreadable", err.Error(),
				"check the shipped catalog seed and run 'james catalog list'")
		}
		if volumeForm {
			if err := writeCatalogVolumeOverlay(seed, path, args[0], region, perGBMonth, d.today()); err != nil {
				return catalogWriteRefusal(c, verb, err)
			}
			fmt.Fprintf(c.OutOrStdout(), "set-price: wrote user overlay %s (volume type %s, region %s, per-gb-month %.4f)\n",
				path, args[0], region, perGBMonth)
			return nil
		}
		if err := writeCatalogOverlay(seed, path, args[0], region, hourly); err != nil {
			return catalogWriteRefusal(c, verb, err)
		}
		fmt.Fprintf(c.OutOrStdout(), "set-price: wrote user overlay %s (spec %s, region %s, hourly %.4f)\n",
			path, args[0], region, hourly)
		return nil
	}
	return cmd
}

// catalogWriteRefusal maps an overlay write error to the one refusal shape: a
// stable catalog code when the catalog refused, the write failure otherwise.
func catalogWriteRefusal(c *cobra.Command, verb string, err error) error {
	var refusal *catalog.Error
	if errors.As(err, &refusal) {
		return catalogRefuse(c, verb, false, refusal.Code, refusal.Message, refusal.Fix)
	}
	return catalogRefuse(c, verb, false, "overlay_write_failed", err.Error(),
		"run 'james init' first, then check the store directory is writable")
}

// today is the price date a fresh write stamps: the injected clock's calendar
// day, so a test pins the value and a refusal can never carry an empty date.
func (d catalogDeps) today() string {
	if d.now != nil {
		if stamp := d.now(); len(stamp) >= len("2006-01-02") {
			return stamp[:len("2006-01-02")]
		}
	}
	return time.Now().UTC().Format("2006-01-02")
}

// readOverlay loads the user overlay document beside the seed, refusing a
// malformed one instead of silently rewriting it, and returns the merged live
// catalog the write is computed against.
func readOverlay(seed []byte, path string) (catalogOverlayDoc, *catalog.Catalog, error) {
	if _, err := catalog.LoadBytes(seed, nil); err != nil {
		return catalogOverlayDoc{}, nil, err
	}
	current, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return catalogOverlayDoc{}, nil, fmt.Errorf("read user overlay %q: %w", path, err)
	}
	if len(current) != 0 {
		// Validate the whole document before changing any of it: a malformed
		// overlay is refused rather than silently rewritten.
		if _, err := catalog.LoadBytes(seed, current); err != nil {
			return catalogOverlayDoc{}, nil, &catalog.Error{Code: "overlay_invalid", Message: err.Error(),
				Fix: "fix the user overlay, or move it aside and run 'james catalog list'"}
		}
	}
	doc := catalogOverlayDoc{SchemaVersion: catalog.SchemaVersion, Overlay: true}
	if len(current) != 0 {
		if err := json.Unmarshal(current, &doc); err != nil {
			return catalogOverlayDoc{}, nil, &catalog.Error{Code: "overlay_invalid", Message: err.Error(),
				Fix: "fix the user overlay JSON and run 'james catalog set-price' again"}
		}
	}
	if doc.SchemaVersion != catalog.SchemaVersion {
		return catalogOverlayDoc{}, nil, &catalog.Error{Code: "overlay_invalid",
			Message: fmt.Sprintf("overlay field \"schema_version\": version %q is not supported", doc.SchemaVersion),
			Fix:     "use a catalog overlay with schema_version 1.0"}
	}
	if doc.Specs == nil {
		doc.Specs = make(map[string]catalog.Entry)
	}
	if doc.VolumeTypes == nil {
		doc.VolumeTypes = make(map[string]catalog.VolumeEntry)
	}
	if doc.Source == "" {
		doc.Source = "user overlay"
	}
	live, err := catalog.LoadBytes(seed, current)
	if err != nil {
		return catalogOverlayDoc{}, nil, err
	}
	return doc, live, nil
}

// commitOverlay is the one write: the document must survive strict validation,
// and only then does it replace the overlay file atomically. A refused write
// leaves the previous file untouched.
func commitOverlay(seed []byte, path string, doc catalogOverlayDoc) error {
	data := mustMarshalOverlay(doc)
	if _, err := catalog.LoadBytes(seed, data); err != nil {
		return &catalog.Error{Code: "overlay_invalid", Message: err.Error(),
			Fix: "check the spec id and rate, then run 'james catalog set-price' again"}
	}
	return replaceAtomic(path, data)
}

func writeCatalogOverlay(seed []byte, path, specID, region string, hourly float64) error {
	merged, err := catalog.LoadBytes(seed, nil)
	if err != nil {
		return err
	}
	entry, ok := merged.Get(specID)
	if !ok {
		return &catalog.Error{
			Code:    "unknown_spec",
			Message: fmt.Sprintf("unknown spec %q: known specs are %s", specID, strings.Join(merged.KnownIDs(), ", ")),
			Fix:     "run 'james catalog list' to choose a known spec",
		}
	}
	doc, live, err := readOverlay(seed, path)
	if err != nil {
		return err
	}
	liveEntry, ok := live.Get(specID)
	if !ok {
		liveEntry = entry
	}
	prices := make(map[string]catalog.Price, len(liveEntry.Prices)+1)
	for regionName, price := range liveEntry.Prices {
		prices[regionName] = price
	}
	price := prices[region]
	price.Hour = hourly
	price.Day = hourly * 24
	price.Source = "set-price"
	if price.Date == "" {
		price.Date = liveEntry.Date
	}
	prices[region] = price
	liveEntry.Prices = prices
	doc.Specs[specID] = liveEntry
	return commitOverlay(seed, path, doc)
}

// writeCatalogVolumeOverlay is the volume form of the same write. The type may
// be new: adding a rate for a type outside the seed is how a type stops
// rendering "?" (S11 §5.2). The price carries its own source and date, so the
// overlay stays as checkable as the seed.
func writeCatalogVolumeOverlay(seed []byte, path, volumeType, region string, perGBMonth float64, date string) error {
	doc, live, err := readOverlay(seed, path)
	if err != nil {
		return err
	}
	if err := live.SetVolumePrice(volumeType, region, perGBMonth, date); err != nil {
		return err
	}
	entry, ok := live.VolumeType(volumeType)
	if !ok {
		return &catalog.Error{
			Code:    "unknown_volume_type",
			Message: fmt.Sprintf("volume type %q was not written", volumeType),
			Fix:     "run 'james catalog show <volume-type>' to check the entry",
		}
	}
	doc.VolumeTypes[entry.ID] = entry
	return commitOverlay(seed, path, doc)
}

func mustMarshalOverlay(doc catalogOverlayDoc) []byte {
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil // every member is a plain value; json.MarshalIndent cannot fail here
	}
	return append(data, '\n')
}

// newCatalogRefreshVerb builds `james catalog refresh --from <path> [--json]`.
// A URL is refused: R19 bans network access outside the runner seam, and a
// live fetch cannot be exercised in this release's offline test lane.
func newCatalogRefreshVerb(d catalogDeps) *cobra.Command {
	verb := catalogName + " refresh"
	cmd := &cobra.Command{Use: "refresh", Short: "merge a local catalog file over the embedded seed", Args: cobra.NoArgs}
	cmd.Flags().String("from", "", "local catalog file to read (URL sources are not supported)")
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope")
	cmd.RunE = func(c *cobra.Command, args []string) error {
		asJSON, err := catalogJSON(c, verb)
		if err != nil {
			return err
		}
		from, err := c.Flags().GetString("from")
		if err != nil {
			return &verbError{name: verb, err: err}
		}
		if strings.TrimSpace(from) == "" {
			return catalogRefuse(c, verb, asJSON, "refresh_source_missing",
				"catalog refresh needs --from <path>",
				"pass a local catalog file, for example 'james catalog refresh --from catalog.json'")
		}
		if strings.Contains(from, "://") || strings.HasPrefix(from, "http:") || strings.HasPrefix(from, "https:") {
			return catalogRefuse(c, verb, asJSON, "refresh_source_not_a_path",
				fmt.Sprintf("refresh source %q is a URL, not a local path", from),
				"pass a local file path; URL sources are not supported in 1.1.0 (R19 network ban)")
		}
		data, err := os.ReadFile(from)
		if err != nil {
			return catalogRefuse(c, verb, asJSON, "refresh_source_unreadable", err.Error(),
				"check the local catalog path and permissions, then run 'james catalog refresh' again")
		}
		seed, err := d.seedBytes()
		if err != nil {
			return catalogRefuse(c, verb, asJSON, "seed_unreadable", err.Error(),
				"check the shipped catalog seed and run 'james catalog list'")
		}
		cat, err := catalog.LoadBytes(seed, data)
		if err != nil {
			return catalogRefuse(c, verb, asJSON, "refresh_source_invalid", err.Error(),
				"fix the local catalog document (schema_version 1.0) and refresh again")
		}
		cat.Source = from
		base, err := d.seedCatalog()
		if err != nil {
			return catalogRefuse(c, verb, asJSON, "catalog_unreadable", err.Error(),
				"check the shipped seed and run 'james catalog list' again")
		}
		rows := catalogRows(cat, base, catalog.DefaultRegion)
		if asJSON {
			return emitEnvelope(c, verb, true, nil, ExitOK,
				output.Field{Name: "specs", Value: rows},
				output.Field{Name: "source", Value: cat.Source},
				output.Field{Name: "findings", Value: []output.Finding{}},
			)
		}
		fmt.Fprintf(c.OutOrStdout(), "refresh: read %s; %d specs from a local path; no provider call\n", from, len(rows))
		return nil
	}
	return cmd
}

// newCatalogApplyVerb builds the text-only enrichment write verb. It fills
// only empty fields and refuses to overwrite declared owner intent.
func newCatalogApplyVerb(d catalogDeps) *cobra.Command {
	verb := catalogName + " apply"
	cmd := &cobra.Command{
		Use:   "apply <spec-id> <card>",
		Short: "enrich one draft card from an offline spec without a provider call",
		Args:  cobra.ExactArgs(2),
	}
	cmd.Flags().String("region", catalog.DefaultRegion, "region whose catalog price is declared")
	cmd.RunE = func(c *cobra.Command, args []string) error {
		region, err := c.Flags().GetString("region")
		if err != nil {
			return &verbError{name: verb, err: err}
		}
		cat, err := d.load()
		if err != nil {
			return catalogRefuse(c, verb, false, "catalog_unreadable", err.Error(),
				"check the offline catalog file and run 'james catalog list'")
		}
		entry, ok := cat.Get(args[0])
		if !ok {
			return catalogRefuse(c, verb, false, "unknown_spec",
				fmt.Sprintf("unknown spec %q: known specs are %s", args[0], strings.Join(cat.KnownIDs(), ", ")),
				"run 'james catalog list' to choose a known spec")
		}
		store := d.readStore
		if store == nil {
			resolved, err := defaultReadDeps()
			if err != nil {
				return catalogRefuse(c, verb, false, "store_unusable", err.Error(),
					"make the ~/.james store readable and run 'james catalog apply' again")
			}
			store = resolved.Store
		}
		cards, findings, err := readStore(ReadDeps{Store: store})
		if err != nil {
			return catalogRefuse(c, verb, false, "store_unusable", err.Error(),
				"make the ~/.james store readable and run 'james catalog apply' again")
		}
		if len(findings) != 0 {
			return catalogRefuse(c, verb, false, "card_invalid", findings[0].Message, findings[0].Fix)
		}
		item, ok := findCard(cards, args[1])
		if !ok {
			return catalogRefuse(c, verb, false, "card_not_found",
				fmt.Sprintf("card %q is not in the store", args[1]),
				"run 'james list' to find the card, then run 'james catalog apply <spec-id> <card>'")
		}
		enriched, err := catalog.Enrich(map[string]string{}, entry, region)
		if err != nil {
			var catalogErr *catalog.Error
			if errors.As(err, &catalogErr) {
				fix := fmt.Sprintf("run 'james catalog set-price %s --region %s --hourly N' to set a price",
					entry.ID, region)
				return catalogRefuse(c, verb, false, catalogErr.Code, catalogErr.Message, fix)
			}
			return catalogRefuse(c, verb, false, "catalog_enrich_failed", err.Error(),
				"run 'james catalog show "+entry.ID+"' to inspect the spec")
		}
		if conflicts := catalogConflicts(item.card); len(conflicts) != 0 {
			return catalogRefuse(c, verb, false, "catalog_value_declared",
				"card already declares "+strings.Join(conflicts, ", ")+"; apply never overwrites a declared value",
				"review those fields with 'james show "+item.name+"', or apply to a fresh draft")
		}
		card := item.card
		card.Observed.Size = enriched["size"]
		card.Observed.Specs = enriched["specs"]
		card.Declared.HourlyRate = enriched["hourly_rate"]
		card.Declared.RateSource = enriched["rate_source"]
		card.ChangeLog = append(card.ChangeLog, model.Change{
			Field: "size", Verb: "observe", How: enriched["how"],
			At: catalogTimestamp(d),
		})
		front, err := yaml.Marshal(&card)
		if err != nil {
			return catalogRefuse(c, verb, false, "card_render_failed", err.Error(),
				"check the card model and run 'james catalog apply' again")
		}
		data := append([]byte("---\n"), front...)
		data = append(data, []byte("---\n")...)
		data = append(data, item.body...)
		write := d.writeCard
		if write == nil {
			write = storeWriter{}.Write
		}
		if err := write(item.name, data); err != nil {
			return catalogRefuse(c, verb, false, "card_write_failed", err.Error(),
				"check the store is writable and run 'james catalog apply' again")
		}
		fmt.Fprintf(c.OutOrStdout(), "apply: enriched %s from catalog spec %s; 1 card written\n", item.name, entry.ID)
		return nil
	}
	return cmd
}

// catalogTimestamp is injected by tests so a written card never carries the
// wall clock. The scaffold default rate_source "manual" is not owner intent:
// apply replaces it with the catalog provenance on an otherwise empty draft.
func catalogTimestamp(d catalogDeps) string {
	if d.now == nil {
		return time.Now().UTC().Format(time.RFC3339)
	}
	return d.now()
}

func catalogConflicts(card model.Card) []string {
	fields := []string{}
	if card.Declared.HourlyRate != "" {
		fields = append(fields, "declared.hourly_rate")
	}
	if card.Declared.MonthlyRate != "" {
		fields = append(fields, "declared.monthly_rate")
	}
	if card.Declared.RateSource != "" && card.Declared.RateSource != rateSourceManual {
		fields = append(fields, "declared.rate_source")
	}
	if card.Observed.Size != "" {
		fields = append(fields, "observed.size")
	}
	if card.Observed.Specs != "" {
		fields = append(fields, "observed.specs")
	}
	sort.Strings(fields)
	return fields
}

// volumePriceCache holds the one catalog the read verbs price volumes from. It
// is loaded on first use and never reloaded: james is a one-shot CLI, so the
// document cannot change under a running command.
var volumePriceCache struct {
	once sync.Once
	cat  *catalog.Catalog
}

// costCatalog is the read verbs' offline price source: the embedded seed plus
// <store>/catalog.json, the same document `catalog list` prints. A malformed
// overlay falls back to the shipped seed, which is compiled in and always
// valid, so one bad local file cannot make every disk unpriced.
func costCatalog() *catalog.Catalog {
	volumePriceCache.once.Do(func() {
		overlay, err := defaultCatalogDeps().overlayPath()
		if err != nil {
			overlay = ""
		}
		if cat, err := catalog.LoadEmbedded(overlay); err == nil {
			volumePriceCache.cat = cat
			return
		}
		if cat, err := catalog.LoadBytes(catalog.EmbeddedSeed(), nil); err == nil {
			volumePriceCache.cat = cat
		}
	})
	return volumePriceCache.cat
}

// catalogVolumePrice is the read verbs' one volume rate lookup (R44.2/R44.3).
// It returns the decimal text status.CostPerDay parses, or "" when the catalog
// does not price that type in that region — never a zero, never a default rate.
func catalogVolumePrice(volumeType, region string) string {
	return volumePriceFrom(costCatalog(), volumeType, region)
}

func volumePriceFrom(cat *catalog.Catalog, volumeType, region string) string {
	if cat == nil {
		return ""
	}
	price, ok := cat.VolumePrice(volumeType, region)
	if !ok {
		return ""
	}
	return strconv.FormatFloat(price.PerGBMonth, 'f', -1, 64)
}

// The command layer owns the catalog path; status owns the derived rule. Wiring
// the one lookup here means list, show, plan and status cannot disagree about a
// card's disk, and the status package still reads no file of its own.
func init() { status.SetVolumeRate(catalogVolumePrice) }

// imagesPath is the one operator-writable image table: <store>/images.json. It
// is not the catalog document, because that document decodes strictly against
// schema 1.0 and an extra member there would make an older binary refuse the
// operator's whole catalog (R56 / S19).
func (d catalogDeps) imagesPath() (string, error) {
	root := d.store
	if root == "" {
		resolved, err := resolveStore("")
		if err != nil {
			return "", err
		}
		root = resolved
	}
	if !filepath.IsAbs(root) {
		return "", fmt.Errorf("catalog store %q is not an absolute path", root)
	}
	return filepath.Join(root, imagesFileName), nil
}

// catalogImageRecord is one image as `catalog show <key>` prints it: the key
// set-image wrote, the scope it was recorded for, and the id, source and date
// the release requires a rendered value to state (R66.1).
type catalogImageRecord struct {
	Key     string `json:"key"`
	Adapter string `json:"adapter"`
	Region  string `json:"region"`
	Arch    string `json:"arch"`
	ID      string `json:"id"`
	Source  string `json:"source"`
	Date    string `json:"date"`
}

// catalogImageKeyParts splits the one spelling `catalog set-image` writes:
// <adapter>/<region>/<arch>. Anything else is not an image address and falls
// through to the spec/volume resolution.
func catalogImageKeyParts(arg string) (adapterName, region, arch string, ok bool) {
	parts := strings.Split(strings.TrimSpace(arg), "/")
	if len(parts) != 3 {
		return "", "", "", false
	}
	for _, part := range parts {
		if strings.TrimSpace(part) == "" || strings.TrimSpace(part) != part {
			return "", "", "", false
		}
	}
	return parts[0], parts[1], parts[2], true
}

// showCatalogImage prints the record one image key resolves to. A key the table
// does not carry is a refusal that names the recording verb, never a blank and
// never "unknown spec" (R66.1, R66.3).
func showCatalogImage(c *cobra.Command, verb string, asJSON bool, d catalogDeps, adapterName, region, arch string) error {
	key := catalog.ImageKey(adapterName, region, arch)
	path, err := d.imagesPath()
	if err != nil {
		return catalogRefuse(c, verb, asJSON, "image_table_unreadable", err.Error(),
			"run 'james init' first, then check the store directory is readable")
	}
	table, err := catalog.LoadImages(path)
	if err != nil {
		return catalogRefuse(c, verb, asJSON, "image_table_invalid", err.Error(),
			"fix or remove "+path+", then run 'james catalog show "+key+"' again")
	}
	entry, ok := table.Entry(adapterName, region, arch)
	if !ok {
		return catalogRefuse(c, verb, asJSON, "image_missing",
			fmt.Sprintf("no image is recorded for %s in %s", key, path),
			fmt.Sprintf("run 'james catalog set-image --adapter %s --region %s --arch %s --ami <id> --how \"<command>\"' to record one",
				adapterName, region, arch))
	}
	source := strings.TrimSpace(entry.Source)
	if source == "" {
		source = "unrecorded"
	}
	date := strings.TrimSpace(entry.Date)
	if date == "" {
		date = "undated"
	}
	record := catalogImageRecord{
		Key: key, Adapter: adapterName, Region: region, Arch: arch,
		ID: entry.ID, Source: source, Date: date,
	}
	if asJSON {
		// The verb's frozen three members hold: the image is the entity under
		// `spec`, and `source` names the file the fact came from, exactly as it
		// names seed or user overlay for a price.
		return emitEnvelope(c, verb, true, nil, ExitOK,
			output.Field{Name: "spec", Value: record},
			output.Field{Name: "source", Value: imagesFileName},
			output.Field{Name: "findings", Value: []output.Finding{}},
		)
	}
	for _, line := range []string{
		"image: " + record.Key,
		"adapter: " + record.Adapter,
		"region: " + record.Region,
		"arch: " + record.Arch,
		"id: " + record.ID,
		"source: " + record.Source,
		"date: " + record.Date,
	} {
		fmt.Fprintln(c.OutOrStdout(), line)
	}
	return nil
}

// newCatalogSetImageVerb records one machine image so the provisioning command
// `new` prints can resolve it (R57). It is the only writer of images.json: an
// image id is a claim about a provider, so it is either typed by the operator
// with the command that established it, or absent - never seeded.
func newCatalogSetImageVerb(d catalogDeps) *cobra.Command {
	verb := catalogName + " set-image"
	cmd := &cobra.Command{
		Use:   "set-image --ami <id>",
		Short: "record the image id a region and architecture needs, with the source that established it",
		Args:  cobra.NoArgs,
	}
	cmd.Flags().String("adapter", "aws", "adapter the image belongs to")
	cmd.Flags().String("region", catalog.DefaultRegion, "region the image belongs to")
	cmd.Flags().String("arch", "", "architecture the image belongs to, as the spec catalog spells it (arm64, amd64)")
	cmd.Flags().String("ami", "", "image id, e.g. ami-0123456789abcdef0")
	cmd.Flags().String("how", "", "command or API read that established this image id")
	cmd.RunE = func(c *cobra.Command, args []string) error {
		adapterName, _ := c.Flags().GetString("adapter")
		region, _ := c.Flags().GetString("region")
		arch, _ := c.Flags().GetString("arch")
		ami, _ := c.Flags().GetString("ami")
		how, _ := c.Flags().GetString("how")

		if strings.TrimSpace(adapterName) == "" || strings.TrimSpace(region) == "" || strings.TrimSpace(arch) == "" {
			return catalogRefuse(c, verb, false, "image_scope_required",
				"an image is recorded for one adapter, region and architecture",
				"pass --adapter aws --region us-east-1 --arch arm64 --ami ami-... --how \"aws ec2 describe-images ...\"")
		}
		if !imageArchPattern.MatchString(strings.TrimSpace(arch)) {
			return catalogRefuse(c, verb, false, "image_arch_invalid",
				fmt.Sprintf("architecture %q is not a lowercase architecture name", arch),
				"pass --arch arm64 or --arch amd64, as the spec catalog spells it")
		}
		if !adapter.ValidImageID(ami) {
			return catalogRefuse(c, verb, false, "image_id_invalid",
				fmt.Sprintf("image id %q is not an AMI id", ami),
				"pass --ami ami-<8-17 hexadecimal characters>, e.g. ami-0123456789abcdef0")
		}
		if strings.TrimSpace(how) == "" {
			return catalogRefuse(c, verb, false, "image_source_required",
				"a recorded image must carry the command or API read that established it",
				"pass --how \"aws ec2 describe-images --image-ids ...\" so the id can be audited later")
		}
		path, err := d.imagesPath()
		if err != nil {
			return catalogRefuse(c, verb, false, "image_table_unreadable", err.Error(),
				"run 'james init' first, then check the store directory is writable")
		}
		table, err := catalog.LoadImages(path)
		if err != nil {
			return catalogRefuse(c, verb, false, "image_table_invalid", err.Error(),
				"fix or remove "+path+", then run 'james catalog set-image' again")
		}
		if err := table.Set(adapterName, region, arch, ami, how, d.today()); err != nil {
			return catalogRefuse(c, verb, false, "image_invalid", err.Error(),
				"correct the flags and run 'james catalog set-image' again")
		}
		if err := catalog.SaveImages(path, table); err != nil {
			return catalogRefuse(c, verb, false, "image_write_failed", err.Error(),
				"check the store directory is writable")
		}
		fmt.Fprintf(c.OutOrStdout(), "set-image: %s -> %s (source: %s, %s)\n",
			catalog.ImageKey(adapterName, region, arch), ami, strings.TrimSpace(how), d.today())
		return nil
	}
	return cmd
}

// newCatalogShowImageVerb prints the recorded images with their source, so a
// printed provisioning command can be audited the way a price can (R57.3).
func newCatalogShowImageVerb(d catalogDeps) *cobra.Command {
	verb := catalogName + " show-image"
	cmd := &cobra.Command{
		Use:   "show-image",
		Short: "print the recorded machine images with the source that established each",
		Args:  cobra.NoArgs,
	}
	cmd.Flags().String("adapter", "", "only images for this adapter")
	cmd.Flags().String("region", "", "only images for this region")
	cmd.Flags().String("arch", "", "only images for this architecture")
	cmd.RunE = func(c *cobra.Command, args []string) error {
		adapterName, _ := c.Flags().GetString("adapter")
		region, _ := c.Flags().GetString("region")
		arch, _ := c.Flags().GetString("arch")
		path, err := d.imagesPath()
		if err != nil {
			return catalogRefuse(c, verb, false, "image_table_unreadable", err.Error(),
				"run 'james init' first")
		}
		table, err := catalog.LoadImages(path)
		if err != nil {
			return catalogRefuse(c, verb, false, "image_table_invalid", err.Error(),
				"fix or remove "+path+", then run 'james catalog show-image' again")
		}
		keys := table.Keys()
		shown := 0
		for _, key := range keys {
			parts := strings.Split(key, "/")
			if len(parts) != 3 {
				continue
			}
			if adapterName != "" && parts[0] != adapterName {
				continue
			}
			if region != "" && parts[1] != region {
				continue
			}
			if arch != "" && parts[2] != arch {
				continue
			}
			entry, _ := table.Entry(parts[0], parts[1], parts[2])
			source := strings.TrimSpace(entry.Source)
			if source == "" {
				source = "unrecorded"
			}
			date := strings.TrimSpace(entry.Date)
			if date == "" {
				date = "undated"
			}
			fmt.Fprintf(c.OutOrStdout(), "image %s: %s (%s, %s)\n", key, entry.ID, source, date)
			shown++
		}
		if shown == 0 {
			fmt.Fprintf(c.OutOrStdout(), "image: none recorded; run 'james catalog set-image --ami <id> --arch <arch> --how \"<command>\"'\n")
		}
		return nil
	}
	return cmd
}

// imageArchPattern is the architecture spelling an image key may carry.
var imageArchPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
