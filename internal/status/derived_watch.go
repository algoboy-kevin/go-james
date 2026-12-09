// Watch-derived values (F9/R22). Like derived.go and dashboard.go, this file
// is pure: card values, probe results and an injected clock go in; printed
// values and findings come out. It never opens a file, starts a process, calls
// a clock of its own or writes a card. The command layer runs the probes via
// internal/runner and supplies WatchFacts.
package status

import (
	"sort"
	"strings"
	"time"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/probe"
)

// UnknownValue is the printed figure for every R22 value whose source is
// absent, denied, timed out or unparsable. It is deliberately distinct from
// the price placeholder Unknown ("?"): UNKNOWN never means "not working".
const UnknownValue = "UNKNOWN"

// Stable codes for the watch section. A denied probe and a broken probe are
// separate codes, so an operator can tell a refusal from bad output.
const (
	CodeNoWatch       = "watch_not_configured"
	CodeWatchInvalid  = "watch_invalid"
	CodeTargetInvalid = "watch_target_invalid"
	CodeProbeDenied   = "watch_probe_denied"
	CodeProbeFailed   = "watch_probe_failed"
	CodeProbeInvalid  = "watch_probe_invalid"
	CodeNoObservation = "liveness_unknown_state"
	Live              = "live"
	Down              = "down"
	Fresh             = "fresh"
	StaleValue        = "stale"
	ServicesNone      = "none"
)

// WatchFacts is what the probes actually saw, supplied by the command layer.
// A refusal is carried as a finding with one of the stable codes above; when
// Findings is non-empty the probe facts are deliberately ignored, so a denied
// source can never be read as "no processes" or "no services".
type WatchFacts struct {
	Processes []string
	MTimeSec  int64
	MTimeOK   bool
	Findings  []model.Finding
}

// Refusal returns the first refusal finding, if any. Findings are sorted by
// the command layer, so the result is deterministic.
func (f WatchFacts) Refusal() (model.Finding, bool) {
	if len(f.Findings) == 0 {
		return model.Finding{}, false
	}
	return f.Findings[0], true
}

// DerivedSection is the one read-time R22 section rendered by status and show.
// It is never stored on a card. Services is a sorted set of declared service
// names that were actually seen; [UnknownValue] means the source was denied,
// not an empty set. Findings carries the stable code behind every UNKNOWN.
type DerivedSection struct {
	Card      string          `json:"card,omitempty"`
	Liveness  string          `json:"liveness"`
	Freshness string          `json:"freshness"`
	Services  []string        `json:"services"`
	Findings  []model.Finding `json:"findings,omitempty"`
}

// ProbeRefusal builds a stable finding for a failed probe. The detail is a
// fixed description, not a probe error string, so an error cannot smuggle a
// value or a path into diagnostics. It stays a pure builder: the store path is
// stamped by WithCard at the render boundary, never threaded through Derive.
func ProbeRefusal(field, code, detail string) model.Finding {
	return model.Finding{
		Code:     code,
		Severity: model.SeverityWarning,
		Field:    field,
		Message:  detail,
		Fix:      "fix the watch source and run the read verb again; UNKNOWN is not a negative result",
	}
}

// Liveness comes from the observed state alone: it needs no probe, so a card
// with no watch config still has a known liveness. draft, empty and unknown
// states are UNKNOWN, never guessed as live or down.
func Liveness(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "active", "running":
		return Live
	case "stopped", "destroyed":
		return Down
	default:
		return UnknownValue
	}
}

// Freshness computes watched process/path freshness. Every declared process
// matcher must be seen in the ps output and every watched path must have a
// stat mtime no older than the declared freshness window. A missing window,
// a denied/broken probe or missing stat output yields UNKNOWN with a code.
func Freshness(card model.Card, facts WatchFacts, now time.Time) (string, model.Finding) {
	watch := card.Watch
	if watch == nil || (len(watch.Processes) == 0 && len(watch.Paths) == 0) {
		return UnknownValue, ProbeRefusal("derived.freshness", CodeNoWatch,
			"no watched process or path is declared")
	}
	window, err := time.ParseDuration(strings.TrimSpace(watch.Freshness))
	if err != nil || window <= 0 {
		return UnknownValue, ProbeRefusal("derived.freshness", CodeWatchInvalid,
			"watch.freshness must be a positive duration such as 30m")
	}
	if refusal, ok := facts.Refusal(); ok {
		return UnknownValue, refusal
	}
	for _, matcher := range watch.Processes {
		if !probe.MatchesProcess(facts.Processes, matcher) {
			return StaleValue, model.Finding{}
		}
	}
	if len(watch.Paths) > 0 {
		if !facts.MTimeOK {
			return UnknownValue, ProbeRefusal("derived.freshness", CodeProbeInvalid,
				"no watched path could be stat-ed")
		}
		if now.Unix()-facts.MTimeSec > int64(window/time.Second) {
			return StaleValue, model.Finding{}
		}
	}
	return Fresh, model.Finding{}
}

// ServiceSet computes the declared services that were actually seen in the
// process output, in deterministic order. With no declared services, or a
// denied probe, it reports UNKNOWN with a stable code rather than an empty set.
func ServiceSet(card model.Card, facts WatchFacts) ([]string, model.Finding) {
	if card.Watch == nil || len(card.Watch.Services) == 0 {
		return []string{UnknownValue}, ProbeRefusal("derived.service_set", CodeNoWatch,
			"no service names are declared in the watch block")
	}
	if refusal, ok := facts.Refusal(); ok {
		return []string{UnknownValue}, refusal
	}
	seen := make([]string, 0, len(card.Watch.Services))
	for _, service := range card.Watch.Services {
		if probe.MatchesProcess(facts.Processes, service) {
			seen = append(seen, service)
		}
	}
	if len(seen) == 0 {
		return []string{ServicesNone}, model.Finding{}
	}
	sort.Strings(seen)
	return seen, model.Finding{}
}

// Derive computes the whole watch section for one card. It never edits the
// card, and a card without a watch block gets liveness from its observed state
// and UNKNOWN (with a code) for the two watch-dependent values.
//
// R51.5/S15 §2: a draft has no instance to judge, so every value stays the
// literal UNKNOWN and NO finding is fabricated. Reporting
// `liveness_unknown_state` or `watch_not_configured` for a machine that does
// not exist yet reads as breakage; the missing launch input is the real
// answer, and it belongs to `status`/`next`, not to a derived finding.
func Derive(card model.Card, facts WatchFacts, now time.Time) DerivedSection {
	out := DerivedSection{Services: []string{UnknownValue}}
	if model.IsDraft(card) {
		out.Liveness = UnknownValue
		out.Freshness = UnknownValue
		return out
	}
	var findings []model.Finding

	out.Liveness = Liveness(card.Observed.State)
	if out.Liveness == UnknownValue {
		findings = append(findings, ProbeRefusal("derived.liveness", CodeNoObservation,
			"observed state does not determine liveness"))
	}
	var freshFinding model.Finding
	out.Freshness, freshFinding = Freshness(card, facts, now)
	if freshFinding.Code != "" {
		findings = append(findings, freshFinding)
	}
	var serviceFinding model.Finding
	out.Services, serviceFinding = ServiceSet(card, facts)
	if serviceFinding.Code != "" {
		findings = append(findings, serviceFinding)
	}
	out.Findings = uniqueFindings(findings)
	return out
}

// WithCard stamps a store path onto derived findings that carry none, at the
// render boundary where the command layer knows the card's file name. The
// probe rules stay pure builders that never see a path. The slice is copied,
// so a shared section cannot be mutated by a caller.
func WithCard(path string, in []model.Finding) []model.Finding {
	if len(in) == 0 {
		return nil
	}
	out := make([]model.Finding, len(in))
	copy(out, in)
	for i := range out {
		if out[i].Card == "" {
			out[i].Card = path
		}
	}
	return out
}

func uniqueFindings(in []model.Finding) []model.Finding {
	if len(in) == 0 {
		return nil
	}
	sort.Slice(in, func(i, j int) bool {
		if in[i].Field != in[j].Field {
			return in[i].Field < in[j].Field
		}
		return in[i].Code < in[j].Code
	})
	out := in[:0]
	for _, f := range in {
		if len(out) == 0 || out[len(out)-1] != f {
			out = append(out, f)
		}
	}
	return out
}
