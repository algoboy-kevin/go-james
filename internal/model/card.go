package model

import "strings"

// Card is the decoded shape of one machine card (ARCHITECTURE A4, PRD §6).
// One file holds identity, adapter, declared facts, observed facts and an
// append-only change log. It holds no derived value: cost/day, stale, mismatch
// and progress are computed at read time from a named source (PRD §6 rule 2).
//
// Field spellings here are a design decision under the open D1 question: they
// carry the A4/ops semantics but are not a new ruling. Identity (ID, Name,
// Adapter) is written once by `new` and is immutable; the mutable fields are
// owned by the single-writer table in internal/fields. Change entries are
// appended by the writing verb, never rewritten.
type Card struct {
	ID        string         `yaml:"id"`
	Name      string         `yaml:"name"`
	Adapter   string         `yaml:"adapter"`
	Declared  DeclaredFields `yaml:"declared"`
	Observed  ObservedFields `yaml:"observed"`
	Watch     *WatchConfig   // YAML "watch"; untagged in Go so the A4 ownership reflection test sees no unowned stored field
	ChangeLog []Change       `yaml:"change_log"`
}

// WatchConfig is the owner-declared watch block (F9/R22). It is declaration,
// not observation and not a derived value: it names what a read verb should
// probe, and the probe result is computed on read. The block is optional, so a
// card with no watch config still decodes under the shipped A3 schema; its
// absence means the three R22 derived values are UNKNOWN, never guessed.
// No credential value belongs here: paths, process matchers and service names
// are plain names, and the SSH destination comes from the existing declared
// login_user/port and observed address fields.
// The YAML spelling is still exactly "watch" and the members are
// paths/processes/services/freshness (see MarshalYAML); go.yaml.in/yaml/v3
// maps an untagged struct field by its lower-cased Go name. Keeping the Go
// tags off also leaves the A4 ownership reflection check exact: the watch
// block is a declared section owned by the card author, not a writable field
// in internal/fields (whose file is outside this card's write roots).
type WatchConfig struct {
	Paths     []string
	Processes []string
	Services  []string
	Freshness string // Go duration, e.g. 30m
}

// MarshalYAML renders one card with the shipped A4 spellings and omits an
// unset watch block. It is a value method, so no caller can mutate the card.
func (c Card) MarshalYAML() (any, error) {
	type cardYAML struct {
		ID        string         `yaml:"id"`
		Name      string         `yaml:"name"`
		Adapter   string         `yaml:"adapter"`
		Declared  DeclaredFields `yaml:"declared"`
		Observed  ObservedFields `yaml:"observed"`
		Watch     *WatchConfig   `yaml:"watch,omitempty"`
		ChangeLog []Change       `yaml:"change_log"`
	}
	return cardYAML{
		ID: c.ID, Name: c.Name, Adapter: c.Adapter,
		Declared: c.Declared, Observed: c.Observed,
		Watch: c.Watch, ChangeLog: c.ChangeLog,
	}, nil
}

// R22DerivedFields are the read-time values of the watch section. They have no
// writer: set refuses them, validate and check report a typed copy, and status
// and show render them from observed or probed facts only (PRD §6 rule 2).
func R22DerivedFields() []string {
	return []string{"liveness", "freshness", "service_set"}
}

// DerivedTypedCode is the stable refusal code for typing any derived value.
// It is spelled once here so set, validate and check agree without importing
// each other; internal/fields owns the same spelling for the older derived
// names, and the two tables must stay in step.
const DerivedTypedCode = "derived_field_typed"

// R22DerivedFinding refuses a typed R22 derived value by name. Path is the
// card or field location; the finding never echoes a value.
func R22DerivedFinding(path, field, name string) Finding {
	return Finding{
		Code:     DerivedTypedCode,
		Severity: SeverityError,
		Card:     path,
		Field:    field,
		Message:  name + " is derived and has no writer: it is computed at read time, never typed",
		Fix:      "remove \"" + name + "\" from the card; computed values are not stored",
	}
}

// IsR22Derived reports whether name is one of the R22 derived values.
func IsR22Derived(name string) bool {
	for _, derived := range R22DerivedFields() {
		if name == derived {
			return true
		}
	}
	return false
}

// DeclaredFields is owner intent: only `set` may write these fields (A4).
// Rate values are decimal strings, not floats: the command layer never
// invents or rounds a price, and an unknown rate stays "?" (A5/D9).
type DeclaredFields struct {
	Purpose      string `yaml:"purpose"`
	Notes        string `yaml:"notes"`
	Keep         bool   `yaml:"keep"` // true = keep, false = throwaway
	KeyPointer   string `yaml:"key_pointer"`
	LoginUser    string `yaml:"login_user"`
	Port         int    `yaml:"port"`
	Route        string `yaml:"route"`
	HourlyRate   string `yaml:"hourly_rate"`
	MonthlyRate  string `yaml:"monthly_rate"`
	RateSource   string `yaml:"rate_source"` // api | catalog | manual
	DesiredBuild string `yaml:"desired_build"`
}

// Stable value codes for the R23 pointer fields. The secret code lives in
// internal/adapter because that is the existing secret guard; these two are
// the value-shape rules that let `set` and `validate` agree on one answer.
// KeyPointerMissingCode is the use-time rule: a pointer may name a file that
// is not there yet, so the check belongs where the file is needed, never in
// `set`.
const (
	PortRangeCode         = "port_out_of_range"
	KeyPointerPathCode    = "key_pointer_not_a_path"
	KeyPointerMissingCode = "key_pointer_missing"
)

// PointerFields returns the four declared connection fields pinned by R23.
// The slice is fresh, so a caller cannot edit the contract through it.
func PointerFields() []string {
	return []string{"key_pointer", "login_user", "port", "route"}
}

// ValidPort reports whether n is a usable SSH port. The embedded schema
// carries the same 1..65535 range; this pure helper keeps `set` and
// `validate` on that range without either restating the number.
func ValidPort(n int) bool { return n >= 1 && n <= 65535 }

// IsKeyPointerPath reports whether value can be stored in key_pointer: a
// relative path (including a home-relative `~/…`) or a named provider key,
// never key contents (PRD §6 rule 5, R23).
//
// An absolute path is refused because a card must not encode one machine's
// layout: the card is portable, the machine is not. A `~/…` pointer stays in
// the card verbatim and is expanded only when it becomes an argument
// (ExpandKeyPointer), so no expansion is ever stored. `~user` is refused: it
// names another account's home, which is not portable either.
//
// Traversal, whitespace, an inline login and inline key markers are not paths.
// Credential-content detection proper is adapter.SecretShaped's job; this
// check is purely about the shape a pointer may take.
func IsKeyPointerPath(value string) bool {
	if value == "" || strings.ContainsAny(value, " 	\r\n") {
		return false
	}
	if strings.HasPrefix(value, "/") || strings.Contains(value, `\`) {
		return false
	}
	// A leading `~` is legal only as `~/…`: `~` alone names a directory and
	// `~user` names another account's home.
	if strings.HasPrefix(value, "~") && !strings.HasPrefix(value, "~/") {
		return false
	}
	for _, part := range strings.Split(value, "/") {
		if part == ".." {
			return false
		}
	}
	if strings.Contains(value, "@") {
		return false
	}
	for _, marker := range []string{"-----BEGIN", "PRIVATE KEY", "ssh-rsa ", "ssh-ed25519 ", "ecdsa-sha2-"} {
		if strings.Contains(value, marker) {
			return false
		}
	}
	return true
}

// KeyPointerFileRef reports whether a pointer names a file on this machine, and
// so becomes an `-i` argument. It is a different question from
// IsKeyPointerPath: that one asks what a CARD may store (an absolute path is
// refused), this one asks what the CLI's own filesystem may resolve (an
// absolute path is fine, and is exactly the authoritative plugin's rule:
// sshrun.py:19-21, 103-104). A bare relative value is a provider key NAME that
// ssh resolves itself, so it stays out of argv and no token or key body can
// reach it, whatever the caller passed.
//
// Both questions live here so the command layer holds no second copy of
// either rule.
func KeyPointerFileRef(pointer string) bool {
	switch {
	case pointer == "":
		return false
	case strings.HasPrefix(pointer, "/"),
		strings.HasPrefix(pointer, "~/"),
		strings.HasPrefix(pointer, "./"):
		return true
	}
	return false
}

// ExpandKeyPointer expands a leading `~` or `~/` to home, the way a shell
// would have: a pointer is stored verbatim (portable) and expanded only when
// it becomes an argv element, because `exec` runs no shell and ssh would
// otherwise receive a literal `~`. Exactly `~` and `~/…` expand; `~user` and
// an embedded `~` are left alone, matching Tier-1 shell behaviour for the two
// forms the R23 shape accepts. An empty home (the platform could not name one)
// leaves the pointer unchanged: the caller's existence check then refuses it
// rather than running ssh with an unexpanded path.
func ExpandKeyPointer(pointer, home string) string {
	if home == "" {
		return pointer
	}
	if pointer == "~" {
		return home
	}
	if strings.HasPrefix(pointer, "~/") {
		return home + pointer[1:]
	}
	return pointer
}

// ObservedFields is what an adapter actually saw: only `observe` may write
// these fields, and every write must carry a truthful --how (A4/A5). ProviderID
// is the provider's incarnation id for this machine, not a reused local ID.
type ObservedFields struct {
	State        string `yaml:"state"`
	Address      string `yaml:"address"`
	Size         string `yaml:"size"`
	Specs        string `yaml:"specs"`
	RunningBuild string `yaml:"running_build"`
	ProviderID   string `yaml:"provider_id"`
}

// Change is one append-only entry in a card's change log. Verb is set or
// observe; How is required for observe and names the command or API read. At
// is a caller-supplied timestamp string: this pure model never reads a clock.
// Value is deliberately absent so a log can never become a second truth or a
// place to paste a credential (PRD §6 rule 5, A9).
type Change struct {
	Field string `yaml:"field"`
	Verb  string `yaml:"verb"`
	How   string `yaml:"how,omitempty"`
	At    string `yaml:"at,omitempty"`
}
