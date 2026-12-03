// File secret.go: the one credential predicate both surfaces share (R23,
// JMS-85). `set` refuses a declared connection value with it and `validate`
// reports a hand-edited card with it, so the two sides cannot drift. Every
// marker here is a pattern, never a credential value: nothing in this file
// echoes, stores or formats its input.
package model

import "strings"

// SecretShaped reports whether a value looks like a credential rather than a
// human-chosen name. The prefixes are patterns, never credential values. The
// generic rule catches a long unbroken mixed-case-and-digit token while
// allowing ordinary profile names and region ids such as "us-east-1".
//
// It deliberately returns false for any value containing a space, "/", ":",
// "=" or ".", so a path or a URI keeps working; CredentialShaped is the wider
// rule for values a card may not carry at all.
func SecretShaped(value string) bool {
	v := strings.TrimSpace(value)
	if v == "" {
		return false
	}
	for _, prefix := range []string{"AKIA", "ASIA", "ghp_", "gho_", "github_pat_", "sk-", "xoxb-", "xoxp-", "-----BEGIN"} {
		if strings.HasPrefix(v, prefix) {
			return true
		}
	}
	if len(v) < 24 || strings.ContainsAny(v, " \t\r\n/:=.") {
		return false
	}
	var upper, lower, digit bool
	for _, r := range v {
		switch {
		case r >= 'A' && r <= 'Z':
			upper = true
		case r >= 'a' && r <= 'z':
			lower = true
		case r >= '0' && r <= '9':
			digit = true
		}
	}
	return upper && lower && digit
}

// credentialMarkers are the markers SecretShaped only checks at the start of a
// value. They are matched case-insensitively anywhere in it, so a PEM block or
// an inline assignment buried in a longer text is caught too.
var credentialMarkers = []string{
	"-----begin", "private key",
	"ssh-rsa ", "ssh-ed25519 ", "ecdsa-sha2-",
	"secret_access_key", "access_key_id",
	"akia", "asia", "ghp_", "gho_", "github_pat_", "sk-live-", "xoxb-", "xoxp-",
	"api_key=", "apikey=", "api-key=", "password=", "passwd=",
	"token=", "authorization: bearer",
}

// CredentialMaterialShaped reports whether a value carries key material or an
// inline credential assignment. It is SecretShaped widened with the markers
// that rule only checks at the start, so an inline ssh key (whose blob holds
// slashes and dots) and a "password=" assignment are refused as well. It does
// not treat "@" as a credential: that is the inline-login rule, which a numeric
// field such as a port must be able to skip.
func CredentialMaterialShaped(value string) bool {
	v := strings.TrimSpace(value)
	if v == "" {
		return false
	}
	if SecretShaped(v) {
		return true
	}
	lower := strings.ToLower(v)
	for _, marker := range credentialMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// CredentialShaped reports whether a value must not be refused or copied as a
// credential: key material, an inline assignment, a provider token, or an
// inline "user@host" login. This is the composed predicate `set` refuses with
// and `validate` reports with, so a value one surface rejects the other cannot
// accept.
func CredentialShaped(value string) bool {
	v := strings.TrimSpace(value)
	if v == "" {
		return false
	}
	// "user@host" carries an inline login or credential; a pointer names a
	// path, so no card value may hold one.
	return CredentialMaterialShaped(v) || strings.Contains(v, "@")
}
