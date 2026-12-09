package awscli

// File provider.go: the provider's own error, as the AWS CLI printed it
// (JMS-118, R64.1).
//
// The classifier collapses every failure into a stable code (awscli.Code*),
// which is what a card, a script or a viewer keys on. That code is lossy on
// purpose: it says "not found", not which instance, and it cannot tell a
// throttled call from a rejected one. This file reads the cause back out of the
// same stderr the classifier saw, so the refusal can quote the provider instead
// of paraphrasing it. Nothing here decides a stable code, echoes an argv or
// reads the environment: it is a pure string function over one captured line.

import (
	"strings"
	"unicode"
)

// ProviderError is the provider's own error: the code it reported and the
// sentence it attached to it, e.g. InvalidInstanceID.NotFound and "The
// instance ID 'i-0123abcd' does not exist".
type ProviderError struct {
	Code    string
	Message string
}

// The two spellings the AWS CLI uses for a service error. The first is the
// CLI's wrapper, the second is botocore's own "<Code>: <message>" form.
const (
	providerWrapper = "An error occurred ("
	providerOpSep   = "operation:"
)

// ParseProviderError extracts the provider's code and message from a failed
// call's stderr. It reports false when the text carries nothing shaped like a
// provider code, so a caller can fall back to its stable text instead of
// inventing a cause. The message is collapsed onto one line: a refusal is one
// sentence on both surfaces.
func ParseProviderError(stderr string) (ProviderError, bool) {
	text := strings.ReplaceAll(stderr, "\r\n", "\n")
	if start := strings.Index(text, providerWrapper); start >= 0 {
		rest := text[start+len(providerWrapper):]
		end := strings.IndexByte(rest, ')')
		if end < 0 {
			return ProviderError{}, false
		}
		code := strings.TrimSpace(rest[:end])
		if !validProviderCode(code) {
			return ProviderError{}, false
		}
		return ProviderError{Code: code, Message: providerMessage(rest[end+1:])}, true
	}
	for _, line := range strings.Split(text, "\n") {
		code, message, ok := prefixedProviderError(line)
		if ok {
			return ProviderError{Code: code, Message: message}, true
		}
	}
	return ProviderError{}, false
}

// providerMessage takes the sentence that follows the CLI's "operation:"
// marker, or the remainder after the first colon when the wrapper has none.
// Everything after it belongs to the same sentence and is collapsed with it.
func providerMessage(rest string) string {
	if i := strings.Index(rest, providerOpSep); i >= 0 {
		return collapseSpace(rest[i+len(providerOpSep):])
	}
	if i := strings.IndexByte(rest, ':'); i >= 0 {
		return collapseSpace(rest[i+1:])
	}
	return ""
}

// prefixedProviderError reads botocore's "<Code>: <message>" spelling, e.g.
// "InvalidInstanceID.NotFound: The instance ID 'i-…' does not exist". The
// prefix must look like a provider code on its own, so prose that happens to
// contain a colon is never promoted into the contract's neighbourhood.
func prefixedProviderError(line string) (string, string, bool) {
	code, message, ok := strings.Cut(strings.TrimSpace(line), ":")
	if !ok {
		return "", "", false
	}
	code = strings.TrimSpace(code)
	if !validProviderCode(code) || code != strings.TrimSpace(strings.Fields(code)[0]) {
		return "", "", false
	}
	return code, collapseSpace(message), true
}

// validProviderCode accepts the shape every EC2 error code has: letters,
// digits and the separators ".", "_" and "-", starting with a letter, long
// enough to be a name and short enough to be one. A single capitalised word
// ("Warning", "Error") is not a code.
func validProviderCode(code string) bool {
	if len(code) < 3 || len(code) > 80 {
		return false
	}
	if !unicode.IsLetter(rune(code[0])) {
		return false
	}
	for _, r := range code {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r):
		case r == '.', r == '_', r == '-':
		default:
			return false
		}
	}
	dotted := strings.ContainsAny(code, "._-")
	upper := false
	for _, r := range code {
		if unicode.IsUpper(r) {
			upper = true
			break
		}
	}
	return dotted || (upper && len(code) >= 8)
}

// collapseSpace trims the text and turns every run of whitespace, including
// the newlines a wrapped message carries, into one space.
func collapseSpace(text string) string {
	return strings.Join(strings.Fields(text), " ")
}
