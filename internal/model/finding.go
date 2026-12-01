package model

// Severity is the severity of a Finding. Error findings refuse the write or
// make the card invalid; warning findings are reported but do not refuse.
type Severity string

const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
)

// Finding is one stable-code problem or refusal (ARCHITECTURE A6). It is a
// pure value: no I/O, no clock and no package-level state. Code is a stable
// identifier; Card and Field locate the problem; Message and Fix are shown to
// the owner. Fix must be actionable, never a guess.
//
// The --json envelope in internal/output reads Code, Message and Fix; the
// extra Card and Field members let validate/check point at a file and a YAML
// path (PRD §13 req 4). A refusal produced by internal/fields carries the
// exact retry command in Fix.
type Finding struct {
	Code     string   `json:"code"`
	Severity Severity `json:"severity"`
	Card     string   `json:"card,omitempty"`
	Field    string   `json:"field,omitempty"`
	Message  string   `json:"message"`
	Fix      string   `json:"fix"`
}
