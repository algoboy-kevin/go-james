// File refusal.go: the one stable permission-refusal mapping.
//
// Every classified awscli denial becomes a Refusal with fixed text. The
// mapping keys on awscli.Denial.Code, the stable contract; Denial.Kind is
// diagnostic and never changes a message. Provider stderr, the argv that
// produced it and the environment are never echoed, so no credential-shaped
// text can reach a card, a report or an error string. A refusal writes no
// card: the caller stops before its single write.
package adapter

import "github.com/algoboy-kevin/go-james/internal/awscli"

// RefusalForDenial maps a classified provider denial onto its stable refusal.
// The second result is false for a zero or unknown denial: the caller has no
// stable code to report and must not invent one. Messages and fix lines are
// fixed literals; the denial carries no text, and nothing here reads a field
// value, so a card's account, region or provider id can never be echoed.
func RefusalForDenial(denial awscli.Denial) (Refusal, bool) {
	switch denial.Code {
	case awscli.CodePermission:
		return Refusal{Code: awscli.CodePermission, Field: AccountFlag,
			Message: "the AWS profile refused the billed action",
			Fix:     "grant the required ec2 rights to the default profile, or use an account that has them"}, true
	case awscli.CodeTimeout:
		return Refusal{Code: awscli.CodeTimeout, Field: "aws",
			Message: "the AWS CLI call exceeded its deadline",
			Fix:     "retry when the provider is reachable; no card was changed"}, true
	case awscli.CodeSpawnFailed:
		return Refusal{Code: awscli.CodeSpawnFailed, Field: "aws",
			Message: "the AWS CLI could not be started",
			Fix:     "install the AWS CLI on PATH; no card was changed"}, true
	case awscli.CodeBadJSON:
		return Refusal{Code: awscli.CodeBadJSON, Field: "aws",
			Message: "the AWS CLI returned an unreadable response",
			Fix:     "retry; no card was changed"}, true
	case awscli.CodeNotFound:
		return Refusal{Code: awscli.CodeNotFound, Field: "observed.provider_id",
			Message: "the instance was not found in the configured regions",
			Fix:     "refresh the card's observation with james observe"}, true
	case awscli.CodeGeneric:
		return Refusal{Code: awscli.CodeGeneric, Field: "aws",
			Message: "the AWS CLI call failed",
			Fix:     "retry; no card was changed"}, true
	default:
		return Refusal{}, false
	}
}

// PermissionDeniedRefusal returns the exact provider_permission_denied refusal
// a denied read reports. It is the same value RefusalForDenial returns for
// awscli.CodePermission, so there is one permission text and no second
// definition to drift. The text names no instance, region or account value:
// the only field it mentions is the flag the fix speaks about.
func PermissionDeniedRefusal() Refusal {
	refusal, _ := RefusalForDenial(awscli.Denial{Code: awscli.CodePermission})
	return refusal
}

// Scope refusal codes are the billed verb's creation-time scope gate (v1.3.0
// W-1, rulings D-4/D-5; JMS-79). A card with no scope cannot say where its
// machine lives, so a billed verb refuses it rather than falling back to a
// config default; a flag that contradicts the scope is refused rather than
// silently overriding the card. Both are additive stable codes: they are
// reported exactly as spelled and never renumbered or renamed.
const (
	// ProviderScopeMissingCode refuses a billed verb on a scopeless card.
	ProviderScopeMissingCode = "provider_scope_missing"
	// ScopeMismatchCode refuses an --account/--region that contradicts the
	// account and region the card records.
	ScopeMismatchCode = "scope_mismatch"
)

// stableRefusalCodes is every stable refusal code this package reports. Codes
// are additive: an entry is never renamed or removed, because an owner or a
// viewer may key on it.
var stableRefusalCodes = []string{
	// Classified provider denials (internal/awscli/classify.go).
	awscli.CodePermission,
	awscli.CodeTimeout,
	awscli.CodeSpawnFailed,
	awscli.CodeBadJSON,
	awscli.CodeNotFound,
	awscli.CodeGeneric,
	// Adapter lifecycle and read guards.
	LifecycleAmbiguousCode,
	ProfileUnsupportedCode,
	ProfileNameInvalidCode,
	RegionRequiredCode,
	RegionAmbiguousCode,
	InvalidInstanceIDCode,
	UnknownOperationCode,
	AccountRequiredCode,
	SecretValueCode,
	HowRequiredCode,
	PlanIDRequiredCode,
	ConfirmationRequiredCode,
	CardIDRequiredCode,
	AdapterRequiredCode,
	// Creation-time scope gate for the billed verbs (v1.3.0 W-1, JMS-79).
	ProviderScopeMissingCode,
	ScopeMismatchCode,
}

// RefusalCodeStable reports whether code is one of the additive stable refusal
// codes. A renamed or invented code is not stable, so a caller can refuse to
// treat it as a contract value.
func RefusalCodeStable(code string) bool {
	for _, stable := range stableRefusalCodes {
		if code == stable {
			return true
		}
	}
	return false
}
