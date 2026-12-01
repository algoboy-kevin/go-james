// Package gates holds the pure evidence and state-transition rules
// (ARCHITECTURE A5/A6). This file owns the --how resolver: it parses the
// quoted command/API reference an owner supplies and reports refusals as
// model.Finding values carrying card path, field and fix. It does no file,
// network or clock I/O, re-runs no cloud call and holds no package-level
// mutable state.
package gates

import (
	"strings"

	"github.com/algoboy-kevin/go-james/internal/model"
)

// Reference is a parsed --how value: the command the owner ran or the API the
// owner read. Raw is the trimmed, unquoted text. Exactly one of Command and
// API is populated. A Reference names a source; it makes no claim about what
// that source returned, because the resolver cannot re-run the call.
type Reference struct {
	Raw     string
	Command string
	API     string
}

// guessMarkers is a function, not a package variable, so no caller can mutate
// the rule. Markers are matched case-insensitively anywhere in the --how text.
func guessMarkers() []string {
	return []string{
		"i think", "i guess", "i believe", "i feel", "probably", "perhaps",
		"maybe", "seems", "likely", "not sure",
	}
}

// commands is the allowlist of program names that make a --how a command
// reference rather than free text. A first token containing a path separator
// is also accepted as a program path.
func commands() []string {
	return []string{
		"james", "hermes", "aws", "gcloud", "az", "kubectl", "helm",
		"terraform", "docker", "doctl", "curl", "wget", "ssh", "scp",
		"rsync", "dig", "ping", "traceroute", "cat", "ls", "ps", "top",
		"uname", "systemctl", "launchctl", "stat", "find", "grep", "jq",
		"yq", "git", "gh", "openstack", "virsh", "sudo", "time", "env",
		"printenv", "date", "whoami", "hostname",
	}
}

func httpMethods() []string {
	return []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"}
}

// ResolveEvidence parses one --how value. On success it returns the parsed
// reference, a zero finding and ok=true. On refusal it returns a zero
// reference and a model.Finding with Code evidence_missing or
// evidence_free_text, Severity error, Card=path, Field=field and an actionable
// Fix. An empty value is "missing"; a guess or any text that is not a
// command/API reference is "free text".
func ResolveEvidence(path, field, how string) (Reference, model.Finding, bool) {
	if field == "" {
		field = "how"
	}
	const fix = `pass --how "<command you ran or API you read>"`
	refuse := func(code, message string) (Reference, model.Finding, bool) {
		return Reference{}, model.Finding{
			Code:     code,
			Severity: model.SeverityError,
			Card:     path,
			Field:    field,
			Message:  message,
			Fix:      fix,
		}, false
	}

	raw := unquote(strings.TrimSpace(how))
	if raw == "" {
		return refuse("evidence_missing",
			"observe requires --how naming the command you ran or the API you read")
	}
	lower := strings.ToLower(raw)
	for _, marker := range guessMarkers() {
		if strings.Contains(lower, marker) {
			return refuse("evidence_free_text",
				"--how must name a command or API, not a guess: "+raw)
		}
	}
	ref, ok := parseReference(raw)
	if !ok {
		return refuse("evidence_free_text",
			"--how is not a command or API reference: "+raw)
	}
	return ref, model.Finding{}, true
}

// unquote removes one matching pair of surrounding quotes. Cobra has already
// removed the shell's quotes, so this only matters for a caller that passes an
// already-quoted reference (a config value or a test fixture).
func unquote(s string) string {
	if len(s) < 2 {
		return s
	}
	first, last := s[0], s[len(s)-1]
	if (first == '"' && last == '"') || (first == '\'' && last == '\'') || (first == '`' && last == '`') {
		return strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

// parseReference accepts the fixed quoted form: at least two whitespace
// tokens whose first token names a known command, a program path, an HTTP
// method or an API path/URL. A single bare word is free text, not evidence.
func parseReference(raw string) (Reference, bool) {
	tokens := strings.Fields(raw)
	if len(tokens) < 2 {
		return Reference{}, false
	}
	first := strings.Trim(tokens[0], "`\"'")
	switch {
	case isMethod(first), isAPIReference(first):
		return Reference{Raw: raw, API: raw}, true
	case isCommand(first):
		return Reference{Raw: raw, Command: raw}, true
	default:
		return Reference{}, false
	}
}

func isMethod(token string) bool {
	for _, method := range httpMethods() {
		if strings.EqualFold(token, method) {
			return true
		}
	}
	return false
}

func isAPIReference(token string) bool {
	return strings.HasPrefix(token, "/") || strings.Contains(token, "://")
}

func isCommand(token string) bool {
	lower := strings.ToLower(token)
	for _, name := range commands() {
		if lower == name {
			return true
		}
	}
	return strings.ContainsAny(token, "/\\")
}
