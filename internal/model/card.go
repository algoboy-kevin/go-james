package model

import (
	"path/filepath"
	"regexp"
	"strconv"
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
	// Permissions is the preflight stamp (R41/S10): "unverified" when a
	// --best-effort plan was applied, empty when every required permission was
	// probed and allowed. It is declared intent recorded by the apply step,
	// not a writable field, so it stays out of the A4 ownership table and is
	// untagged for the same reason as Watch/Scope. The spellings of its values
	// live in internal/gates (PermissionsVerified/PermissionsUnverified) so
	// the gate and the card cannot disagree.
	Permissions string
	ChangeLog   []Change `yaml:"change_log"`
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
		// Permissions is omitted when no preflight stamp was recorded, so a
		// card that never ran a --best-effort apply renders byte-identically
		// to the v1.5.0 writer (R41/S10).
		Permissions string   `yaml:"permissions,omitempty"`
		ChangeLog   []Change `yaml:"change_log"`
	}
	return cardYAML{
		ID: c.ID, Name: c.Name, Adapter: c.Adapter,
		Declared: c.Declared, Observed: c.Observed,
		Watch: c.Watch, Scope: scope, Incarnations: c.Incarnations,
		Permissions: c.Permissions,
		ChangeLog:   c.ChangeLog,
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
	// DesiredBuilds is the per-workload expectation (R38/S9): workload name to
	// the version it should run. A map because expectations are a set with no
	// order; YAML renders its keys sorted, so the file is deterministic. It
	// cannot be set alongside the scalar DesiredBuild (BuildConflicts).
	DesiredBuilds map[string]string `yaml:"desired_builds,omitempty"`
	// StorageGB is the declared disk size in GB (R43/F16). Zero means the card
	// declares no disk: absence stays absent and renders "unknown", never "0 GB".
	// It carries omitempty so a card that declares no disk renders the exact
	// v1.4.0 byte sequence.
	StorageGB int `yaml:"storage_gb,omitempty"`
	// VolumeType is the declared volume type as the provider spells it (gp3,
	// gp2, io1, st1, ...). Empty means undeclared, and an undeclared type is
	// never assumed: a disk with no type is unpriced, not priced as gp3.
	VolumeType string `yaml:"volume_type,omitempty"`
	// ProviderKey is the provider-side identity of the key pair the launch
	// attaches (an EC2 key pair name today). It is deliberately separate from
	// KeyPointer, which names a LOCAL file: a file stem is never a provider key
	// name, so a missing provider_key is refused rather than derived (R59/S20
	// §3). Empty means undeclared, and each adapter maps the field to its own
	// vocabulary (a key name, a fingerprint, ...), which is why the card field
	// names no provider. It carries omitempty so a card that declares none
	// renders byte-identically to a v1.7.0 card.
	ProviderKey string `yaml:"provider_key,omitempty"`
	// NetworkGroup is the provider-side network group the instance joins (an
	// EC2 security group id today). Empty means undeclared: the printed command
	// omits it and says which default the provider will apply (R59.4) instead
	// of choosing a group james invented.
	NetworkGroup string `yaml:"network_group,omitempty"`
	// NetworkSubnet is the provider-side subnet the instance launches into. It
	// is adapter-neutral for the same reason as NetworkGroup, and its absence
	// is a stated provider default, never a picked subnet.
	NetworkSubnet string `yaml:"network_subnet,omitempty"`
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
	// StorageRangeCode refuses a declared disk size that is not a positive
	// number of GB (R43). It is a stable code so `set` and any later validator
	// agree on the name; zero is the absence of a declaration, not a size.
	StorageRangeCode = "storage_out_of_range"
)

// ValidStorageGB reports whether n may be stored in storage_gb: a positive
// whole number of GB. Zero clears the declaration (the member is omitted), and
// a negative size is refused rather than stored and rendered as unknown: a
// card must not claim a disk it cannot describe.
func ValidStorageGB(n int) bool { return n > 0 }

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
//
// Workloads is the per-workload form of RunningBuild (R38/S9): one version per
// process or service the machine runs, keyed by name. It is a list, not a map,
// so the order entries were observed in survives a write; the writer replaces
// an entry in place and never reorders. The two members cannot both be set
// (BuildConflicts), so a card never carries two answers to "which build runs".
type ObservedFields struct {
	State        string     `yaml:"state"`
	Address      string     `yaml:"address"`
	Size         string     `yaml:"size"`
	Specs        string     `yaml:"specs"`
	RunningBuild string     `yaml:"running_build"`
	Workloads    []Workload `yaml:"workloads,omitempty"`
	ProviderID   string     `yaml:"provider_id"`
}

// Workload is one process or service a card's machine runs, with the version
// that was seen. Name is the key: the same vocabulary watch.services uses, so
// liveness and versions refer to the same words (R38/S9 §3). Version holds a
// git tag for a first-party engine and a semver for a third-party service;
// the model never parses it.
type Workload struct {
	Name    string `yaml:"name"`
	Version string `yaml:"version"`
}

// Stable codes for the R38 workload rules. They are spelled once here so the
// writers, `validate` and `check` cannot disagree about what a refusal is
// called (the same pattern as DerivedTypedCode above).
const (
	// WorkloadsConflictCode refuses a card that carries both the scalar build
	// and the per-workload collection: two answers to one question cannot be
	// checked, so the write is refused instead of reconciled.
	WorkloadsConflictCode = "workloads_conflict"
	// WorkloadNameCode refuses a workload name outside the S9 §3 shape.
	WorkloadNameCode = "workload_name_invalid"
	// WorkloadDuplicateCode refuses two entries with one name.
	WorkloadDuplicateCode = "workload_name_duplicate"
	// WorkloadAbsentCode reports a declared workload that was never observed:
	// not seen and at-the-desired-version must never collapse.
	WorkloadAbsentCode = "workload_absent"
)

// workloadNamePattern is the S9 §3 key shape: a process or service name, the
// vocabulary watch.services already uses. Upper case is refused so one
// workload cannot be named two ways.
var workloadNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// OptionalStoredFields are the stored members a card may omit. Every other
// member of the ownership table is required by the embedded A3 schema, which is
// what makes a card fully spelled out; these four carry `omitempty` so a card
// that never observed (and never expected) a workload, or never declared a
// disk, renders byte-identically to a v1.4.0 card. The schema drift test
// subtracts this list from the required set and asserts every name here is
// owned by the table, so "optional" can never hide an unowned field.
func OptionalStoredFields() []string {
	return []string{"desired_builds", "workloads", "storage_gb", "volume_type",
		"provider_key", "network_group", "network_subnet"}
}

// DiskLabel renders a declared disk for a reader: "10 GB gp3", "10 GB" when the
// volume type is undeclared, and "" when no size is declared. It is the ONE
// disk-display rule (R43/F16), so a card cannot render one size on `show` and
// another in a composed specs line. A size that is absent or not positive is
// NOT a disk: it renders nothing, never "0 GB", and the caller prints its own
// unknown marker. The volume type is never assumed, so a disk declared without
// one keeps the size and claims no type.
func DiskLabel(storageGB int, volumeType string) string {
	if storageGB <= 0 {
		return ""
	}
	label := strconv.Itoa(storageGB) + " GB"
	if volumeType = strings.TrimSpace(volumeType); volumeType != "" {
		label += " " + volumeType
	}
	return label
}

// ValidWorkloadName reports whether name may key a workload entry.
func ValidWorkloadName(name string) bool { return workloadNamePattern.MatchString(name) }

// WorkloadIndex returns the position of name in the card's workload list.
// The list is the source of truth for order; a caller replaces in place.
func WorkloadIndex(card *Card, name string) (int, bool) {
	if card == nil {
		return 0, false
	}
	for i, workload := range card.Observed.Workloads {
		if workload.Name == name {
			return i, true
		}
	}
	return 0, false
}

// BuildConflicts returns every scalar/collection pair that must not both carry
// a value, in declaration order: running_build with workloads, desired_build
// with desired_builds. The two halves of one question cannot both be answered.
func BuildConflicts(card *Card) [][2]string {
	if card == nil {
		return nil
	}
	var out [][2]string
	if card.Observed.RunningBuild != "" && len(card.Observed.Workloads) != 0 {
		out = append(out, [2]string{"running_build", "workloads"})
	}
	if card.Declared.DesiredBuild != "" && len(card.Declared.DesiredBuilds) != 0 {
		out = append(out, [2]string{"desired_build", "desired_builds"})
	}
	return out
}

// WorkloadsConflictFinding refuses a resolved conflict. It names both members
// and never echoes a value.
func WorkloadsConflictFinding(path, scalar, collection string) Finding {
	return Finding{
		Code:     WorkloadsConflictCode,
		Severity: SeverityError,
		Card:     path,
		Field:    collection,
		Message:  scalar + " and " + collection + " cannot both be set: one card carries one answer per build question",
		Fix:      "clear \"" + scalar + "\" or remove " + collection + " from the card; per-workload truth belongs in " + collection,
	}
}

// WorkloadNameFinding refuses a name outside the S9 §3 shape.
func WorkloadNameFinding(path, field, name string) Finding {
	return Finding{
		Code:     WorkloadNameCode,
		Severity: SeverityError,
		Card:     path,
		Field:    field,
		Message:  "workload name " + strconv.Quote(name) + " is not a process or service name",
		Fix:      "use lower-case letters, digits, '-' or '_', starting with a letter or digit (for example gms, gmd, grafana)",
	}
}

// WorkloadDuplicateFinding refuses two entries with one name. A duplicate is a
// card that cannot say which version is true.
func WorkloadDuplicateFinding(path, name string) Finding {
	return Finding{
		Code:     WorkloadDuplicateCode,
		Severity: SeverityError,
		Card:     path,
		Field:    "workloads",
		Message:  "workload " + strconv.Quote(name) + " appears more than once",
		Fix:      "keep one entry per workload name",
	}
}

// Change is one append-only entry in a card's change log. Verb is set,
// observe or preflight; How is required for observe and names the command or
// API read. At is a caller-supplied timestamp string: this pure model never
// reads a clock. Value is deliberately absent so a log can never become a
// second truth or a place to paste a credential (PRD §6 rule 5, A9).
//
// A preflight entry records the permission probe a plan committed to (R41.5,
// S10 §4): Field is "permissions", How is the exact least-privilege command,
// and At is the plan's stamp, so the entry's lifetime is the plan's
// expires_at. It is evidence, not a field write, so validate treats it as an
// observation rather than a set/observe conflict.
type Change struct {
	Field string `yaml:"field"`
	Verb  string `yaml:"verb"`
	How   string `yaml:"how,omitempty"`
	At    string `yaml:"at,omitempty"`
}

// PreflightVerb is the change_log verb of a permission probe (R41.5). It is
// spelled once here so the plan gate, the schema enum and validate agree.
const PreflightVerb = "preflight"

// StateDraft is the read-time state of a card that has no bound instance
// (R51/S15). It is DERIVED from observed.provider_id and never stored: a
// stored flag could disagree with the observation it describes, so the state
// enum gains the word while no writer may persist it.
const StateDraft = "draft"

// IsDraft reports whether the card has no bound provider instance. The
// predicate is observed.provider_id alone (S15 §1): a card from `new`, a card
// whose `observe` wrote only declared facts, and a card whose instance was
// never recorded are all drafts; a card bound by `adopt` or by
// `observe provider_id=...` is never a draft, even when its observed state is
// still empty.
func IsDraft(card Card) bool {
	return strings.TrimSpace(card.Observed.ProviderID) == ""
}

// DisplayState is the state a read verb renders: StateDraft while the card is
// unbound, and the observed state once an instance is bound. It never writes
// the value back, so `list`, `show` and `status` project the same answer from
// the same two stored facts and no cached state can go stale.
func DisplayState(card Card) string {
	if IsDraft(card) {
		return StateDraft
	}
	return card.Observed.State
}

// MissingLaunchInputs returns, in the order the launch command consumes them,
// the inputs this draft still lacks (R51.2/S15 §3). Only inputs a card can
// actually carry are named: `size` (observed.size, filled by a catalog spec),
// `key_pointer` (the key pair a launch attaches), `region image` (the image is
// resolved for the card's creation region, so an absent region is the absent
// input), and `storage_gb` when the operator wants a priced disk — a declared
// volume_type with no size is a half-declared disk, never a default one. A
// card that carries every input returns an empty slice, not a placeholder.
func MissingLaunchInputs(card Card) []string {
	var out []string
	if strings.TrimSpace(card.Observed.Size) == "" {
		out = append(out, "size")
	}
	if strings.TrimSpace(card.Declared.KeyPointer) == "" {
		out = append(out, "key_pointer")
	}
	if card.Scope == nil || strings.TrimSpace(card.Scope.Region) == "" {
		out = append(out, "region image")
	}
	if strings.TrimSpace(card.Declared.VolumeType) != "" && card.Declared.StorageGB <= 0 {
		out = append(out, "storage_gb")
	}
	return out
}
