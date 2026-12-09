// Package gates permission preflight contract (R41, S10, v1.5.0/v1.6.0).
//
// A plan is a billing contract, so james must not issue one it cannot honour.
// Before a billed verb mints a plan id it probes the real least-privilege
// call for the permissions that verb requires and records what it found.
// A gap is typed once here, and the two kinds never collapse:
//
//	POLICY.MISSING          a permission the verb needs; error, no plan id
//	POLICY.PARTIAL          only an optional field (the disk) is unfilled;
//	                        warning, the field stays unknown, per_day shows ?
//	CAPABILITY.NOT_SUPPORTED a verb james does not implement; error naming a
//	                        scope gap in james, never an IAM hint
//
// The file is pure: names and probe outcomes in, findings out. The probe
// itself is the real call (adapter.AWSProber), never iam:SimulatePrincipalPolicy,
// because a simulated answer is not evidence and needs its own permission.
package gates

import (
	"fmt"
	"strings"

	"github.com/algoboy-kevin/go-james/internal/model"
)

// Stable preflight codes. They are the public surface read by check, next and
// the plan gate, so they are named constants rather than literals at each
// call site (S10 §1). They are never renamed or removed.
const (
	// PolicyMissingCode is a permission the verb requires but the scope lacks.
	// It is an error at check and refuses a plan: no plan id is minted.
	PolicyMissingCode = "POLICY.MISSING"
	// PolicyPartialCode is a permission that only fills an optional field. It
	// is a warning, the field stays unknown and the plan is still issued.
	PolicyPartialCode = "POLICY.PARTIAL"
	// CapabilityNotSupportedCode is a verb james does not implement. It is
	// distinct from POLICY.MISSING on purpose: conflating them sends an
	// operator to debug IAM for a gap in james, and it is never downgradable.
	CapabilityNotSupportedCode = "CAPABILITY.NOT_SUPPORTED"
	// PermissionsUnverifiedCode refuses an apply of a --best-effort plan that
	// carries no explicit --yes. The risk an operator accepted has to be
	// confirmed, not implied by a plan id (R41.4).
	PermissionsUnverifiedCode = "permissions_unverified"
)

// Permission states stamped on a plan and, at apply, on the card. The empty
// string means "no probe ran" (a non-AWS card, or a caller that injected no
// prober); it is not a claim of verification.
const (
	PermissionsVerified   = "verified"
	PermissionsUnverified = "unverified"
)

// Permission is one permission a verb needs. Optional=true means the
// permission only fills an optional field (the card's disk), so its absence
// is POLICY.PARTIAL rather than a refusal.
type Permission struct {
	Action   string
	Optional bool
}

// permissions is the one table of what each billed verb requires. The action
// spellings are the IAM action names a fix line names (never an ARN, per the
// S10 §6 ruling: the probe proves the permission, not the resource).
func permissions(verb string) ([]Permission, bool) {
	switch verb {
	case "start":
		return []Permission{
			{Action: "ec2:StartInstances"},
			{Action: "ec2:DescribeInstances"},
			{Action: "ec2:DescribeVolumes", Optional: true},
		}, true
	case "stop":
		return []Permission{
			{Action: "ec2:StopInstances"},
			{Action: "ec2:DescribeInstances"},
			{Action: "ec2:DescribeVolumes", Optional: true},
		}, true
	case "destroy":
		return []Permission{
			{Action: "ec2:TerminateInstances"},
			{Action: "ec2:DescribeInstances"},
			{Action: "ec2:DescribeVolumes", Optional: true},
		}, true
	}
	return nil, false
}

// Permissions returns the permissions one verb requires, in probe order. The
// second result is false for a verb james does not implement (create today).
// The slice is fresh, so a caller cannot edit the contract through it.
func Permissions(verb string) ([]Permission, bool) {
	got, ok := permissions(strings.TrimSpace(verb))
	if !ok {
		return nil, false
	}
	return append([]Permission(nil), got...), true
}

// ImplementedVerbs returns the billed verbs james implements, in declaration
// order. A verb outside this list is either a capability gap (create) or an
// unknown operation.
func ImplementedVerbs() []string { return []string{"start", "stop", "destroy"} }

// unimplementedVerbs is the one table of verbs james knows by name but does
// not implement. It is a package variable so a test can extend it and prove
// both surfaces (`adapters`' not-implemented list and the
// CAPABILITY.NOT_SUPPORTED verdict) read this table and nothing else (R54.2).
var unimplementedVerbs = []string{"create"}

// UnimplementedVerbs returns the verbs james knows by name but does not
// implement. It is deliberately narrow: a typo stays an unknown operation,
// while `create` — the S10 example — is a capability gap, not a bad spelling.
// The slice is fresh, so a caller cannot edit the table through it.
func UnimplementedVerbs() []string { return append([]string(nil), unimplementedVerbs...) }

// IsUnimplementedVerb reports whether verb is a capability gap.
func IsUnimplementedVerb(verb string) bool {
	for _, name := range UnimplementedVerbs() {
		if strings.TrimSpace(verb) == name {
			return true
		}
	}
	return false
}

// PermissionAdapter is the adapter whose verbs carry a provider-permission
// contract. It is the S10 table's adapter: the actions are EC2 IAM names, so a
// card on another adapter has nothing to probe even though it has the same
// billed verbs.
const PermissionAdapter = "aws"

// unimplementedRequirements is the S10 probe set extended to a verb james
// knows by name but does not implement. It is deliberately apart from
// permissions(): permissions() is the policy set of a verb james bills, and a
// capability gap must never become a policy gap (R41.3). Only preflight and
// `adapters` read this table, to state what launching would require (R53, R54).
func unimplementedRequirements(verb string) ([]Permission, bool) {
	switch strings.TrimSpace(verb) {
	case "create":
		// R56's launch command implies RunInstances; observation is what the
		// card needs afterwards to bind and price the instance it gets.
		return []Permission{
			{Action: "ec2:RunInstances"},
			{Action: "ec2:DescribeInstances"},
			{Action: "ec2:DescribeVolumes", Optional: true},
		}, true
	}
	return nil, false
}

// UnimplementedRequirements returns the provider actions a verb james does not
// implement would require, in probe order. The second result is false for a
// verb with no such entry; the slice is fresh.
func UnimplementedRequirements(verb string) ([]Permission, bool) {
	got, ok := unimplementedRequirements(strings.TrimSpace(verb))
	if !ok {
		return nil, false
	}
	return append([]Permission(nil), got...), true
}

// RequiredActions is the probe set for one verb: the policy set of an
// implemented verb, or the would-require set of an unimplemented one. The
// prober and preflight read this, so a draft card can be probed for the
// permissions launching would need without a plan ever treating `create` as a
// policy gap.
func RequiredActions(verb string) ([]Permission, bool) {
	if got, ok := Permissions(verb); ok {
		return got, true
	}
	return UnimplementedRequirements(verb)
}

// ProbeScope is where a permission is probed: the card's creation-time
// account and region plus the instance the verb would act on. It is a value,
// so no probe can widen the scope the card records (W-1/JMS-79). The JSON tags
// are the preflight envelope's spelling of the same two facts; they carry no
// credential and no ARN.
type ProbeScope struct {
	Account    string `json:"account"`
	Region     string `json:"region"`
	InstanceID string `json:"instance_id,omitempty"`
}

// String names the scope as a fix line does: account and region ids only,
// never a credential value and never an ARN.
func (s ProbeScope) String() string {
	return fmt.Sprintf("account %q region %q", strings.TrimSpace(s.Account), strings.TrimSpace(s.Region))
}

// ProbeOutcome is what one least-privilege call proved. Denied is true only
// when the provider answered a permission refusal; a resource or parameter
// error means the request passed authorization, so it is not a denial.
type ProbeOutcome struct {
	Action   string
	Optional bool
	Denied   bool
	How      string // the exact command that produced this outcome
}

// ProbeResult is one verb's probe: the outcomes in requirement order and the
// scope they were probed in.
type ProbeResult struct {
	Verb     string
	Scope    ProbeScope
	Outcomes []ProbeOutcome
}

// Prober answers whether a verb's permissions hold in one scope. The
// production implementation is adapter.AWSProber, which runs the real
// least-privilege call through the process seam; tests inject a fake.
type Prober interface {
	Probe(verb string, scope ProbeScope) (ProbeResult, error)
}

// BilledIntent reports whether a card declares a billed intent, the only
// condition under which `check` probes (S10 §6 ruling 4). A plain read of a
// local card never touches the network: R19 guarantees a store at rest can be
// read without one. A recorded provider id, or a running/stopped target,
// declares the intent; a draft card with no instance does not.
func BilledIntent(card model.Card) bool {
	if strings.TrimSpace(card.Observed.ProviderID) != "" {
		return true
	}
	switch strings.TrimSpace(card.Observed.State) {
	case "active", "stopped":
		return true
	}
	return false
}

// PrimaryVerb is the billed verb a card's state makes relevant, used by check
// so one card costs one probe. A stopped card can start, an active card can
// stop, and a draft or unknown state with an instance can start. A terminal
// destroyed card has no next billed verb.
func PrimaryVerb(card model.Card) string {
	if !BilledIntent(card) {
		return ""
	}
	switch strings.TrimSpace(card.Observed.State) {
	case "destroyed":
		return ""
	case "active":
		return "stop"
	case "stopped":
		return "start"
	}
	if strings.TrimSpace(card.Observed.ProviderID) != "" {
		return "start"
	}
	return ""
}

// PreflightVerbs returns the verbs `james preflight` probes for one card's
// shape (S17 §1). A draft has no instance, so the instance verbs cannot be
// called: its intent is the launch, and the launch set is what launching would
// require. A bound card is probed for the verb its observed state makes next,
// the same rule check uses. A terminal card needs nothing.
func PreflightVerbs(card model.Card) []string {
	if strings.TrimSpace(card.Observed.State) == "destroyed" {
		return nil
	}
	if model.IsDraft(card) {
		// create is the launch intent: james prints the command (R56) rather
		// than running it, but the account still has to be able to run it.
		return []string{"create"}
	}
	switch strings.TrimSpace(card.Observed.State) {
	case "active":
		return []string{"stop"}
	case "stopped":
		return []string{"start"}
	}
	return []string{"start"}
}

// The preflight verdict vocabulary (R53.1). OK and PARTIAL never refuse; a
// MISSING is the one verdict that makes preflight exit non-zero (R53.2). They
// are the words `plan` prints, not a second vocabulary.
const (
	VerdictOK      = "OK"
	VerdictMissing = "MISSING"
	VerdictPartial = "PARTIAL"
)

// PreflightVerdict is one printed line: one required action, the verdict the
// probe reached, the stable code the plan would carry for it, and the scope it
// was probed in. Code is empty for OK, so a clean run carries no finding code
// at all and no reader has to translate a new one (R53.3).
type PreflightVerdict struct {
	Verb    string     `json:"verb"`
	Action  string     `json:"action"`
	Verdict string     `json:"verdict"`
	Code    string     `json:"code,omitempty"`
	Scope   ProbeScope `json:"scope"`
}

// String renders the line R53.1 asks for: verb, action, verdict, code and
// scope, in that order. A reader can grep the verdict column and paste the
// action without stripping punctuation.
func (v PreflightVerdict) String() string {
	code := strings.TrimSpace(v.Code)
	if code == "" {
		code = "-"
	}
	return fmt.Sprintf("%-9s %-24s %-7s %-15s %s", v.Verb, v.Action, v.Verdict, code, v.Scope)
}

// VerdictsFrom turns one probe result into one verdict per required action.
// The typing is the one PreflightFindings already uses: a denied required
// action is MISSING/POLICY.MISSING and a denied optional action is
// PARTIAL/POLICY.PARTIAL, so the two surfaces cannot disagree about a card.
func VerdictsFrom(result ProbeResult) []PreflightVerdict {
	var out []PreflightVerdict
	for _, outcome := range result.Outcomes {
		verdict := PreflightVerdict{
			Verb:    result.Verb,
			Action:  outcome.Action,
			Verdict: VerdictOK,
			Scope:   result.Scope,
		}
		if outcome.Denied {
			if outcome.Optional {
				verdict.Verdict, verdict.Code = VerdictPartial, PolicyPartialCode
			} else {
				verdict.Verdict, verdict.Code = VerdictMissing, PolicyMissingCode
			}
		}
		out = append(out, verdict)
	}
	return out
}

// AnyMissing reports whether any verdict is MISSING, the only condition that
// makes preflight exit non-zero (R53.2). A PARTIAL is a warning and an empty
// set is a clean run.
func AnyMissing(verdicts []PreflightVerdict) bool {
	for _, verdict := range verdicts {
		if verdict.Verdict == VerdictMissing {
			return true
		}
	}
	return false
}

// PreflightLines renders a whole report as the text surface prints it, one
// line per verdict. It is shared with the tests so the printed form is checked
// against the same rule the command uses.
func PreflightLines(verdicts []PreflightVerdict) []string {
	out := make([]string, 0, len(verdicts))
	for _, verdict := range verdicts {
		out = append(out, verdict.String())
	}
	return out
}

// CapabilityFinding refuses a verb james does not implement. It names the
// capability gap only: no IAM permission, action or ARN appears anywhere in
// the message or the fix, because no grant would make the verb work (R41.3).
func CapabilityFinding(card, verb string) model.Finding {
	return model.Finding{
		Code:     CapabilityNotSupportedCode,
		Severity: model.SeverityError,
		Card:     card,
		Field:    "verb",
		Message:  fmt.Sprintf("james does not implement the %s verb", strings.TrimSpace(verb)),
		Fix:      "plan a billed verb james implements: " + strings.Join(ImplementedVerbs(), ", "),
	}
}

// PolicyMissingFinding is a permission the verb requires. Without
// --best-effort it is an error that refuses the plan; with --best-effort it is
// downgraded to a warning and the plan is stamped permissions: unverified
// (R41.4). The message names the exact action and scope; the fix names the
// action only.
func PolicyMissingFinding(card string, scope ProbeScope, action string, bestEffort bool) model.Finding {
	severity := model.SeverityError
	message := fmt.Sprintf("%s is required for this plan but was denied in %s", action, scope)
	if bestEffort {
		severity = model.SeverityWarning
		message = fmt.Sprintf("%s was denied in %s; --best-effort accepts the risk (permissions: %s)",
			action, scope, PermissionsUnverified)
	}
	return model.Finding{
		Code:     PolicyMissingCode,
		Severity: severity,
		Card:     card,
		Field:    "permissions",
		Message:  message,
		Fix:      fmt.Sprintf("grant %s to the credential profile, then re-plan", action),
	}
}

// PolicyPartialFinding is a permission that only fills an optional field. It
// is always a warning: the field stays unknown, per_day shows ?, and the plan
// is still issued (R41.2). It never refuses and is never downgraded — it is
// already the downgraded kind.
func PolicyPartialFinding(card string, scope ProbeScope, action string) model.Finding {
	return model.Finding{
		Code:     PolicyPartialCode,
		Severity: model.SeverityWarning,
		Card:     card,
		Field:    "permissions",
		Message:  fmt.Sprintf("%s was denied in %s: the disk size stays unknown and per_day is ?", action, scope),
		Fix:      fmt.Sprintf("grant %s to size and price the disk, or keep the disk unknown", action),
	}
}

// PreflightFindings turns one probe result into findings. Every denied
// required permission is POLICY.MISSING (error unless bestEffort), every
// denied optional permission is POLICY.PARTIAL, and an allowed permission
// contributes nothing.
func PreflightFindings(card string, result ProbeResult, bestEffort bool) []model.Finding {
	var out []model.Finding
	for _, outcome := range result.Outcomes {
		if !outcome.Denied {
			continue
		}
		if outcome.Optional {
			out = append(out, PolicyPartialFinding(card, result.Scope, outcome.Action))
			continue
		}
		out = append(out, PolicyMissingFinding(card, result.Scope, outcome.Action, bestEffort))
	}
	return out
}

// DeniedRequired returns the required actions the probe could not exercise,
// in requirement order. It is what makes a plan unverified under
// --best-effort.
func DeniedRequired(result ProbeResult) []string {
	var out []string
	for _, outcome := range result.Outcomes {
		if outcome.Denied && !outcome.Optional {
			out = append(out, outcome.Action)
		}
	}
	return out
}

// VolumesDenied reports whether the optional disk probe was refused, which is
// what leaves the storage value unknown and per_day ? (R41.2).
func VolumesDenied(result ProbeResult) bool {
	for _, outcome := range result.Outcomes {
		if outcome.Denied && outcome.Optional {
			return true
		}
	}
	return false
}

// ProbeCommand names the exact command that produced the first required
// outcome. It is the `how` of the change_log observation the probe is
// recorded as (S10 §4/R41.5); an empty result means the probe ran nothing.
func ProbeCommand(result ProbeResult) string {
	for _, outcome := range result.Outcomes {
		if outcome.Optional || strings.TrimSpace(outcome.How) == "" {
			continue
		}
		return strings.TrimSpace(outcome.How)
	}
	for _, outcome := range result.Outcomes {
		if strings.TrimSpace(outcome.How) != "" {
			return strings.TrimSpace(outcome.How)
		}
	}
	return ""
}

// FirstError returns the first error-severity finding, so a plan gate can
// refuse with one stable code and still hand every warning to the caller.
func FirstError(findings []model.Finding) (model.Finding, bool) {
	for _, f := range findings {
		if f.Severity == model.SeverityError {
			return f, true
		}
	}
	return model.Finding{}, false
}
