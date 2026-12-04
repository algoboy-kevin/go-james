package model

import (
	"path/filepath"
	"strings"
)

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
	ID           string         `yaml:"id"`
	Name         string         `yaml:"name"`
	Adapter      string         `yaml:"adapter"`
	Declared     DeclaredFields `yaml:"declared"`
	Observed     ObservedFields `yaml:"observed"`
	Watch        *WatchConfig   // YAML "watch"; untagged in Go so the A4 ownership reflection test sees no unowned stored field
	Scope        *Scope         // YAML "scope"; untagged for the same reason as Watch
	Incarnations []Incarnation  // YAML "incarnations"; untagged for the same reason as Watch
	ChangeLog    []Change       `yaml:"change_log"`
}

// Scope is where a card's machine lives: the account (provider profile or
// named credential profile) and the region the card was created in. It is
// written once by the creating verb and never rewritten (v1.3.0 W-1,
// JMS-77); the immutability rule belongs to `set`, not to this pure type.
// A nil scope means the card predates v1.3.0 and cannot say where it lives:
// that absence is UNKNOWN, never a guessed default, and a billed verb refuses
// it at action time (JMS-79) rather than picking the adapter default.
//
// The Card member that holds it is untagged for the same reason Watch is: it
// is a stored section, not a writable field in the A4 ownership table, so the
// schema/fields reflection checks must not see it as an unowned stored field.
// The nested member tags pin the A4 snake_case spelling (provider_id, not the
// lower-cased Go name providerid); they are invisible to those checks because
// both stop at an untagged Card member.
type Scope struct {
	Account string `yaml:"account"`
	Region  string `yaml:"region"`
}

// Incarnation is one provider instance a card has been. N is the 1-based
// sequence number the writer assigns; ProviderID is the provider's id for
// that instance, the same value Observed.ProviderID carries while it is the
// current one. The list is append-only: a stopped-then-restarted card keeps
// the ids of the instances that are gone, and the highest N is the current
// incarnation. Only a successful billed apply that yields a new provider id
// appends an entry; this card defines the storage, not the writer (JMS-78).
type Incarnation struct {
	N          int    `yaml:"n"`
	ProviderID string `yaml:"provider_id"`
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

// MarshalYAML renders one card with the shipped A4 spellings and omits the
// unset optional sections: a nil watch block, and a scope or incarnation list
// that carries no information. It is a value method, so no caller can mutate
// the card.
//
// The two omission rules are deliberately stricter than `omitempty` alone:
// `scope:` is rendered only when the pointer is non-nil AND both members are
// non-empty, so a half-written scope never reaches a card (it would claim a
// location the card cannot support); `incarnations:` is rendered only when the
// list is non-empty. A v1.2.1 card carries neither member and therefore
// renders byte-identically to the pre-v1.3.0 writer.
func (c Card) MarshalYAML() (any, error) {
	var scope *Scope
	if c.Scope != nil && c.Scope.Account != "" && c.Scope.Region != "" {
		scope = c.Scope
	}
	type cardYAML struct {
		ID           string         `yaml:"id"`
		Name         string         `yaml:"name"`
		Adapter      string         `yaml:"adapter"`
		Declared     DeclaredFields `yaml:"declared"`
		Observed     ObservedFields `yaml:"observed"`
		Watch        *WatchConfig   `yaml:"watch,omitempty"`
		Scope        *Scope         `yaml:"scope,omitempty"`
		Incarnations []Incarnation  `yaml:"incarnations,omitempty"`
		ChangeLog    []Change       `yaml:"change_log"`
	}
	return cardYAML{
		ID: c.ID, Name: c.Name, Adapter: c.Adapter,
		Declared: c.Declared, Observed: c.Observed,
		Watch: c.Watch, Scope: scope, Incarnations: c.Incarnations,
		ChangeLog: c.ChangeLog,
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
// relative path or a home-relative `~/…` path, never key contents (PRD §6
// rule 5, R23). It is the ONE pointer rule: whatever it accepts becomes an
// `-i` argument with the resolved path (KeyPointerArgv), so the validator and
// the consumer cannot disagree about what a valid value means (JMS-65).
//
// An absolute path is refused because a card must not encode one machine's
// layout: the card is portable, the machine is not. A `~/…` pointer stays in
// the card verbatim and is expanded only when it becomes an argument; a
// relative pointer likewise stays verbatim and resolves under the store root
// at use. `~user` is refused: it names another account's home, which is not
// portable either.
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

// KeyPointerShape is one shape IsKeyPointerPath accepts: a sample value a card
// may store verbatim, plus the argv element that value must become. Tests
// iterate this table on both sides of the rule, so a shape the validator
// accepts cannot silently lose its `-i` (JMS-65).
type KeyPointerShape struct {
	// Name labels the shape in test output.
	Name string
	// Pointer is the value exactly as a card stores it.
	Pointer string
	// Argv is the `-i` element the pointer must become under home.
	Argv func(home string) string
}

// KeyPointerShapes returns one sample of every pointer shape the R23 rule
// accepts. It is the table `ssh` and `tunnel` are proven against; it is a
// sample set, not the grammar (IsKeyPointerPath is the grammar), and the two
// must be kept in step: a new accepted shape belongs here and in the argv
// proof.
func KeyPointerShapes() []KeyPointerShape {
	return []KeyPointerShape{
		{
			Name:    "store-relative",
			Pointer: "keys/web-1.pem",
			Argv: func(home string) string {
				return filepath.Join(home, StoreDirName, "keys", "web-1.pem")
			},
		},
		{
			Name:    "dot-relative",
			Pointer: "./keys/web-1.pem",
			Argv: func(home string) string {
				return filepath.Join(home, StoreDirName, "keys", "web-1.pem")
			},
		},
		{
			Name:    "home-relative",
			Pointer: "~/.ssh/web-1.pem",
			Argv: func(home string) string {
				return filepath.Join(home, ".ssh", "web-1.pem")
			},
		},
	}
}

// StoreDirName is the store directory under the owner's home (PRD §6, "the
// fixed ~/.james store"). A relative key pointer resolves here, never against
// the process working directory.
const StoreDirName = ".james"

// KeyPointerArgv returns the exact `-i` element a stored pointer becomes, or
// "" when the value is not a pointer a card may store. It is the one rule both
// predicates used to split: whatever IsKeyPointerPath accepts becomes a file
// reference, and whatever it refuses never reaches argv.
//
// Resolution happens here, at argv-build time. A `~/…` pointer expands to home
// the way a shell would (exec runs no shell, so ssh would otherwise receive a
// literal `~`); a relative pointer resolves under the store root
// (home/.james), not the process working directory, so one card names the same
// file wherever `james` is run. A `./`-prefixed pointer is relative too and
// follows the same rule. Nothing is stored expanded: the card keeps its
// portable spelling. An unknown home (the platform could not name one) returns
// "": the caller's existence check then refuses the pointer instead of
// resolving it against whatever directory the process happens to be in.
func KeyPointerArgv(pointer, home string) string {
	if home == "" || !IsKeyPointerPath(pointer) {
		return ""
	}
	if strings.HasPrefix(pointer, "~/") {
		return filepath.Join(home, pointer[2:])
	}
	return filepath.Join(home, StoreDirName, pointer)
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
