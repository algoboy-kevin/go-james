// Package gates whole-store check (ARCHITECTURE A6/A7, R5/R16). Check reads
// only through the injected store.Store and config bytes; it runs no cloud
// call, reads no clock of its own (the caller supplies now) and writes
// nothing. Every problem is a model.Finding with a stable code and a fix.
package gates

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/algoboy-kevin/go-james/internal/fields"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/status"
	"github.com/algoboy-kevin/go-james/internal/store"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// SupportedSchemaVersion is the store config version this build reads. A
// different version is a "cannot run" finding (exit 2), not a check result.
const SupportedSchemaVersion = 1

// CardRefPrefix is the explicit whole-store reference form. A reference in a
// card's notes or key pointer with this prefix names another card's id; a
// plain relative file pointer is left alone, so a key path is never mistaken
// for a card link and no credential content is required.
const CardRefPrefix = "card:"

// reasonBodyPrefix is how a destroyed card carries its reason. The card model
// has no reason field (a derived or second-truth field is forbidden), so the
// optional Markdown body is the only place an owner can record one.
const reasonBodyPrefix = "Reason:"

// Options is one check invocation. All I/O is supplied by the caller. A nil
// Prober runs no permission preflight, so a caller that cannot probe (show,
// a read at rest) never touches the network (R19). When set, it is consulted
// only for a card that declares a billed intent and names an AWS adapter.
type Options struct {
	Store       store.Store
	Config      []byte            // config.yaml bytes; nil skips the config pass
	MaxAge      time.Duration     // <= 0 disables the staleness gate
	Now         time.Time         // injected clock for staleness
	Strict      bool              // --strict treats warnings as findings
	DeniedReads map[string]string // card name -> denied cloud call; no call is made here
	Prober      Prober            // nil = no permission preflight
}

// Result is the check outcome. Err means "cannot run" (exit 2); Findings are
// check results (exit 1 on an error, 0 on clean or warning-only output).
type Result struct {
	Findings []model.Finding
	Err      error
	Strict   bool
}

// cardState is one decoded card plus its body. It is local to a Check call.
type cardState struct {
	name string
	card model.Card
	body []byte
}

// Check reads the whole store and returns every finding it can prove in one
// pass. A store or read failure stops with Err; one bad card never hides the
// remaining cards.
func Check(opts Options) Result {
	if opts.Store == nil {
		return Result{Err: errors.New("check needs a store"), Strict: opts.Strict}
	}
	var out []model.Finding
	if len(opts.Config) != 0 {
		var cfg model.Config
		for _, f := range yamlio.DecodeYAML("config.yaml", opts.Config, &cfg) {
			out = append(out, yamlFinding("config.yaml", f))
		}
		if cfg.SchemaVersion != 0 && cfg.SchemaVersion != SupportedSchemaVersion {
			out = append(out, SchemaVersionUnsupportedGate("config.yaml", cfg.SchemaVersion, SupportedSchemaVersion))
			return Result{Findings: normalise(out),
				Err: fmt.Errorf("unsupported store schema_version %d", cfg.SchemaVersion), Strict: opts.Strict}
		}
	}

	names, err := opts.Store.List()
	if err != nil {
		return Result{Findings: normalise(out), Err: fmt.Errorf("list store: %w", err), Strict: opts.Strict}
	}
	cards := make([]cardState, 0, len(names))
	for _, name := range names {
		if !strings.EqualFold(filepath.Ext(name), ".yaml") {
			continue
		}
		data, err := opts.Store.Read(name)
		if err != nil {
			return Result{Findings: normalise(out), Err: fmt.Errorf("read card %q: %w", name, err), Strict: opts.Strict}
		}
		var card model.Card
		_, strict := yamlio.Decode(name, data, &card)
		for _, f := range strict {
			out = append(out, yamlFinding(name, f))
		}
		// A lenient pass keeps field and code findings visible when strict
		// decoding has refused the document.
		front, body, split := yamlio.Split(name, data)
		if len(split) == 0 {
			var doc map[string]any
			if err := yaml.Unmarshal(front, &doc); err == nil && doc != nil {
				out = append(out, documentFindings(name, doc)...)
			}
		}
		cards = append(cards, cardState{name: name, card: card, body: body})
	}

	// Per-card gates.
	ids := make(map[string]string, len(cards))
	for _, item := range cards {
		out = append(out, cardFindings(item, opts.MaxAge, opts.Now)...)
		if item.card.ID == "" {
			continue
		}
		if other, seen := ids[item.card.ID]; seen {
			out = append(out, DuplicateIDGate(item.name, item.card.ID, other))
			continue
		}
		ids[item.card.ID] = item.name
	}

	// Whole-store references: a card:<id> pointer must name a card we read.
	for _, item := range cards {
		for _, field := range []string{"notes", "key_pointer"} {
			for _, ref := range refs(item.card.Declared.Notes, item.card.Declared.KeyPointer, field) {
				id := strings.TrimPrefix(ref, CardRefPrefix)
				if _, ok := ids[id]; !ok {
					out = append(out, UnresolvedRefGate(item.name, "declared."+field, ref))
				}
			}
		}
	}

	// Permission preflight is opt-in and bounded: only a card that declares a
	// billed intent, names the AWS adapter and carries an instance is probed,
	// and only with a Prober the caller supplied. A nil Prober (show, a read
	// at rest) leaves the store offline (R19, S10 §6 ruling 4). A probe that
	// cannot run proves nothing, so it adds no finding rather than a guessed
	// one; the plan verb still refuses when its own probe errors.
	if opts.Prober != nil {
		for _, item := range cards {
			if !BilledIntent(item.card) || !strings.EqualFold(strings.TrimSpace(item.card.Adapter), "aws") {
				continue
			}
			if item.card.Scope == nil || strings.TrimSpace(item.card.Observed.ProviderID) == "" {
				continue
			}
			verb := PrimaryVerb(item.card)
			if verb == "" {
				continue
			}
			result, err := opts.Prober.Probe(verb, ProbeScope{
				Account:    item.card.Scope.Account,
				Region:     item.card.Scope.Region,
				InstanceID: item.card.Observed.ProviderID,
			})
			if err != nil {
				continue
			}
			out = append(out, PreflightFindings(item.name, result, false)...)
		}
	}

	// Denied reads are supplied by the caller: check never calls a cloud API.
	// DeniedReadGate leaves the state it is given unchanged.
	byName := make(map[string]cardState, len(cards))
	for _, item := range cards {
		byName[item.name] = item
	}
	for name, call := range opts.DeniedReads {
		item, ok := byName[name]
		if !ok {
			continue
		}
		_, f := DeniedReadGate(name, item.card.Observed.State, call)
		if f.Code != "" {
			out = append(out, f)
		}
	}

	return Result{Findings: normalise(out), Strict: opts.Strict}
}

// ExitCode is the single A7 mapping for a check run: 0 clean (warnings
// allowed), 1 on any error finding (or a warning under --strict), 2 when the
// run could not complete or the store schema is unsupported.
func ExitCode(r Result) int {
	if r.Err != nil {
		return 2
	}
	for _, f := range r.Findings {
		if f.Code == string(SchemaVersionUnsupported) {
			return 2
		}
		if f.Severity == model.SeverityError || (r.Strict && f.Severity == model.SeverityWarning) {
			return 1
		}
	}
	return 0
}

// cardFindings applies the A6 gates whose inputs are carried by one card.
func cardFindings(item cardState, maxAge time.Duration, now time.Time) []model.Finding {
	var out []model.Finding
	name, card := item.name, item.card
	out = append(out, IDFilenameMismatchGate(name, card.ID))
	if card.Declared.RateSource != "" || card.Declared.HourlyRate != "" || card.Declared.MonthlyRate != "" {
		out = append(out, RateSourceGate(name, card.Declared.RateSource))
	}
	out = append(out, UnsupportedStateGate(name, card.Observed.State))
	out = append(out, DeletedCardGate(name, card.Observed.State, reasonFromBody(item.body), len(card.ChangeLog) != 0))
	out = append(out, MismatchGate(name, card.Declared.DesiredBuild, card.Observed.RunningBuild))
	out = append(out, WorkloadGates(name, card)...)
	if maxAge > 0 {
		out = append(out, StaleGate(name, lastObservation(card), maxAge, now))
	}
	for i, change := range card.ChangeLog {
		if change.Verb == string(fields.Observe) {
			out = append(out, EvidenceGate(name, fmt.Sprintf("change_log[%d].how", i), change.How))
		}
	}
	return out
}

// documentFindings applies ownership gates to a leniently parsed front matter
// map. Strict structural problems are already reported separately.
func documentFindings(name string, doc map[string]any) []model.Finding {
	var out []model.Finding
	derived := make(map[string]bool)
	for _, n := range fields.Names(fields.Derived) {
		derived[n] = true
	}
	for _, n := range fields.Names(fields.Derived) {
		if _, ok := doc[n]; ok {
			out = append(out, DerivedFieldGate(name, n))
		}
	}
	// R22 adds three derived names whose root-level watch section is outside
	// the A4 ownership table. The model owns their spellings; they are refused
	// with the same stable code wherever a typed copy appears (A4/A5 rule 2).
	for _, n := range model.R22DerivedFields() {
		derived[n] = true
		if _, ok := doc[n]; ok {
			out = append(out, model.R22DerivedFinding(name, n, n))
		}
	}
	for _, section := range []struct {
		name string
		verb fields.Verb
	}{{"declared", fields.Set}, {"observed", fields.Observe}} {
		m, ok := doc[section.name].(map[string]any)
		if !ok {
			continue
		}
		for field := range m {
			if derived[field] {
				if model.IsR22Derived(field) {
					out = append(out, model.R22DerivedFinding(name, section.name+"."+field, field))
				} else {
					out = append(out, DerivedFieldGate(name, section.name+"."+field))
				}
				continue
			}
			f := FieldOwnerGate(name, section.name+"."+field, section.verb)
			if f.Code != "" {
				out = append(out, f)
			}
		}
	}
	return out
}

// lastObservation returns the newest observe timestamp on a card. The clock
// belongs to the caller; this only picks a value from the change log.
func lastObservation(card model.Card) string {
	var latest time.Time
	stamp := ""
	for _, change := range card.ChangeLog {
		if change.Verb != string(fields.Observe) || strings.TrimSpace(change.At) == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339, strings.TrimSpace(change.At))
		if err != nil {
			continue
		}
		if stamp == "" || at.After(latest) {
			latest, stamp = at, strings.TrimSpace(change.At)
		}
	}
	return stamp
}

// reasonFromBody reads the owner's destruction reason from the first Reason:
// line of the card body. No credential value is needed or accepted here.
func reasonFromBody(body []byte) string {
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, reasonBodyPrefix) {
			return strings.TrimSpace(strings.TrimPrefix(line, reasonBodyPrefix))
		}
	}
	return ""
}

// refs returns the card:<id> references in any of the supplied values. It
// splits on whitespace and trims common punctuation, so a note can carry a
// reference in a sentence without a new field or schema.
func refs(values ...string) []string {
	var out []string
	for _, value := range values {
		for _, token := range strings.Fields(value) {
			token = strings.Trim(token, ".,;:)\"'`")
			if strings.HasPrefix(token, CardRefPrefix) && len(token) > len(CardRefPrefix) {
				out = append(out, token)
			}
		}
	}
	return out
}

// yamlFinding maps a strict-decode problem to the stable code already used by
// internal/validate, so validate and check agree on structural findings.
func yamlFinding(path string, f yamlio.Finding) model.Finding {
	return model.Finding{
		Code:     "invalid_yaml",
		Severity: model.SeverityError,
		Card:     path,
		Field:    f.Field,
		Message:  f.Message,
		Fix:      f.Fix,
	}
}

// normalise de-duplicates and sorts findings so check output is stable.
func normalise(in []model.Finding) []model.Finding {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[model.Finding]bool, len(in))
	out := make([]model.Finding, 0, len(in))
	for _, f := range in {
		if f.Code == "" {
			continue // a gate that did not fire contributes no finding
		}
		if seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Card != b.Card {
			return a.Card < b.Card
		}
		if a.Field != b.Field {
			return a.Field < b.Field
		}
		if a.Code != b.Code {
			return a.Code < b.Code
		}
		if a.Message != b.Message {
			return a.Message < b.Message
		}
		return a.Fix < b.Fix
	})
	return out
}

// WorkloadGates applies the R38 per-workload rules whose inputs one card
// carries: one mismatch per drifted workload (the shared build_mismatch code,
// a field that names the workload) and workload_absent for a declared workload
// with no observation. Both are warnings, so a missing observation is reported
// as drift-free but unproven rather than as a healthy host. The scalar pair is
// already covered by MismatchGate, so a card with no collection is unchanged.
func WorkloadGates(path string, card model.Card) []model.Finding {
	var out []model.Finding
	seen := make(map[string]bool, len(card.Observed.Workloads))
	for _, workload := range card.Observed.Workloads {
		if seen[workload.Name] {
			out = append(out, model.WorkloadDuplicateFinding(path, workload.Name))
			continue
		}
		seen[workload.Name] = true
		if finding := status.WorkloadMismatchFinding(path, workload.Name, card.Declared.DesiredBuilds[workload.Name], workload.Version); finding.Code != "" {
			out = append(out, finding)
		}
	}
	names := make([]string, 0, len(card.Declared.DesiredBuilds))
	for name := range card.Declared.DesiredBuilds {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if _, observed := model.WorkloadIndex(&card, name); !observed {
			out = append(out, status.WorkloadAbsentFinding(path, name))
		}
	}
	return out
}
