package model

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
	ChangeLog []Change       `yaml:"change_log"`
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
