// Command james: the read-only dashboard verb (ARCHITECTURE A7, R13). It
// composes merged primitives only — status.Build for derived values,
// gates.Check for stable findings and next.Next for the one action — and
// writes nothing. The adapter filter is applied to the dashboard, not to the
// whole-store check, so a finding on another adapter is never hidden.
package cmd

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/next"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/probe"
	"github.com/algoboy-kevin/go-james/internal/runner"
	"github.com/algoboy-kevin/go-james/internal/status"
)

// watchProbeTimeout bounds one probe invocation. A probe runs only while a
// read verb asks for it; there is no daemon and no polling loop at rest.
const watchProbeTimeout = 5 * time.Second

// NewStatusVerb builds the `james status` command: --adapter, --json.
func NewStatusVerb(deps ReadDeps) *cobra.Command {
	return NewStatusVerbWithRunner(deps, runner.ExecRunner{})
}

// NewStatusVerbWithRunner injects the process seam so a read verb can be
// tested with a fake runner. Production callers use NewStatusVerb.
func NewStatusVerbWithRunner(deps ReadDeps, probeRunner runner.Runner) *cobra.Command {
	cmd := &cobra.Command{Use: "status", Short: "print counts, cost, drift, stale cards and next action"}
	cmd.Flags().String("adapter", "", "adapter name or all")
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope")
	// --by-card switches the wire surface to the "status by-card" envelope, one
	// row per card; --card narrows the selected cards by id or file stem.
	cmd.Flags().Bool("by-card", false, "print one row per card, with its creation scope")
	cmd.Flags().String("card", "", "report only this card id or file stem")
	cmd.RunE = func(c *cobra.Command, args []string) error { return runStatus(c, deps, probeRunner) }
	return cmd
}

func newStatusVerb() *cobra.Command { return NewStatusVerb(ReadDeps{}) }

func runStatus(c *cobra.Command, deps ReadDeps, probeRunner runner.Runner) error {
	asJSON, err := c.Flags().GetBool("json")
	if err != nil {
		return err
	}
	adapter, err := c.Flags().GetString("adapter")
	if err != nil {
		return err
	}
	byCard, err := c.Flags().GetBool("by-card")
	if err != nil {
		return err
	}
	cardFilter, err := c.Flags().GetString("card")
	if err != nil {
		return err
	}
	cardFilter = strings.TrimSpace(cardFilter)
	// A --card selection has two wire shapes: the card-level rows and the
	// whole-dashboard envelope. JSON refuses the ambiguous combination before
	// the store is read, so a consumer never has to guess which it received.
	if asJSON && cardFilter != "" && !byCard {
		return emitEnvelope(c, "status", false, output.Finding{
			Code:    "status_card_requires_by_card",
			Message: "--card with --json needs --by-card: the dashboard envelope has no per-card rows",
			Fix:     "add --by-card, or drop --json for the text dashboard",
		}, ExitUsage)
	}
	resolved, err := resolveDeps(deps)
	if err != nil {
		return unreadable("status", err)
	}
	deps = resolved

	cards, decodeFindings, err := readStore(deps)
	if err != nil {
		return unreadable("status", err)
	}
	names := newCardNames(cards)
	selected := make([]status.Card, 0, len(cards))
	for _, item := range cards {
		if adapter != "" && adapter != "all" && item.card.Adapter != adapter {
			continue
		}
		if cardFilter != "" && !matchesCard(item, cardFilter) {
			continue
		}
		selected = append(selected, status.Card{Path: item.name, Card: item.card})
	}
	// An unknown id is refused before any probe runs: a typo must not start a
	// process, and an empty dashboard would read as "the card is fine".
	if cardFilter != "" && len(selected) == 0 {
		message := fmt.Sprintf("no card in the store has id or file stem %q", cardFilter)
		fix := "run 'james list' to see the card ids and stems"
		if asJSON {
			name := "status"
			if byCard {
				name = "status by-card"
			}
			return emitEnvelope(c, name, false, output.Finding{
				Code:    "status_card_not_found",
				Message: message,
				Fix:     fix,
			}, ExitFindings)
		}
		return &refusalError{Code: "status_card_not_found", Message: message, Fix: fix}
	}

	now := deps.Now()
	strict := strictPrices(c)
	dashboard := status.Build(status.Input{Cards: selected, MaxAge: deps.MaxAge, Now: now, StrictPrices: strict})
	drafts := make([]draftEntry, 0, len(selected))
	for _, item := range selected {
		if model.IsDraft(item.Card) {
			drafts = append(drafts, draftEntry{Path: item.Path, Card: item.Card})
		}
	}
	draftPaths := draftPathSet(drafts)
	derived := make([]status.DerivedSection, 0, len(selected))
	for _, item := range selected {
		section := status.Derive(item.Card, watchFacts(item.Card, probeRunner), now)
		section.Card = item.Path
		section.Findings = status.WithCard(item.Path, section.Findings)
		derived = append(derived, section)
	}
	derivedValues := make([]statusDerivedJSON, 0, len(derived))
	for _, row := range derived {
		derivedValues = append(derivedValues, newStatusDerivedJSON(row, names))
	}
	costValues := make([]costJSON, 0, len(dashboard.Costs))
	for _, row := range dashboard.Costs {
		costValues = append(costValues, newCostJSON(row, names))
	}
	checked := gates.Check(gates.Options{
		Store:  deps.Store,
		Config: deps.Config,
		MaxAge: deps.MaxAge,
		Now:    now,
	})
	// R62.1/S21 §3: the one staleness predicate decides, so a draft is withheld
	// here for the same reason it is withheld by list, check and doctor. Passing
	// the decoded cards (not a draft set) is what lets the verdict also answer a
	// bound card whose observation is inside the window. Filtering before the
	// exit code is taken keeps a store of drafts at ok:true; every other finding
	// still counts.
	checked.Findings = status.StaleFindings(checked.Findings, cardMapByPath(selected), deps.MaxAge, now)
	action := next.Next(next.Input{Findings: checked.Findings, Cards: cardPaths(selected)})
	if len(checked.Findings) == 0 && len(drafts) != 0 {
		action = draftAction(drafts)
	}
	code := gates.ExitCode(checked)
	ok := code == 0 && len(decodeFindings) == 0
	derivedFindings := make([]model.Finding, 0, len(dashboard.Findings))
	derivedFindings = append(derivedFindings, dashboard.Findings...)
	for _, row := range derived {
		derivedFindings = append(derivedFindings, row.Findings...)
	}

	if byCard {
		rows := statusByCardRows(selected, dashboard, derived, strict, draftPaths)
		if asJSON {
			var refusal any
			if !ok {
				refusal = output.Finding{
					Code:    "status_findings",
					Message: fmt.Sprintf("status reported %d finding(s)", len(checked.Findings)+len(decodeFindings)),
					Fix:     "fix the findings listed and run status again",
				}
			}
			return emitEnvelope(c, "status by-card", ok, refusal, code,
				output.Field{Name: "cards", Value: rows},
				output.Field{Name: "findings", Value: checked.Findings},
				output.Field{Name: "next", Value: action},
			)
		}
		for _, row := range rows {
			fmt.Fprintf(c.OutOrStdout(), "card %s path=%s adapter=%s account=%s region=%s state=%s per_day=%s%s stale=%t\n",
				row.Card, row.Path, row.Adapter, row.Account, row.Region, row.State, row.PerDay, row.marker, row.Stale)
			for _, f := range row.Findings {
				statusFindingText(c.OutOrStdout(), names, f)
			}
		}
		for _, f := range checked.Findings {
			statusFindingText(c.OutOrStdout(), names, f)
		}
		for _, f := range decodeFindings {
			statusFindingText(c.OutOrStdout(), names, f)
		}
		fmt.Fprintf(c.OutOrStdout(), "next: %s: %s\n", action.Code, action.Reason)
		for _, step := range action.Steps {
			fmt.Fprintf(c.OutOrStdout(), "  step: %s\n", step)
		}
	} else if asJSON {
		var refusal any
		if !ok {
			refusal = output.Finding{
				Code:    "status_findings",
				Message: fmt.Sprintf("status reported %d finding(s)", len(checked.Findings)+len(decodeFindings)),
				Fix:     "fix the findings listed and run status again",
			}
		}
		if err := emitEnvelope(c, "status", ok, refusal, code,
			output.Field{Name: "total", Value: dashboard.Total},
			output.Field{Name: "counts", Value: dashboard.Counts},
			output.Field{Name: "costs", Value: costValues},
			output.Field{Name: "cost_total", Value: dashboard.CostTotal},
			output.Field{Name: "excluded_fixture", Value: dashboard.Excluded},
			output.Field{Name: "stale", Value: dashboard.Stale},
			output.Field{Name: "mismatches", Value: dashboard.Mismatches},
			output.Field{Name: "findings", Value: checked.Findings},
			output.Field{Name: "derived_findings", Value: derivedFindings},
			output.Field{Name: "next", Value: action},
			output.Field{Name: "derived", Value: derivedValues},
		); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(c.OutOrStdout(), "total: %d\n", dashboard.Total)
		for _, row := range dashboard.Counts {
			fmt.Fprintf(c.OutOrStdout(), "state %s: %d\n", row.State, row.Count)
		}
		// R51.2/S15 §3: each draft is named with the launch inputs it still
		// lacks, instead of being counted as a stale machine.
		recorded := draftImagesRecorded(drafts)
		for _, entry := range drafts {
			fmt.Fprintln(c.OutOrStdout(), draftLine(entry, recorded[entry.Card.ID]))
		}
		cardsByPath := make(map[string]model.Card, len(selected))
		for _, item := range selected {
			cardsByPath[item.Path] = item.Card
		}
		for _, row := range dashboard.Costs {
			marker := ""
			if !strict {
				marker = priceMarker(cardsByPath[row.Card], row.Source)
			}
			fmt.Fprintf(c.OutOrStdout(), "cost %s: %s%s\n", names.name(row.Card), row.PerDay, marker)
		}
		fmt.Fprintf(c.OutOrStdout(), "cost total: %s\n", dashboard.CostTotal)
		fmt.Fprintf(c.OutOrStdout(), "excluded: %d fixture-priced\n", dashboard.Excluded)
		fmt.Fprintf(c.OutOrStdout(), "stale: %s\n", strings.Join(names.list(dashboard.Stale), " "))
		fmt.Fprintf(c.OutOrStdout(), "mismatch: %s\n", strings.Join(names.list(dashboard.Mismatches), " "))
		for _, row := range derived {
			fmt.Fprintf(c.OutOrStdout(), "derived %s: liveness=%s freshness=%s services=%s\n",
				names.name(row.Card), row.Liveness, row.Freshness, strings.Join(row.Services, ","))
			for _, f := range row.Findings {
				statusFindingText(c.OutOrStdout(), names, f)
			}
		}
		for _, f := range checked.Findings {
			statusFindingText(c.OutOrStdout(), names, f)
		}
		for _, f := range decodeFindings {
			statusFindingText(c.OutOrStdout(), names, f)
		}
		fmt.Fprintf(c.OutOrStdout(), "next: %s: %s\n", action.Code, action.Reason)
		for _, step := range action.Steps {
			fmt.Fprintf(c.OutOrStdout(), "  step: %s\n", step)
		}
	}
	if !ok {
		return &readExit{Code: code, Message: "status reported findings", Fix: "fix the findings and run status again"}
	}
	return nil
}

// matchesCard reports whether want names this card: its id, or the file stem a
// human sees in the store. Exact matches only, so one card can never shadow
// another by prefix.
func matchesCard(item listCardRecord, want string) bool {
	if item.card.ID == want {
		return true
	}
	base := filepath.Base(item.name)
	return strings.TrimSuffix(base, filepath.Ext(base)) == want
}

// cardNames is the one path-to-id table a status run renders from. R68/S21 §5
// gives a card one identifier form on this surface: the id the draft rows
// already print and the resolver accepts. A store path stays a valid *input*
// and a wire fact, but it is never a card's name in output.
type cardNames map[string]string

// newCardNames maps every decoded card's store path onto its id. A card that
// carries no id has no name to print, so it is left out and keeps its path.
func newCardNames(cards []listCardRecord) cardNames {
	names := make(cardNames, len(cards))
	for _, item := range cards {
		if id := strings.TrimSpace(item.card.ID); id != "" {
			names[item.name] = id
		}
	}
	return names
}

// name is the identifier status prints for a store path. An unmapped path is
// returned unchanged rather than shortened to a stem: a card whose id could not
// be read has no id to print, and a guessed name would be a second identifier
// form rather than a fix for the first one.
func (names cardNames) name(path string) string {
	if id, ok := names[path]; ok {
		return id
	}
	return path
}

// list maps a card-path list (stale, mismatches) onto the same identifier form,
// keeping the list's order.
func (names cardNames) list(paths []string) []string {
	out := make([]string, len(paths))
	for i, path := range paths {
		out[i] = names.name(path)
	}
	return out
}

// statusFindingText renders a finding named by a card id. The shape stays
// list.go's findingText, so status and list print findings the same way; only
// the identifier is translated (R68.2).
func statusFindingText(w io.Writer, names cardNames, f model.Finding) {
	f.Card = names.name(f.Card)
	findingText(w, f)
}

// costJSON is one `costs` row on the wire. Card is the id every other status row
// names (R68.1); Path is the store location kept as its own member, so keying by
// the id loses no fact (R68.2). The remaining members keep their names and
// meanings.
type costJSON struct {
	Card    string                        `json:"card"`
	Path    string                        `json:"path"`
	PerDay  string                        `json:"per_day"`
	Source  map[string]status.PriceSource `json:"price_source,omitempty"`
	Finding *model.Finding                `json:"finding,omitempty"`
}

// newCostJSON projects one already-computed cost row: the id beside the path,
// and a refused rate's finding renamed in the same way, so one row never names
// one card two ways.
func newCostJSON(row status.CostRow, names cardNames) costJSON {
	out := costJSON{
		Card:   names.name(row.Card),
		Path:   row.Card,
		PerDay: row.PerDay,
		Source: row.Source,
	}
	if row.Finding != nil {
		finding := *row.Finding
		finding.Card = names.name(finding.Card)
		out.Finding = &finding
	}
	return out
}

// statusDerivedJSON is status's `derived` row: the R35.2 values with the
// identifier pair. `card` is the id (the one form R68.1 fixes) and `path` keeps
// the store location on the wire. show keeps derivedJSON unchanged, so R55's
// output does not move with this surface.
type statusDerivedJSON struct {
	Card       string   `json:"card"`
	Path       string   `json:"path"`
	Liveness   string   `json:"liveness"`
	Freshness  string   `json:"freshness"`
	ServiceSet []string `json:"service_set"`
}

// newStatusDerivedJSON reuses newDerivedJSON for the three computed values, so
// the UNKNOWN spelling and the service_set shape stay one projection; only the
// identity members differ.
func newStatusDerivedJSON(section status.DerivedSection, names cardNames) statusDerivedJSON {
	values := newDerivedJSON(section)
	return statusDerivedJSON{
		Card:       names.name(section.Card),
		Path:       section.Card,
		Liveness:   values.Liveness,
		Freshness:  values.Freshness,
		ServiceSet: values.ServiceSet,
	}
}

// derivedJSON is one row of the R35.2 top-level `derived` member: a projection
// of the same status.DerivedSection the text row prints, never a second
// computation. The services slice carries the requirement's `service_set`
// spelling. Findings are deliberately absent — they stay in derived_findings
// (status) and findings (show), exactly as before.
type derivedJSON struct {
	Card       string   `json:"card"`
	Liveness   string   `json:"liveness"`
	Freshness  string   `json:"freshness"`
	ServiceSet []string `json:"service_set"`
}

// newDerivedJSON projects one already-computed section onto the wire. A nil or
// empty Services slice becomes the literal UNKNOWN, so an empty member can
// never read as "nothing to see" (R35.2/R-1).
func newDerivedJSON(section status.DerivedSection) derivedJSON {
	services := append([]string(nil), section.Services...)
	if len(services) == 0 {
		services = []string{status.UnknownValue}
	}
	return derivedJSON{
		Card:       section.Card,
		Liveness:   section.Liveness,
		Freshness:  section.Freshness,
		ServiceSet: services,
	}
}

// statusByCardRow is one card's named facts on the "status by-card" wire. A
// card with no scope carries empty account and region, a card with no name
// carries an empty name, and a card never observed carries the literal
// "unknown" in last_observed_at: the location, the name and the observation
// are UNKNOWN and no default is invented for them.
//
// The four R34.1 members are additive: name, the card's own mismatches, the
// advice this card alone needs, and its newest observation. Next is chosen from
// the card's own dashboard and derived findings — the values status.Build and
// the derived section already computed for the text surface — so a script can
// answer "what does this card need next" without reading the envelope-level
// advice, which is chosen across the whole store.
type statusByCardRow struct {
	Card           string                        `json:"card"`
	Path           string                        `json:"path"`
	Adapter        string                        `json:"adapter"`
	Account        string                        `json:"account"`
	Region         string                        `json:"region"`
	State          string                        `json:"state"`
	PerDay         string                        `json:"per_day"`
	PriceSource    map[string]status.PriceSource `json:"price_source,omitempty"`
	Stale          bool                          `json:"stale"`
	Findings       []model.Finding               `json:"findings"`
	Name           string                        `json:"name"`
	Mismatches     []string                      `json:"mismatches"`
	Next           next.Action                   `json:"next"`
	LastObservedAt string                        `json:"last_observed_at"`
	// marker is the text suffix for the row's per_day figure, off the wire.
	marker string `json:"-"`
}

// lastObservedUnknown is the wire spelling for a card with no truthful observe
// timestamp. It is the same lower-case shape show prints for the same fact; the
// upstream value there is status.LastObservation, never a substituted clock.
const lastObservedUnknown = "unknown"

// statusByCardRows joins the selected cards with the dashboard and derived
// values already computed for them. It reads nothing and adds no fact that was
// not derived above; rows are path-sorted so the output is stable regardless of
// the store's listing order.
//
// A row's next is next.Next over that card's own dashboard and derived
// findings, so the per-card advice follows the same fixed priority table as the
// envelope's. A row's mismatches are the declared/observed fields the dashboard
// already flagged for that card, never a re-read of the card.
func statusByCardRows(selected []status.Card, dashboard status.Dashboard, derived []status.DerivedSection, strict bool, drafts map[string]bool) []statusByCardRow {
	perDay := make(map[string]string, len(dashboard.Costs))
	sources := make(map[string]map[string]status.PriceSource, len(dashboard.Costs))
	findings := make(map[string][]model.Finding, len(selected))
	for _, row := range dashboard.Costs {
		perDay[row.Card] = row.PerDay
		sources[row.Card] = row.Source
		if row.Finding != nil {
			findings[row.Card] = append(findings[row.Card], *row.Finding)
		}
	}
	for _, section := range derived {
		findings[section.Card] = append(findings[section.Card], section.Findings...)
	}
	// cardFindings is the per-card view of the dashboard's own findings (cost,
	// stale, mismatch) plus the derived section's. It is the input to per-card
	// next; the row's findings member keeps exactly its previous members.
	cardFindings := make(map[string][]model.Finding, len(selected))
	for _, f := range dashboard.Findings {
		if f.Card != "" {
			cardFindings[f.Card] = append(cardFindings[f.Card], f)
		}
	}
	for _, section := range derived {
		cardFindings[section.Card] = append(cardFindings[section.Card], section.Findings...)
	}
	mismatchFields := make(map[string][]string, len(dashboard.Mismatches))
	for _, f := range dashboard.Findings {
		if f.Code != status.MismatchCode || f.Card == "" {
			continue
		}
		field := f.Field
		if field == "" {
			field = status.MismatchCode
		}
		mismatchFields[f.Card] = append(mismatchFields[f.Card], field)
	}
	stale := make(map[string]bool, len(dashboard.Stale))
	for _, path := range dashboard.Stale {
		stale[path] = true
	}

	rows := make([]statusByCardRow, 0, len(selected))
	for _, item := range selected {
		lastObserved := status.LastObservation(item.Card)
		if lastObserved == "" {
			lastObserved = lastObservedUnknown
		}
		row := statusByCardRow{
			Card:           item.Card.ID,
			Path:           item.Path,
			Adapter:        item.Card.Adapter,
			State:          model.DisplayState(item.Card),
			PerDay:         perDay[item.Path],
			PriceSource:    priceSourceObject(sources[item.Path]),
			Stale:          stale[item.Path],
			Findings:       append([]model.Finding{}, findings[item.Path]...),
			Name:           item.Card.Name,
			Mismatches:     append([]string{}, mismatchFields[item.Path]...),
			Next:           next.Next(next.Input{Findings: cardFindings[item.Path], Cards: []string{item.Path}}),
			LastObservedAt: lastObserved,
		}
		// R51.3: a draft's own advice is the launch/bind step, so the row does
		// not send a reader to write an observation for a machine that is not
		// there. Every other row keeps the fixed next priority table.
		if drafts[item.Path] {
			row.Next = draftAction([]draftEntry{{Path: item.Path, Card: item.Card}})
		}
		if !strict {
			row.marker = priceMarker(item.Card, sources[item.Path])
		}
		if item.Card.Scope != nil {
			row.Account = item.Card.Scope.Account
			row.Region = item.Card.Scope.Region
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Path != rows[j].Path {
			return rows[i].Path < rows[j].Path
		}
		return rows[i].Card < rows[j].Card
	})
	return rows
}

func cardPaths(cards []status.Card) []string {
	out := make([]string, 0, len(cards))
	for _, card := range cards {
		out = append(out, card.Path)
	}
	return out
}

// cardMapByPath is the decoded store keyed by store-relative path, which is how
// a gate finding names its card. It is the fact set the one staleness predicate
// reads (R62.1); a path missing from it is a card that did not decode, and the
// predicate's helper keeps that card's finding rather than guessing.
func cardMapByPath(cards []status.Card) map[string]model.Card {
	out := make(map[string]model.Card, len(cards))
	for _, item := range cards {
		out[item.Path] = item.Card
	}
	return out
}

// watchFacts runs the card's declared probes through the injected runner and
// returns values for the pure status rules. No watch block means no process is
// started. A denied, failed or unparsable probe adds a stable finding and
// deliberately leaves the fact fields empty: UNKNOWN is never inferred from a
// refusal. Nothing here writes to the store or to the card.
func watchFacts(card model.Card, probeRunner runner.Runner) status.WatchFacts {
	facts := status.WatchFacts{}
	// A draft has no instance to probe (R51.5/S15 §2): starting a process for
	// a machine that does not exist would be the same fabricated judgement the
	// state rule withholds.
	if model.IsDraft(card) {
		return facts
	}
	watch := card.Watch
	if watch == nil {
		return facts
	}
	needProcesses := len(watch.Processes) > 0 || len(watch.Services) > 0
	if !needProcesses && len(watch.Paths) == 0 {
		return facts
	}
	target := probe.Target{User: card.Declared.LoginUser, Address: card.Observed.Address, Port: card.Declared.Port}
	if !target.Valid() {
		facts.Findings = append(facts.Findings, status.ProbeRefusal("watch", status.CodeTargetInvalid,
			"watch needs declared.login_user, a valid declared.port and observed.address"))
		return facts
	}
	if probeRunner == nil {
		facts.Findings = append(facts.Findings, status.ProbeRefusal("watch", status.CodeProbeDenied,
			"no process runner is available for the watch probe"))
		return facts
	}
	ctx := context.Background()
	if needProcesses {
		command, err := probe.Processes(target)
		if err != nil {
			facts.Findings = append(facts.Findings, status.ProbeRefusal("watch.processes", status.CodeWatchInvalid,
				"the process probe could not be built from the watch target"))
		} else if result, refusal := runWatchProbe(ctx, probeRunner, command); refusal != nil {
			facts.Findings = append(facts.Findings, *refusal)
		} else {
			facts.Processes = probe.ParseProcesses(result.Stdout)
		}
	}
	if len(watch.Paths) > 0 {
		var outputs [][]byte
		for _, path := range watch.Paths {
			command, err := probe.NewestFile(target, path)
			if err != nil {
				facts.Findings = append(facts.Findings, status.ProbeRefusal("watch.paths", status.CodeWatchInvalid,
					"a watched path is empty or malformed"))
				continue
			}
			result, refusal := runWatchProbe(ctx, probeRunner, command)
			if refusal != nil {
				facts.Findings = append(facts.Findings, *refusal)
				continue
			}
			outputs = append(outputs, result.Stdout)
		}
		if len(facts.Findings) == 0 && len(outputs) > 0 {
			newest, ok := probe.NewestMTime(outputs...)
			if !ok {
				facts.Findings = append(facts.Findings, status.ProbeRefusal("watch.paths", status.CodeProbeInvalid,
					"the path probe returned no readable modification time"))
			} else {
				facts.MTimeSec, facts.MTimeOK = newest, true
			}
		}
	}
	return facts
}

// runWatchProbe maps a runner outcome onto one stable finding. A non-zero exit
// is a failed probe; an error (including a deadline) is a denied source. The
// probe's stdout is never substituted with a guessed value.
func runWatchProbe(ctx context.Context, probeRunner runner.Runner, command probe.Command) (runner.Result, *model.Finding) {
	result, err := probeRunner.Run(ctx, runner.Invocation{
		Program: command.Program,
		Args:    command.Args,
		Timeout: watchProbeTimeout,
	})
	if err != nil {
		f := status.ProbeRefusal("watch", status.CodeProbeDenied, "the watch probe was denied or timed out")
		return result, &f
	}
	if result.RC != 0 {
		f := status.ProbeRefusal("watch", status.CodeProbeFailed, "the watch probe exited without a result")
		return result, &f
	}
	return result, nil
}
