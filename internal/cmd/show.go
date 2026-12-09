// Command james: the read-only `show` verb (ARCHITECTURE A7, README table).
// It prints one card's detail, its Markdown body or one front-matter section.
// Like every read verb it takes an injected store, supports --json through
// output.BuildEnvelope and writes nothing.
package cmd

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/next"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/runner"
	"github.com/algoboy-kevin/go-james/internal/status"
)

// NewShowVerb builds the `james show` command: --body, --section, --json and
// one positional card reference (file name, stem or immutable id).
func NewShowVerb(deps ReadDeps) *cobra.Command {
	return NewShowVerbWithRunner(deps, runner.ExecRunner{})
}

// NewShowVerbWithRunner injects the watch-probe seam for tests. Production
// callers use NewShowVerb; both share the exact same read and render path.
func NewShowVerbWithRunner(deps ReadDeps, probeRunner runner.Runner) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "show [card]",
		Short: "print one card's detail or body",
		Args:  cobra.MaximumNArgs(1),
	}
	cmd.Flags().Bool("body", false, "print the Markdown body")
	cmd.Flags().String("section", "", "print one section: id, name, adapter, declared, observed, watch, derived, change_log or body")
	cmd.Flags().Bool("why", false, "print the cost/day breakdown: one line per input with its rate, arithmetic and source (R55)")
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope")
	cmd.RunE = func(c *cobra.Command, args []string) error { return runShow(c, deps, args, probeRunner) }
	return cmd
}

func newShowVerb() *cobra.Command { return NewShowVerb(ReadDeps{}) }

func runShow(c *cobra.Command, deps ReadDeps, args []string, probeRunner runner.Runner) error {
	asJSON, err := c.Flags().GetBool("json")
	if err != nil {
		return err
	}
	bodyOnly, err := c.Flags().GetBool("body")
	if err != nil {
		return err
	}
	section, err := c.Flags().GetString("section")
	if err != nil {
		return err
	}
	why, err := c.Flags().GetBool("why")
	if err != nil {
		return err
	}
	if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		refusal := output.Finding{
			Code:    "show_argument_missing",
			Message: "show needs one card reference",
			Fix:     "run james list --json, then show <file name or id>",
		}
		if asJSON {
			if err := emitEnvelope(c, "show", false, refusal, 2); err != nil {
				return err
			}
			return &readExit{Code: 2, Message: refusal.Message, Fix: refusal.Fix}
		}
		return &readExit{Code: 2, Message: refusal.Message, Fix: refusal.Fix}
	}

	resolved, err := resolveDeps(deps)
	if err != nil {
		return unreadable("show", err)
	}
	deps = resolved
	cards, findings, err := readStore(deps)
	if err != nil {
		return unreadable("show", err)
	}
	ref := strings.TrimSpace(args[0])
	item, found := findCard(cards, ref)
	if !found {
		gate := gates.UnresolvedRefGate(ref, "id", ref)
		refusal := output.Finding{Code: gate.Code, Message: gate.Message, Fix: gate.Fix}
		if asJSON {
			if err := emitEnvelope(c, "show", false, refusal, 1,
				output.Field{Name: "findings", Value: findings},
			); err != nil {
				return err
			}
			return &readExit{Code: 1, Message: gate.Message, Fix: gate.Fix}
		}
		findingText(c.OutOrStdout(), gate)
		return &readExit{Code: 1, Message: gate.Message, Fix: gate.Fix}
	}

	// R55/S18: one derivation, two renderings. The breakdown is the only
	// computation of cost/day `show` performs, so the lines `--why` prints and
	// the figure printed (and carried by `cost_per_day`) cannot drift.
	breakdown := status.CostBreakdown(item.name, costInput(item.card))
	cost := status.Cost{PerDay: breakdown.Total, Finding: breakdown.Finding, Sources: breakdown.Sources}
	strict := strictPrices(c)
	costValue := status.RenderCost(cost, strict)
	now := deps.Now()
	sectionResult := status.Derive(item.card, watchFacts(item.card, probeRunner), now)
	sectionResult.Card = item.name
	sectionResult.Findings = status.WithCard(item.name, sectionResult.Findings)
	allFindings := append(append([]model.Finding(nil), findings...), sectionResult.Findings...)
	if asJSON {
		ok := len(findings) == 0 && cost.Finding.Code == ""
		var refusal any
		if !ok {
			f := findings
			if len(f) == 0 {
				f = []model.Finding{cost.Finding}
			}
			refusal = showRefusal(f[0])
		}
		fields := []output.Field{
			output.Field{Name: "card", Value: newShowCard(item.card)},
			output.Field{Name: "body", Value: string(item.body)},
			output.Field{Name: "section", Value: section},
			output.Field{Name: "cost_per_day", Value: costValue},
			output.Field{Name: "cost", Value: newShowCost(breakdown, costValue)},
		}
		if sources := priceSourceObject(cost.Sources); sources != nil {
			fields = append(fields, output.Field{Name: "price_source", Value: sources})
		}
		fields = append(fields,
			output.Field{Name: "findings", Value: allFindings},
			output.Field{Name: "derived", Value: newDerivedJSON(sectionResult)},
		)
		if err := emitEnvelope(c, "show", ok, refusal, 1, fields...); err != nil {
			return err
		}
	} else {
		switch {
		case bodyOnly:
			fmt.Fprint(c.OutOrStdout(), string(item.body))
		case section != "":
			text, ok := showSection(item, section, sectionResult)
			if !ok {
				f := output.Finding{
					Code:    "show_section_unknown",
					Message: "show does not know section " + section,
					Fix:     "use id, name, adapter, declared, observed, watch, derived, change_log or body",
				}
				return &readExit{Code: 2, Message: f.Message, Fix: f.Fix}
			}
			fmt.Fprint(c.OutOrStdout(), text)
		default:
			action := showNextAction(deps, item, now)
			fmt.Fprintf(c.OutOrStdout(), "id: %s\nname: %s\nadapter: %s\nstate: %s\naddress: %s\nstorage: %s\n",
				item.card.ID, item.card.Name, item.card.Adapter,
				model.DisplayState(item.card), showKnownValue(item.card.Observed.Address),
				showStorage(item.card))
			if why {
				// R55.1/R55.4: the breakdown replaces the one-line cost, so
				// the figure the operator audits is printed exactly once.
				showCostWhy(c.OutOrStdout(), item.card, breakdown, costValue)
			} else {
				marker := ""
				if !strict {
					marker = priceMarker(item.card, cost.Sources)
				}
				fmt.Fprintf(c.OutOrStdout(), "cost/day: %s%s\n", costValue, marker)
			}
			fmt.Fprintf(c.OutOrStdout(), "next: %s: %s\n", action.Code, action.Reason)
			fmt.Fprintf(c.OutOrStdout(), "last_observed: %s\n", showLastObserved(item.card))
			fmt.Fprintf(c.OutOrStdout(), "liveness: %s\nfreshness: %s\nservices: %s\n",
				sectionResult.Liveness, sectionResult.Freshness, strings.Join(sectionResult.Services, ","))
			for _, f := range sectionResult.Findings {
				findingText(c.OutOrStdout(), f)
			}
		}
		for _, f := range findings {
			findingText(c.OutOrStdout(), f)
		}
	}
	if len(findings) != 0 || cost.Finding.Code != "" {
		return &readExit{Code: 1, Message: "show reported one or more findings", Fix: "fix the findings and run show again"}
	}
	return nil
}

// showNextAction is the head's "next" line for one card: the same advice rule
// and the same store check `status` uses (A7, R14), narrowed to this card's
// findings. Feeding it the watch section's refusals instead would print "clean"
// beside them, because next's pinned step table has no watch code and an
// unranked code always loses the pick: the store check is the input that rule
// is written for. It reads the store and writes nothing.
func showNextAction(deps ReadDeps, item listCardRecord, now time.Time) next.Action {
	// R51.3: a draft's advice is the launch/bind step, chosen from the same
	// read-model rule `next` uses, never the stale-observation step.
	if model.IsDraft(item.card) {
		return draftAction([]draftEntry{{Path: item.name, Card: item.card}})
	}
	checked := gates.Check(gates.Options{
		Store:  deps.Store,
		Config: deps.Config,
		MaxAge: deps.MaxAge,
		Now:    now,
	})
	owned := make([]model.Finding, 0, len(checked.Findings))
	for _, f := range checked.Findings {
		if f.Card == item.name {
			owned = append(owned, f)
		}
	}
	return next.Next(next.Input{Findings: owned, Cards: []string{item.name}})
}

// showCard is the local JSON projection of one card: the same information the
// Markdown front matter carries, under the snake_case spellings a card uses on
// disk. It lives here rather than as json tags on model.Card because those
// tags are global: they would silently reshape every other JSON surface and
// land on the A4 ownership reflection checks (JMS-83 ruling). The v1.3.0 key
// set is frozen — including a scopeless card's `scope: null` — so a consumer can
// decode the documented shape strictly, and absence is never filled with a
// default. The two R38 members are the exception: they are omitted when empty,
// because an empty collection is not a fact the card holds (S9 §7).
type showCard struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Adapter      string            `json:"adapter"`
	Declared     showDeclared      `json:"declared"`
	Observed     showObserved      `json:"observed"`
	Watch        *showWatch        `json:"watch"`
	Scope        *showScope        `json:"scope"`
	Incarnations []showIncarnation `json:"incarnations"`
	ChangeLog    []showChange      `json:"change_log"`
}

// showDeclared mirrors model.DeclaredFields' stored spellings.
type showDeclared struct {
	Purpose      string `json:"purpose"`
	Notes        string `json:"notes"`
	Keep         bool   `json:"keep"`
	KeyPointer   string `json:"key_pointer"`
	LoginUser    string `json:"login_user"`
	Port         int    `json:"port"`
	Route        string `json:"route"`
	HourlyRate   string `json:"hourly_rate"`
	MonthlyRate  string `json:"monthly_rate"`
	RateSource   string `json:"rate_source"`
	DesiredBuild string `json:"desired_build"`
	// DesiredBuilds is the R38 per-workload expectation. It is one of the
	// declared members omitted when empty, so a card that declares none keeps
	// the exact v1.4.0-before wire shape the v1.3.0 golden pins (S9 §7).
	DesiredBuilds map[string]string `json:"desired_builds,omitempty"`
	// StorageGB and VolumeType are the R43 declared disk. They are omitted when
	// absent, so a card that declares no disk keeps that same wire shape; the
	// rendered pair, not the raw number, is what `show` prints as storage.
	StorageGB  int    `json:"storage_gb,omitempty"`
	VolumeType string `json:"volume_type,omitempty"`
}

// showObserved mirrors model.ObservedFields' stored spellings.
type showObserved struct {
	State        string `json:"state"`
	Address      string `json:"address"`
	Size         string `json:"size"`
	Specs        string `json:"specs"`
	RunningBuild string `json:"running_build"`
	// Workloads is the R38 per-workload observation, omitted when the card has
	// none for the same reason as DesiredBuilds.
	Workloads  []showWorkload `json:"workloads,omitempty"`
	ProviderID string         `json:"provider_id"`
}

// showWorkload mirrors one observed workload entry.
type showWorkload struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// showWatch mirrors the declared watch block; null when the card has none.
type showWatch struct {
	Paths     []string `json:"paths"`
	Processes []string `json:"processes"`
	Services  []string `json:"services"`
	Freshness string   `json:"freshness"`
}

// showScope mirrors the card's creation scope; null when it predates v1.3.0.
type showScope struct {
	Account string `json:"account"`
	Region  string `json:"region"`
}

// showIncarnation mirrors one provider incarnation the card has been.
type showIncarnation struct {
	N          int    `json:"n"`
	ProviderID string `json:"provider_id"`
}

// cloneDesiredBuilds copies the per-workload expectations so the envelope can
// never alias (and so mutate) the decoded card. A nil map stays nil, which is
// what omits the member from the wire.
func cloneDesiredBuilds(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for name, version := range in {
		out[name] = version
	}
	return out
}

// showChange mirrors one append-only change-log entry.
type showChange struct {
	Field string `json:"field"`
	Verb  string `json:"verb"`
	How   string `json:"how"`
	At    string `json:"at"`
}

// newShowCard projects a decoded card onto the wire. It copies every slice so
// the envelope can never alias (and so mutate) the decoded card.
func newShowCard(card model.Card) showCard {
	out := showCard{
		ID:      card.ID,
		Name:    card.Name,
		Adapter: card.Adapter,
		Declared: showDeclared{
			Purpose:       card.Declared.Purpose,
			Notes:         card.Declared.Notes,
			Keep:          card.Declared.Keep,
			KeyPointer:    card.Declared.KeyPointer,
			LoginUser:     card.Declared.LoginUser,
			Port:          card.Declared.Port,
			Route:         card.Declared.Route,
			HourlyRate:    card.Declared.HourlyRate,
			MonthlyRate:   card.Declared.MonthlyRate,
			RateSource:    card.Declared.RateSource,
			DesiredBuild:  card.Declared.DesiredBuild,
			DesiredBuilds: cloneDesiredBuilds(card.Declared.DesiredBuilds),
			StorageGB:     card.Declared.StorageGB,
			VolumeType:    card.Declared.VolumeType,
		},
		Observed: showObserved{
			// R51.1: the rendered state is the derived state, so a card from
			// `new` answers `draft` here exactly as `list` and `status` do.
			// The stored section (`show --section observed`) stays verbatim;
			// this projection is the read model, not a second truth.
			State:        model.DisplayState(card),
			Address:      card.Observed.Address,
			Size:         card.Observed.Size,
			Specs:        card.Observed.Specs,
			RunningBuild: card.Observed.RunningBuild,
			ProviderID:   card.Observed.ProviderID,
		},
	}
	for _, workload := range card.Observed.Workloads {
		out.Observed.Workloads = append(out.Observed.Workloads, showWorkload{Name: workload.Name, Version: workload.Version})
	}
	if card.Watch != nil {
		out.Watch = &showWatch{
			Paths:     append([]string(nil), card.Watch.Paths...),
			Processes: append([]string(nil), card.Watch.Processes...),
			Services:  append([]string(nil), card.Watch.Services...),
			Freshness: card.Watch.Freshness,
		}
	}
	if card.Scope != nil {
		out.Scope = &showScope{Account: card.Scope.Account, Region: card.Scope.Region}
	}
	for _, incarnation := range card.Incarnations {
		out.Incarnations = append(out.Incarnations, showIncarnation{N: incarnation.N, ProviderID: incarnation.ProviderID})
	}
	out.ChangeLog = make([]showChange, 0, len(card.ChangeLog))
	for _, change := range card.ChangeLog {
		out.ChangeLog = append(out.ChangeLog, showChange{Field: change.Field, Verb: change.Verb, How: change.How, At: change.At})
	}
	return out
}

// showStorage renders the card's declared disk (R43/F16) through the one disk
// rule: "10 GB gp3" when both members are declared, "10 GB" when the type is
// not, and "unknown" when no disk is declared at all. It never prints "0 GB":
// an absent size is not a disk, and a declared size with no type claims no type.
func showStorage(card model.Card) string {
	if label := model.DiskLabel(card.Declared.StorageGB, card.Declared.VolumeType); label != "" {
		return label
	}
	return "unknown"
}

// showKnownValue prints a fact the card actually carries. An absent fact is
// the word "unknown", never a guessed address, account or region (C-7).
func showKnownValue(value string) string {
	if strings.TrimSpace(value) == "" {
		return "unknown"
	}
	return strings.TrimSpace(value)
}

// showLastObserved returns the newest observe timestamp on the card. It applies
// the same rule as the stale gate (status lastObservation): only an observe
// entry with a parseable RFC3339 `at` counts, and the newest wins. An empty
// result is UNKNOWN, never a guess.
func showLastObserved(card model.Card) string {
	if stamp := status.LastObservation(card); stamp != "" {
		return stamp
	}
	return "unknown"
}

// showSection renders one front-matter section through yaml.Marshal, so it
// cannot drift from the model's field names. No credential value is read.
func showSection(item listCardRecord, section string, derived status.DerivedSection) (string, bool) {
	var value any
	switch section {
	case "id":
		value = item.card.ID
	case "name":
		value = item.card.Name
	case "adapter":
		value = item.card.Adapter
	case "declared":
		value = item.card.Declared
	case "observed":
		value = item.card.Observed
	case "watch":
		value = item.card.Watch
	case "derived":
		value = derived
	case "change_log":
		value = item.card.ChangeLog
	case "body":
		return string(item.body), true
	default:
		return "", false
	}
	data, err := yaml.Marshal(value)
	if err != nil {
		return "", false
	}
	return string(data), true
}

func showRefusal(f model.Finding) output.Finding {
	return output.Finding{Code: f.Code, Message: f.Message, Fix: f.Fix}
}

// costInput is the one RateInput `show` derives a cost from. It mirrors
// derivedCost (internal/cmd/list.go) field for field; that helper belongs to
// the list card and the two must not disagree, so the R55.6 agreement test
// compares this breakdown's total with `list --json`'s cost_per_day. The wiring
// of VolumePriceFor is the same call list uses, so the disk half is identical.
func costInput(card model.Card) status.RateInput {
	region := ""
	if card.Scope != nil {
		region = card.Scope.Region
	}
	return status.RateInput{
		Source:           card.Declared.RateSource,
		Hourly:           card.Declared.HourlyRate,
		Monthly:          card.Declared.MonthlyRate,
		StorageGB:        card.Declared.StorageGB,
		VolumeType:       card.Declared.VolumeType,
		VolumePerGBMonth: status.VolumePriceFor(card),
		InstanceType:     card.Observed.Size,
		Region:           region,
	}
}

// showCost is the wire shape of R55's `cost` member. Total is the same figure
// `cost_per_day` renders (strict mode included, so one envelope cannot carry
// two answers). CurrencyDay names the unit rather than leaving a bare number.
// Parts and Missing are always arrays: an empty list is a fact, a null is not.
type showCost struct {
	Total       string         `json:"total"`
	CurrencyDay string         `json:"currency_day"`
	Parts       []showCostPart `json:"parts"`
	Missing     []string       `json:"missing"`
}

// showCostPart is one line of the breakdown on the wire. It carries exactly
// the five facts the text line states: which component, at what rate, per what
// period, its share of the day, and where the rate came from.
type showCostPart struct {
	Kind   string `json:"kind"`
	Rate   string `json:"rate"`
	Unit   string `json:"unit"`
	Amount string `json:"amount"`
	Source string `json:"source"`
}

// newShowCost projects a breakdown onto the wire. It copies every slice, so
// the envelope can never alias (and so mutate) the derived value.
func newShowCost(b status.Breakdown, total string) showCost {
	parts := make([]showCostPart, 0, len(b.Parts))
	for _, part := range b.Parts {
		parts = append(parts, showCostPart{
			Kind:   part.Kind,
			Rate:   part.Rate,
			Unit:   part.Unit,
			Amount: part.Amount,
			Source: string(part.Source),
		})
	}
	missing := append([]string{}, b.Missing...)
	return showCost{Total: total, CurrencyDay: "USD", Parts: parts, Missing: missing}
}

// showCostWhy prints the R55 text breakdown: one line per cost input, its rate
// and arithmetic, its share of the day and its source, then the audit line and
// any input the card did not supply. An unpriced card still prints - with the
// missing inputs named - instead of an empty table (R55.4).
func showCostWhy(w io.Writer, card model.Card, b status.Breakdown, total string) {
	if total == status.Unknown {
		fmt.Fprintf(w, "cost/day %s\n", total)
	} else {
		fmt.Fprintf(w, "cost/day %s", total)
		if b.Monthly != "" {
			fmt.Fprintf(w, "   (~%s/month)", b.Monthly)
		}
		fmt.Fprintln(w)
	}
	for _, part := range b.Parts {
		fmt.Fprintf(w, "  %-9s %-12s %s = %s   %s",
			part.Kind, showCostLabel(part), part.Arithmetic, part.Amount, showCostSource(part.Source))
		if status.IsFixture(part.Source) {
			fmt.Fprintf(w, " - run %s", priceProbeCommand(card, part.Kind))
		}
		fmt.Fprintln(w)
	}
	// The audit line is only meaningful beside a figure; a withheld or unknown
	// total has no sum to check, so the missing inputs below explain it.
	if total != status.Unknown {
		if unaccounted, ok := b.Unaccounted(); ok {
			fmt.Fprintf(w, "  unaccounted: %s\n", unaccounted)
		}
	}
	for _, field := range b.Missing {
		fmt.Fprintf(w, "  missing: %s\n", field)
	}
}

// showCostLabel is the part's display name, kept out of the wire shape. An
// instance with no observed size says so rather than inventing a type.
func showCostLabel(part status.Part) string {
	if strings.TrimSpace(part.Label) == "" {
		return "unknown"
	}
	return part.Label
}

// showCostSource renders R50's vocabulary for one part. The three catalog
// layers name their layer ("catalog (fixture)"); a manual rate is the word
// itself. An empty source is only "unknown" - it is never guessed.
func showCostSource(src status.PriceSource) string {
	switch src {
	case status.PriceSourceManual, status.PriceSourceProbe:
		return "source: " + string(src)
	case "":
		return "source: unknown"
	default:
		return "source: catalog (" + string(src) + ")"
	}
}
