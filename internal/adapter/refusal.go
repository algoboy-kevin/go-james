// File refusal.go: the one stable permission-refusal mapping, and the one
// place a provider's own cause is folded into it (JMS-118, R64).
//
// Every classified awscli denial becomes a Refusal with fixed text. The
// mapping keys on awscli.Denial.Code, the stable contract; Denial.Kind is
// diagnostic and never changes a message. Provider stderr, the argv that
// produced it and the environment are never echoed wholesale, so no
// credential-shaped text can reach a card, a report or an error string. A
// refusal writes no card: the caller stops before its single write.
//
// R64 adds one thing: when the failure carried a provider error, the refusal
// keeps the provider's own code and message and prints them beside the stable
// code, and the fix is chosen from that cause instead of from the stable code
// alone. A deterministic failure (a miss, a denial, a malformed id) can no
// longer be reported as something to retry.
package adapter

import (
	"errors"
	"strings"

	"github.com/algoboy-kevin/go-james/internal/awscli"
	"github.com/algoboy-kevin/go-james/internal/model"
)

// RefusalForDenial maps a classified provider denial onto its stable refusal.
// The second result is false for a zero or unknown denial: the caller has no
// stable code to report and must not invent one. Messages and fix lines are
// fixed literals; the denial carries no text, and nothing here reads a field
// value, so a card's account, region or provider id can never be echoed.
//
// This is the shape for a caller that holds only the code. A caller that still
// has the call's stderr uses RefusalForCall, which adds the provider's cause.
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
			Fix:     "run the same aws call by hand to see what the endpoint returned, then record it with james observe; no card was changed"}, true
	case awscli.CodeNotFound:
		return Refusal{Code: awscli.CodeNotFound, Field: "observed.provider_id",
			Message: "the instance was not found in the configured regions",
			Fix:     "run 'james sync' to rediscover the instance, or record where it lives with 'james adopt --existing <provider-id> --account <profile> --region <region>'"}, true
	case awscli.CodeGeneric:
		return Refusal{Code: awscli.CodeGeneric, Field: "aws",
			Message: "the AWS CLI call failed",
			Fix:     "read the provider's message and correct the request; if it named nothing, check the profile, region and provider id with 'james preflight <card>'; no card was changed"}, true
	default:
		return Refusal{}, false
	}
}

// RefusalForCall maps one finished provider call onto its refusal: the stable
// classification, the provider's own code and message when the call's stderr
// carried them, and a fix selected from that cause.
func RefusalForCall(denial awscli.Denial, stderr string) (Refusal, bool) {
	cause, hasCause := awscli.ParseProviderError(stderr)
	return refusalWithCause(denial, cause, hasCause)
}

// refusalWithCause folds a provider cause into the stable mapping. With no
// cause the table's own text stands unchanged, so a call that printed nothing
// readable reads exactly as it always has.
func refusalWithCause(denial awscli.Denial, cause awscli.ProviderError, hasCause bool) (Refusal, bool) {
	refusal, ok := RefusalForDenial(denial)
	if !ok {
		return Refusal{}, false
	}
	if !hasCause {
		return refusal, true
	}
	return withProviderCause(refusal, cause), true
}

// withProviderCause returns base carrying the provider's own error: the typed
// fields, the cause-derived fix, and a Message that is the rendering of the
// sentence, so a text surface and a JSON surface print one string.
func withProviderCause(base Refusal, cause awscli.ProviderError) Refusal {
	base.ProviderCode = cause.Code
	base.ProviderMessage = safeProviderMessage(cause.Message)
	base.Fix = fixForCause(cause.Code, base.Fix)
	base.Message = base.Sentence()
	return base
}

// safeProviderMessage keeps a provider message only when it carries no
// credential-shaped material and fits a refusal. The message is provider text,
// which is exactly why it is filtered: an error body can quote an ARN, a
// request id or, on a bad day, a credential. A dropped message leaves the
// provider's code, which is the part the operator acts on.
func safeProviderMessage(message string) string {
	message = strings.Join(strings.Fields(message), " ")
	if message == "" || model.CredentialMaterialShaped(message) {
		return ""
	}
	const limit = 400
	if len(message) > limit {
		// Cut on a rune boundary so a truncated sentence stays valid text.
		cut := limit
		for cut > 0 && !utf8Start(message[cut]) {
			cut--
		}
		message = strings.TrimSpace(message[:cut]) + "…"
	}
	return message
}

// utf8Start reports whether b begins a UTF-8 sequence.
func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// Cause classes. They are the provider's vocabulary, not the CLI's: the fix is
// chosen from what the provider said went wrong, which is the only thing that
// can tell a retryable failure from a permanent one (R64.2).
const (
	causeNotFound   = "not_found"
	causePermission = "permission"
	causeMalformed  = "malformed"
	causeParameter  = "parameter"
	causeThrottled  = "throttled"
	causeTimeout    = "timeout"
	causeRejected   = "rejected"
)

// causeClass groups a provider code. Anything recognised but not transient is
// "rejected": a deterministic failure must never read as a retry.
func causeClass(code string) string {
	lower := strings.ToLower(strings.TrimSpace(code))
	switch {
	case lower == "", strings.HasSuffix(lower, ".notfound"), lower == "notfound":
		if lower == "" {
			return ""
		}
		return causeNotFound
	case matchesAny(lower, "unauthorizedoperation", "accessdenied", "accessdeniedexception",
		"authfailure", "unauthorizedaccess", "optinrequired", "forbidden",
		"signaturedoesnotmatch", "invalidclienttokenid", "expiredtoken"):
		return causePermission
	case matchesAny(lower, "invalidinstanceid.malformed", "invalidinstanceid"):
		return causeMalformed
	case matchesAny(lower, "invalidparametervalue", "invalidparametercombination",
		"invalidparameter", "validationerror", "malformedinput", "invalidinput"):
		return causeParameter
	case matchesAny(lower, "requestlimitexceeded", "throttling", "throttlingexception",
		"requestthrottled", "slowdown", "toomanyrequests", "provisionedthroughputexceeded"):
		return causeThrottled
	case matchesAny(lower, "requesttimeout", "serviceunavailable", "internalerror",
		"internalfailure", "unavailable", "timeout", "connectionreset",
		"econnreset", "econnrefused", "networkerror"):
		return causeTimeout
	}
	return causeRejected
}

func matchesAny(value string, options ...string) bool {
	for _, option := range options {
		if value == option {
			return true
		}
	}
	return false
}

// fixForCause selects the fix from the provider's cause. fallback is the
// stable-code fix, used only when the provider named no cause at all.
func fixForCause(providerCode, fallback string) string {
	switch causeClass(providerCode) {
	case causeNotFound:
		return "run 'james sync' to rediscover the instance, or record where it lives with " +
			"'james adopt --existing <provider-id> --account <profile> --region <region>'"
	case causePermission:
		return "grant the required ec2 rights to the profile the card records, or use an account that has them"
	case causeMalformed:
		return "record the exact id the provider shows with 'james observe <card> provider_id=<id>' " +
			"or 'james adopt --existing <provider-id>'; this request cannot succeed as written"
	case causeParameter:
		return "correct the parameter the provider's message names, then print a fresh plan; no card was changed"
	case causeThrottled:
		return "wait for the provider's rate limit to clear, then retry; no card was changed"
	case causeTimeout:
		return "retry when the provider is reachable; no card was changed"
	case causeRejected:
		return "correct the request the provider's message describes, then print a fresh plan; no card was changed"
	}
	return fallback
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

// RefusalForInstanceMiss maps a describe miss onto the aws_not_found refusal,
// carrying the provider's own code and message when the read recorded them.
// A miss the provider did not describe (an empty listing) keeps the table's
// text. The boolean is false only when the error is not a miss at all.
func RefusalForInstanceMiss(err error) (Refusal, bool) {
	base, ok := RefusalForDenial(awscli.Denial{Code: awscli.CodeNotFound})
	if !ok || !errors.Is(err, ErrInstanceNotFound) {
		return Refusal{}, false
	}
	miss, hasMiss := err.(*instanceMiss)
	if !hasMiss || !miss.hasCause {
		return base, true
	}
	return withProviderCause(base, miss.cause), true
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
