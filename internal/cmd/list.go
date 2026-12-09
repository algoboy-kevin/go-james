// Command james: the read-model verb surface (ARCHITECTURE A5/A7, R13/R14/R15).
// This file owns the plumbing shared by list, show, status, next and doctor:
// a read-only store view, an injected clock, strict YAML decoding through
// yamlio, one JSON envelope emitter and one refusal type. No verb here writes
// a file, calls a cloud API or reads a credential value. The parent registers
// the five constructors on internal/cmd/root.go at review.
package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/catalog"
	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/ids"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/next"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/status"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// strictPricesFlag is the R50.5 root/persistent flag. The environment variable
// is the same switch for scripts and CI; either one withholds fixture prices.
const strictPricesFlag = "strict-prices"

// strictPricesEnv is the environment spelling of --strict-prices.
const strictPricesEnv = "JAMES_PRICE_STRICT"

// strictPrices reports whether fixture-backed figures must be withheld as "?".
// The flag wins when it is present; otherwise the environment variable is read.
// A verb constructed directly in a test (no root parent) simply has no flag, so
// it falls back to the environment instead of failing.
func strictPrices(c *cobra.Command) bool {
	if c != nil {
		if flag := c.Flag(strictPricesFlag); flag != nil {
			if value, err := strconv.ParseBool(flag.Value.String()); err == nil && value {
				return true
			}
		}
	}
	value, err := strconv.ParseBool(strings.TrimSpace(os.Getenv(strictPricesEnv)))
	return err == nil && value
}

// priceProvenanceIsWired guards the two status hooks against a second
// registration from a test binary.
func init() {
	status.SetInstancePriceSource(catalogInstancePriceSource)
	status.SetVolumePriceSource(catalogVolumePriceSource)
}

// catalogInstancePriceSource asks the same offline catalog the read verbs price
// from which layer its row for this instance type and region came from
// (R50/S14 §3). An unreadable catalog leaves the row unattributable, and the
// status rule then fails closed as fixture.
func catalogInstancePriceSource(instanceType, region string) string {
	return costCatalog().InstanceSource(instanceType, region)
}

// catalogVolumePriceSource is the disk half of the same lookup.
func catalogVolumePriceSource(volumeType, region string) string {
	return costCatalog().VolumeSource(volumeType, region)
}

// priceSpecForComponent is the spec id a repair command names: the observed
// instance type for the instance component and the declared volume type for the
// disk. A value the card does not carry becomes an explicit placeholder rather
// than the card id, which is not a catalog spec: the operator replaces it, and
// the hint never pretends to name an entry the catalog has.
func priceSpecForComponent(card model.Card, component string) string {
	switch component {
	case status.ComponentStorage:
		if spec := strings.TrimSpace(card.Declared.VolumeType); spec != "" {
			return spec
		}
		return "<volume-type>"
	default:
		if spec := strings.TrimSpace(card.Observed.Size); spec != "" {
			return spec
		}
		return "<spec-id>"
	}
}

// priceFixHint is the one hint a fixture-priced component names (R50.4/R60.1):
// the catalog verb that writes a real price, never a provider probe - the
// catalog has no probe verb, so v1.7.0's `catalog price-probe` hint exited 2.
// It names only the component the fixture actually backs, and it carries the
// price form that component takes: --hourly for an instance spec, --per-gb-month
// for a volume type. priceSpecForComponent supplies the id to replace; the
// operator supplies the rate the placeholder stands for.
func priceFixHint(card model.Card, component string) hint {
	repair := newHint("catalog", "set-price").withArgs(priceSpecForComponent(card, component))
	if component == status.ComponentStorage {
		repair = repair.withFlag("per-gb-month", "<rate>")
	} else {
		repair = repair.withFlag("hourly", "<rate>")
	}
	if region := cardRegion(card); region != "" {
		repair = repair.withFlag("region", region)
	}
	return repair
}

// priceProbeCommand renders the fixture repair hint as text. The name is kept
// because check, plan and show call it; it no longer names a probe, because no
// such verb exists (R60). Every caller therefore prints the same registry-built
// invocation.
func priceProbeCommand(card model.Card, component string) string {
	return priceFixHint(card, component).String()
}

// cardRegion is the creation-scope region a hint qualifies with, or "" for a
// scopeless card. It never guesses a default: a region nobody recorded is left
// out of the command instead of being invented.
func cardRegion(card model.Card) string {
	if card.Scope == nil {
		return ""
	}
	return strings.TrimSpace(card.Scope.Region)
}

// priceMarker renders the R50 text suffix for a rendered cost. It names only a
// fixture-backed component; a mixed card names each fixture component
// separately, and a card whose every component is fixture marks the total and
// still names one command. A card with no fixture component yields "" and the
// line stays byte-identical to v1.6.0.
func priceMarker(card model.Card, sources map[string]status.PriceSource) string {
	fixtures := status.FixtureComponents(sources)
	if len(fixtures) == 0 {
		return ""
	}
	if status.AllFixture(sources) {
		return " (fixture price - run " + priceProbeCommand(card, fixtures[0]) + ")"
	}
	var out strings.Builder
	for _, component := range fixtures {
		out.WriteString(" (" + component + ": fixture price - run " + priceProbeCommand(card, component) + ")")
	}
	return out.String()
}

// ReadStore is the read-only store contract. It has no write, delete or
// create method, so a read verb cannot mutate the store even by mistake.
type ReadStore interface {
	List() ([]string, error)
	Read(name string) ([]byte, error)
}

// ReadDeps is every I/O dependency of a read verb. A nil Store resolves to
// the fixed ~/.james store; a nil Now resolves to time.Now; a zero MaxAge
// resolves to the default freshness window. Tests inject all three.
type ReadDeps struct {
	Store  ReadStore
	Config []byte
	Now    func() time.Time
	MaxAge time.Duration
}

const defaultMaxAge = 24 * time.Hour

// dirReadStore reads only under <root>/machines and never writes.
type dirReadStore struct{ root string }

func (s dirReadStore) List() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(s.root, ids.MachinesDir))
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		out = append(out, filepath.ToSlash(filepath.Join(ids.MachinesDir, e.Name())))
	}
	return out, nil
}

func (s dirReadStore) Read(name string) ([]byte, error) {
	return os.ReadFile(filepath.Join(s.root, filepath.FromSlash(name)))
}

// defaultReadDeps resolves the fixed ~/.james store (PRD §6). A missing config
// is not an error: the schema pass is simply skipped.
func defaultReadDeps() (ReadDeps, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return ReadDeps{}, fmt.Errorf("resolve home directory: %w", err)
	}
	root := filepath.Join(home, ".james")
	cfg, err := os.ReadFile(filepath.Join(root, "config.yaml"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return ReadDeps{}, fmt.Errorf("read store config: %w", err)
	}
	if errors.Is(err, os.ErrNotExist) {
		cfg = nil
	}
	return ReadDeps{Store: dirReadStore{root: root}, Config: cfg}, nil
}

func resolveDeps(deps ReadDeps) (ReadDeps, error) {
	if deps.Store == nil {
		resolved, err := defaultReadDeps()
		if err != nil {
			return ReadDeps{}, err
		}
		deps.Store = resolved.Store
		if deps.Config == nil {
			deps.Config = resolved.Config
		}
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.MaxAge <= 0 {
		deps.MaxAge = defaultMaxAge
	}
	return deps, nil
}

// listCardRecord is one decoded card plus its byte-for-byte Markdown body.
type listCardRecord struct {
	name string
	card model.Card
	body []byte
}

// readStore decodes every card in the injected store. A bad card contributes
// findings and is skipped; one bad card never hides the rest. No byte read
// from the store is changed.
func readStore(deps ReadDeps) ([]listCardRecord, []model.Finding, error) {
	resolved, err := resolveDeps(deps)
	if err != nil {
		return nil, nil, err
	}
	deps = resolved

	var findings []model.Finding
	if len(deps.Config) != 0 {
		var cfg model.Config
		if strict := yamlio.DecodeYAML("config.yaml", deps.Config, &cfg); len(strict) != 0 {
			findings = append(findings, yamlFindings("config.yaml", strict)...)
		} else if cfg.SchemaVersion != 0 && cfg.SchemaVersion != gates.SupportedSchemaVersion {
			findings = append(findings, gates.SchemaVersionUnsupportedGate(
				"config.yaml", cfg.SchemaVersion, gates.SupportedSchemaVersion))
		}
	}

	names, err := deps.Store.List()
	if err != nil {
		return nil, nil, fmt.Errorf("list store: %w", err)
	}
	cards := make([]listCardRecord, 0, len(names))
	for _, name := range names {
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		data, err := deps.Store.Read(name)
		if err != nil {
			return nil, nil, fmt.Errorf("read card %q: %w", name, err)
		}
		var card model.Card
		body, strict := yamlio.Decode(name, data, &card)
		if len(strict) != 0 {
			findings = append(findings, yamlFindings(name, strict)...)
			continue
		}
		cards = append(cards, listCardRecord{name: name, card: card, body: body})
	}
	return cards, findings, nil
}

// yamlFindings maps yamlio's strict-decode problems onto the stable A6 code
// used by gates and validate, so every read verb spells "invalid_yaml" once.
func yamlFindings(path string, in []yamlio.Finding) []model.Finding {
	out := make([]model.Finding, 0, len(in))
	for _, f := range in {
		out = append(out, model.Finding{
			Code:     "invalid_yaml",
			Severity: model.SeverityError,
			Card:     path,
			Field:    f.Field,
			Message:  f.Message,
			Fix:      f.Fix,
		})
	}
	return out
}

// readExit is the A7 exit code a read verb carries after it has already
// printed its envelope or text. The parent's internal/cmd.ExitCode maps it at
// review, alongside the other verb-local error types.
type readExit struct {
	Code    int
	Message string
	Fix     string
}

func (e *readExit) Error() string { return e.Message }

// unreadable is the exit-2 refusal for a store that cannot be read at all.
func unreadable(name string, err error) error {
	return &readExit{
		Code:    2,
		Message: name + " cannot run: " + err.Error(),
		Fix:     "make the ~/.james store readable, then run " + name + " again",
	}
}

// emitEnvelope writes exactly one versioned --json envelope to the command's
// injected writer. It is the only place these verbs call BuildEnvelope. A
// refusal envelope is already reported on stdout, so it returns exitStatus
// (silent in reportError) instead of readExit, which would print stderr twice.
func emitEnvelope(c *cobra.Command, name string, ok bool, refusal any, code int, fields ...output.Field) error {
	line, err := output.BuildEnvelope(name, ok, refusal, fields...)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(c.OutOrStdout(), string(line)); err != nil {
		return err
	}
	// The failure envelope is on stdout: the shared failure renderer must not
	// write a second one when this error reaches it (S12 §1).
	if !ok {
		markEnvelopeEmitted(c)
		return &verbError{name: name, err: &exitStatus{code: code}}
	}
	return nil
}

// findingText prints one finding with its stable code and actionable fix.
func findingText(w io.Writer, f model.Finding) {
	fmt.Fprintf(w, "%s: %s [%s]: %s\n  fix: %s\n", f.Card, f.Field, f.Code, f.Message, f.Fix)
}

// findCard resolves a user reference to a decoded card. It accepts a store
// path, a bare file name, a file stem or the immutable id, and never reads a
// path that did not come from Store.List.
func findCard(cards []listCardRecord, ref string) (listCardRecord, bool) {
	want := strings.TrimSpace(ref)
	if want == "" {
		return listCardRecord{}, false
	}
	path := want
	if !strings.Contains(path, "/") {
		path = filepath.ToSlash(filepath.Join(ids.MachinesDir, want))
	}
	for _, item := range cards {
		if item.name == path || item.name == want {
			return item, true
		}
		stem := strings.TrimSuffix(filepath.Base(item.name), filepath.Ext(item.name))
		if stem == want || item.card.ID == want {
			return item, true
		}
	}
	return listCardRecord{}, false
}

// draftEntry is one unbound card as the read verbs need it: its store path and
// its decoded value. The missing launch inputs are derived from the card, never
// stored, so both `status` and `next` print the same answer from the same rule.
type draftEntry struct {
	Path string
	Card model.Card
}

// draftEntries returns every unbound card in decoded store order. A card is a
// draft iff observed.provider_id is empty (R51/S15 §1); the predicate lives in
// model so list, show, status and next cannot disagree about it.
func draftEntries(cards []listCardRecord) []draftEntry {
	out := make([]draftEntry, 0)
	for _, item := range cards {
		if model.IsDraft(item.card) {
			out = append(out, draftEntry{Path: item.name, Card: item.card})
		}
	}
	return out
}

// draftPathSet is the store-relative path of every draft, for filtering the
// findings gates already produced for a whole store.
func draftPathSet(entries []draftEntry) map[string]bool {
	if len(entries) == 0 {
		return nil
	}
	out := make(map[string]bool, len(entries))
	for _, entry := range entries {
		out[entry.Path] = true
	}
	return out
}

// withoutDraftStaleness drops the staleness finding for every draft (R51.2,
// R62.1/S21 §3). `next` is its remaining caller and its call site is outside
// this card's roots, so the signature stays a draft set; the rule it applies is
// the one R62 predicate, asked with a card that carries no observed.provider_id,
// which is the whole of what makes a card a draft. A draft short-circuits before
// the age window is read, so no window is supplied. Every other finding is left
// untouched, so a broken card is never hidden by this filter.
func withoutDraftStaleness(findings []model.Finding, drafts map[string]bool) []model.Finding {
	if len(findings) == 0 || len(drafts) == 0 {
		return findings
	}
	cards := make(map[string]model.Card, len(drafts))
	for path := range drafts {
		cards[path] = model.Card{}
	}
	return status.StaleFindings(findings, cards, 0, time.Time{})
}

// draftActionCode is the advice code `next` reports while a card is a draft.
// It is a read-model action, like `clean`, not an A6 finding code: nothing is
// wrong with a card that has not been launched.
const draftActionCode = "draft"

// draftAction is the one advice line for unbound cards (R51.3/S15 §3): launch
// the machine or bind an existing one, never write an observation. Steps are
// fixed text, so a draft can never be sent to the stale-observation step.
func draftAction(entries []draftEntry) next.Action {
	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		files = append(files, entry.Path)
	}
	if len(entries) == 0 {
		return next.Action{}
	}
	first := entries[0]
	reason := "card " + first.Card.ID + " has no bound instance"
	if missing := model.MissingLaunchInputs(first.Card); len(missing) != 0 {
		reason += " (missing: " + strings.Join(missing, ", ") + ")"
	}
	if len(entries) > 1 {
		reason = fmt.Sprintf("%d cards have no bound instance, starting with %s", len(entries), first.Card.ID)
		if missing := model.MissingLaunchInputs(first.Card); len(missing) != 0 {
			reason += " (missing: " + strings.Join(missing, ", ") + ")"
		}
	}
	reason += ": launch it or bind an existing instance"
	return next.Action{
		Code:   draftActionCode,
		Reason: reason,
		Files:  files,
		Steps: []string{
			"print the launch command for this card and run it on the provider (james new --spec prints one)",
			"record the instance on the card: james observe <card> provider_id=<instance-id> --how \"<command you ran>\"",
			"or bind a machine you already have with james adopt <provider-id>, then run james list to confirm the card is no longer draft",
		},
	}
}

// draftLine is the `status` text row for one draft (R51.2/S15 §3):
// "draft: <id>  missing: <input>, <input>". A draft that carries every launch
// input says so instead of printing an empty list.
func draftLine(entry draftEntry, imageRecorded bool) string {
	missing := model.MissingLaunchInputs(entry.Card)
	detail := "none"
	if len(missing) != 0 {
		detail = strings.Join(missing, ", ")
	}
	// R57 makes the image a launch input, and only the store can answer it.
	// Saying "launch inputs are complete" without that check was a claim the
	// next `james new` immediately contradicted, so the row states the image
	// separately instead of folding it into a completeness verdict.
	image := "image: recorded"
	if !imageRecorded {
		image = "image: not recorded - run '" + draftImageHint().String() + "'"
	}
	return fmt.Sprintf("draft: %s  missing: %s  %s", entry.Card.ID, detail, image)
}

// draftImagesRecorded answers, per draft, whether the store's image table holds
// any image for the card's adapter and region. It reads one local file and
// never a provider; an unreadable store answers true, so a broken table cannot
// invent a missing input.
func draftImagesRecorded(entries []draftEntry) map[string]bool {
	out := make(map[string]bool, len(entries))
	root, err := resolveStore("")
	if err != nil {
		return out
	}
	table, err := catalog.LoadImages(filepath.Join(root, imagesFileName))
	if err != nil || table == nil {
		for _, e := range entries {
			out[e.Card.ID] = true
		}
		return out
	}
	for _, e := range entries {
		region := ""
		if e.Card.Scope != nil {
			region = strings.TrimSpace(e.Card.Scope.Region)
		}
		prefix := e.Card.Adapter + "/" + region + "/"
		if region == "" {
			out[e.Card.ID] = false
			continue
		}
		for _, key := range table.Keys() {
			if strings.HasPrefix(key, prefix) {
				out[e.Card.ID] = true
				break
			}
		}
	}
	return out
}

// cardPathNames returns the store-relative path of every decoded card, in store
// order. It is the clean-advice input and keeps a non-card file out of the
// "read:" list.
func cardPathNames(cards []listCardRecord) []string {
	out := make([]string, 0, len(cards))
	for _, item := range cards {
		out = append(out, item.name)
	}
	return out
}

// NewListVerb builds the `james list` command: --adapter, --state, --account,
// --region, --stale, --keep, --json. Every filter narrows the same row slice,
// so the text and JSON surfaces can never select different cards.
func NewListVerb(deps ReadDeps) *cobra.Command {
	cmd := &cobra.Command{Use: "list", Short: "print one line per machine card"}
	cmd.Flags().String("adapter", "", "adapter name or all")
	cmd.Flags().String("state", "", "filter by state")
	cmd.Flags().String("account", "", "filter by the card's creation scope account")
	cmd.Flags().String("region", "", "filter by the card's creation scope region")
	cmd.Flags().Bool("stale", false, "only cards past the freshness window")
	cmd.Flags().Bool("keep", false, "only cards inside the freshness window")
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope")
	cmd.RunE = func(c *cobra.Command, args []string) error { return runList(c, deps) }
	return cmd
}

func newListVerb() *cobra.Command { return NewListVerb(ReadDeps{}) }

// listRow is the one row shape both list surfaces carry. Account, Region and
// Path come from the card's creation scope and its store path: a card with no
// scope carries empty strings, never a value read from config.
type listRow struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Adapter    string `json:"adapter"`
	State      string `json:"state"`
	Account    string `json:"account"`
	Region     string `json:"region"`
	Path       string `json:"path"`
	CostPerDay string `json:"cost_per_day"`
	// PriceSource is the R50/S14 §3 provenance object, keyed by component
	// ("instance", "storage"). It is always an object, never a scalar: a mixed
	// card cannot be described by one word.
	PriceSource map[string]status.PriceSource `json:"price_source,omitempty"`
	// marker is the text suffix the row prints, kept off the wire.
	marker string `json:"-"`
	// Size and Specs are the machine's declared shape, copied verbatim from the
	// card's observed section (R37/S9 §7): "" when the card never observed
	// them, never null and never a catalog guess. The row is a read model, so
	// no read verb gains a provider call for this.
	Size  string `json:"size"`
	Specs string `json:"specs"`
	// StorageGB and VolumeType are the R48/S14 §1 declared disk, copied from
	// the card's declared block under the same names and the same omit rules
	// `show --json` uses, so the two views of one card cannot disagree. They
	// are declared facts, never derived from Specs: Specs stays the stored
	// observation verbatim, and a card that declares no disk carries neither
	// key (no null, no zero, no empty string).
	StorageGB  int    `json:"storage_gb,omitempty"`
	VolumeType string `json:"volume_type,omitempty"`
	Stale      bool   `json:"stale"`
}

// listStaleSet applies the read model's one stale rule (status.Build) to every
// card in the store, so the --stale/--keep filters and the row's stale marker
// cannot disagree with `status`. The rule is computed once, over the whole
// store: a scope filter must not change which cards count as stale.
func listStaleSet(cards []listCardRecord, maxAge time.Duration, now time.Time) map[string]bool {
	selected := make([]status.Card, 0, len(cards))
	for _, item := range cards {
		selected = append(selected, status.Card{Path: item.name, Card: item.card})
	}
	set := make(map[string]bool)
	for _, path := range status.Build(status.Input{Cards: selected, MaxAge: maxAge, Now: now}).Stale {
		set[path] = true
	}
	return set
}

// matchesScope reports whether a card satisfies the requested creation scope.
// Exact match only, and a scopeless card never matches: its location is
// UNKNOWN, so it cannot be admitted under a named account or region.
func matchesScope(card model.Card, account, region string) bool {
	if card.Scope == nil {
		return false
	}
	if account != "" && card.Scope.Account != account {
		return false
	}
	if region != "" && card.Scope.Region != region {
		return false
	}
	return true
}

func runList(c *cobra.Command, deps ReadDeps) error {
	asJSON, err := c.Flags().GetBool("json")
	if err != nil {
		return err
	}
	adapter, err := c.Flags().GetString("adapter")
	if err != nil {
		return err
	}
	state, err := c.Flags().GetString("state")
	if err != nil {
		return err
	}
	account, err := c.Flags().GetString("account")
	if err != nil {
		return err
	}
	region, err := c.Flags().GetString("region")
	if err != nil {
		return err
	}
	staleOnly, err := c.Flags().GetBool("stale")
	if err != nil {
		return err
	}
	keepOnly, err := c.Flags().GetBool("keep")
	if err != nil {
		return err
	}
	resolved, err := resolveDeps(deps)
	if err != nil {
		return unreadable("list", err)
	}
	deps = resolved
	now := deps.Now()
	cards, findings, err := readStore(deps)
	if err != nil {
		return unreadable("list", err)
	}
	stalePaths := listStaleSet(cards, deps.MaxAge, now)
	strict := strictPrices(c)

	rows := make([]listRow, 0, len(cards))
	for _, item := range cards {
		if adapter != "" && adapter != "all" && item.card.Adapter != adapter {
			continue
		}
		if state != "" && model.DisplayState(item.card) != state {
			continue
		}
		if (account != "" || region != "") && !matchesScope(item.card, account, region) {
			continue
		}
		// Asking for both freshness filters is a contradiction, not an error:
		// no card can be stale and inside the window at once, so the union of
		// the two rules selects nothing.
		isStale := stalePaths[item.name]
		if staleOnly && !isStale {
			continue
		}
		if keepOnly && isStale {
			continue
		}
		cost := derivedCost(item.name, item.card)
		row := listRow{
			ID:          item.card.ID,
			Name:        item.card.Name,
			Adapter:     item.card.Adapter,
			State:       model.DisplayState(item.card),
			Path:        item.name,
			CostPerDay:  status.RenderCost(cost, strict),
			PriceSource: priceSourceObject(cost.Sources),
			Size:        item.card.Observed.Size,
			Specs:       item.card.Observed.Specs,
			StorageGB:   item.card.Declared.StorageGB,
			VolumeType:  item.card.Declared.VolumeType,
			Stale:       isStale,
		}
		if !strict {
			row.marker = priceMarker(item.card, cost.Sources)
		}
		if item.card.Scope != nil {
			row.Account = item.card.Scope.Account
			row.Region = item.card.Scope.Region
		}
		rows = append(rows, row)
	}

	if asJSON {
		if err := emitEnvelope(c, "list", len(findings) == 0, listRefusal(findings), 1,
			output.Field{Name: "cards", Value: rows},
			output.Field{Name: "findings", Value: findings},
		); err != nil {
			return err
		}
	} else {
		for _, row := range rows {
			fmt.Fprintf(c.OutOrStdout(), "card %s  name=%s  adapter=%s  state=%s  account=%s  region=%s  path=%s  per_day=%s%s  stale=%t\n",
				row.ID, row.Name, row.Adapter, row.State, row.Account, row.Region, row.Path, row.CostPerDay, row.marker, row.Stale)
		}
		for _, f := range findings {
			findingText(c.OutOrStdout(), f)
		}
	}
	if len(findings) != 0 {
		return &readExit{Code: 1, Message: "list reported one or more findings", Fix: "fix the findings and run list again"}
	}
	return nil
}

// derivedCost is the single cost/day call for every read verb. It uses the
// merged status rule, so list, show and status cannot disagree on a price.
// R43/F16: the card's declared disk is part of the bill. R44/S11: the price of
// that disk is the offline catalog's per-GB-month rate for the card's declared
// volume type and region, resolved through status's one wired lookup. A type
// or region the catalog does not price leaves the rate empty, so per_day stays
// "?" rather than an instance-only figure that omits the disk.
func derivedCost(name string, card model.Card) status.Cost {
	region := ""
	if card.Scope != nil {
		region = card.Scope.Region
	}
	return status.CostPerDay(name, status.RateInput{
		Source:           card.Declared.RateSource,
		Hourly:           card.Declared.HourlyRate,
		Monthly:          card.Declared.MonthlyRate,
		StorageGB:        card.Declared.StorageGB,
		VolumeType:       card.Declared.VolumeType,
		VolumePerGBMonth: status.VolumePriceFor(card),
		InstanceType:     card.Observed.Size,
		Region:           region,
	})
}

// priceSourceObject is the wire shape of a provenance map: an object keyed by
// component, or nil when the card has no priced component. A nil map is omitted
// from a row (omitempty) and the show/plan emitters skip the member, so an
// unpriced card keeps its v1.6.0 bytes.
func priceSourceObject(in map[string]status.PriceSource) map[string]status.PriceSource {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]status.PriceSource, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func listRefusal(findings []model.Finding) any {
	if len(findings) == 0 {
		return nil
	}
	return output.Finding{
		Code:    findings[0].Code,
		Message: fmt.Sprintf("list reported %d finding(s)", len(findings)),
		Fix:     findings[0].Fix,
	}
}
