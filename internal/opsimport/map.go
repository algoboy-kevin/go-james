// File map.go: the JSON parser, the machine-to-card mapping and the credential
// scrub for `james import-ops` (R24, F6, wave 15).
//
// The parser is strict about shape and silent about content: every error names
// a column, never a value, because a source value may be a credential. The
// mapping fills only fields a card already declares; anything credential-shaped
// is dropped and counted, never printed.
package opsimport

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/algoboy-kevin/go-james/internal/model"
)

// Machine is one decoded `card` row plus the latest incarnation's provider id.
// Fields the frozen store leaves NULL decode to their zero value.
type Machine struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	Purpose    string `json:"purpose"`
	Notes      string `json:"notes"`
	Keep       string `json:"keep"`
	KeyPointer string `json:"key_pointer"`
	LoginUser  string `json:"login_user"`
	SSHPort    int    `json:"ssh_port"`
	Route      string `json:"route"`
	State      string `json:"state"`
	Address    string `json:"address"`
	Size       string `json:"size_slug"`
	CPUCount   int    `json:"cpu_count"`
	RAMMB      int    `json:"ram_mb"`
	StorageGB  int    `json:"storage_gb"`
	RateSource string `json:"rate_source"`
	ProviderID string `json:"provider_id"`
}

// SchemaRow is the one row `pragma user_version` returns under `.mode json`.
type SchemaRow struct {
	UserVersion int `json:"user_version"`
}

// ParseSchema reads the version row. An empty result is not the frozen store.
func ParseSchema(data []byte) (int, error) {
	rows, err := decodeObjects(data)
	if err != nil {
		return 0, err
	}
	if len(rows) != 1 {
		return 0, refuse(CodeSourceUnreadable,
			"the source store did not answer with one schema version row",
			"pass the path of a frozen hermes-ops SQLite store")
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(rows[0], &probe); err != nil {
		return 0, refuse(CodeSourceUnreadable,
			"the source store's schema row is not a JSON object",
			"pass the path of a frozen hermes-ops SQLite store")
	}
	if _, ok := probe["user_version"]; !ok {
		return 0, refuse(CodeSourceUnreadable,
			"the source store's schema row has no user_version column",
			"pass the path of a frozen hermes-ops SQLite store")
	}
	var row SchemaRow
	if err := json.Unmarshal(rows[0], &row); err != nil {
		return 0, refuse(CodeSourceUnreadable,
			"the source store's schema version is not a number",
			"pass the path of a frozen hermes-ops SQLite store")
	}
	return row.UserVersion, nil
}

// ParseMachines decodes the machine rows. Every expected column must appear in
// a row, so a source schema drift is refused rather than silently imported as
// zero values. An empty result is zero machines, not an error.
func ParseMachines(data []byte) ([]Machine, error) {
	rows, err := decodeObjects(data)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	machines := make([]Machine, 0, len(rows))
	for i, raw := range rows {
		var probe map[string]json.RawMessage
		if err := json.Unmarshal(raw, &probe); err != nil {
			return nil, refuse(CodeSourceUnreadable,
				"a source row is not a JSON object",
				"pass the path of a frozen hermes-ops SQLite store at schema version 3")
		}
		for _, col := range Columns() {
			if _, ok := probe[col]; !ok {
				return nil, refuse(CodeSourceUnreadable,
					fmt.Sprintf("a source row is missing column %q", col),
					"pass the path of a frozen hermes-ops SQLite store at schema version 3")
			}
		}
		var machine Machine
		if err := json.Unmarshal(raw, &machine); err != nil {
			return nil, refuse(CodeSourceUnreadable,
				fmt.Sprintf("source row %d does not decode", i+1),
				"pass the path of a frozen hermes-ops SQLite store at schema version 3")
		}
		machines = append(machines, machine)
	}
	return machines, nil
}

// decodeObjects splits the `.mode json` array into one raw object per row. The
// sqlite3 shell prints nothing at all for zero rows, so empty output is zero
// objects rather than a parse failure.
func decodeObjects(data []byte) ([]json.RawMessage, error) {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return nil, nil
	}
	var rows []json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &rows); err != nil {
		return nil, refuse(CodeSourceUnreadable,
			"the source store did not answer with JSON rows",
			"pass the path of a frozen hermes-ops SQLite store")
	}
	return rows, nil
}

// Plan is one card this import would write: its identity, the card itself and
// the number of source values the scrub dropped. The counts are numbers only;
// a dropped value is never returned or printed.
type Plan struct {
	ID                 string
	Name               string
	Adapter            string
	Card               model.Card
	DroppedCredentials int
	DroppedPointers    int
}

// AdapterFor maps the ops store's card type onto the james adapter name
// (hermes-ops providers.PROVIDER_OF_TYPE). An unknown type is refused: a card
// with an adapter james cannot read is worse than no card.
func AdapterFor(cardType string) (string, error) {
	switch strings.TrimSpace(cardType) {
	case "ec2":
		return "aws", nil
	case "droplet":
		return "digitalocean", nil
	default:
		return "", refuse(CodeUnsupportedType,
			"a source machine has a card type james has no adapter for",
			"import a frozen hermes-ops store whose machines are ec2 or droplet; no card is written")
	}
}

// StateFor maps the ops store state onto the james state set (A6: draft,
// active, stopped, destroyed). An unknown state is left empty rather than
// guessed, so the card records no state instead of a wrong one.
func StateFor(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "running":
		return "active"
	case "active", "stopped", "destroyed", "draft":
		return strings.ToLower(strings.TrimSpace(state))
	case "terminated":
		return "destroyed"
	default:
		return ""
	}
}

// CredentialShaped reports whether a value must not reach a card: key
// material, an inline assignment, a provider token or an inline "user@host"
// login. The composed rule lives in internal/model so this scrubber and the
// `set`/`validate` refusal cannot drift; the wrapper keeps the name the
// importer's callers and tests already use. It is a pattern check, never a
// value.
func CredentialShaped(value string) bool {
	return model.CredentialShaped(value)
}

// scrub returns the value when it is safe to copy, or "" and dropped=true.
func scrub(value string) (string, bool) {
	v := strings.TrimSpace(value)
	if v == "" {
		return "", false
	}
	if CredentialShaped(v) {
		return "", true
	}
	return v, false
}

// CardFor maps one machine onto one card. how is the truthful import
// invocation the caller read the source with; every recorded observation
// carries it. The returned error is an Err with a stable code.
func CardFor(m Machine, how string) (Plan, error) {
	name := strings.TrimSpace(m.Name)
	if name == "" {
		return Plan{}, refuse(CodeMachineWithoutName,
			"a machine in the source store has no name, so import-ops has no card name",
			"give the machine a name in the source store; a provider-id name is not invented")
	}
	if CredentialShaped(name) {
		return Plan{}, refuse(CodeMachineNameRefused,
			"a machine name in the source store looks like a credential and is refused",
			"rename the machine in the source store; no card is written")
	}
	slug := model.Slug(name)
	if slug == "" {
		return Plan{}, refuse(CodeMachineNameRefused,
			"a machine name in the source store has no filename-safe characters",
			"rename the machine with at least one letter or digit; no card is written")
	}
	adapterName, err := AdapterFor(m.Type)
	if err != nil {
		return Plan{}, err
	}

	plan := Plan{ID: slug, Name: name, Adapter: adapterName}
	card := model.Card{
		ID:        slug,
		Name:      name,
		Adapter:   adapterName,
		ChangeLog: []model.Change{},
	}

	// Declared facts. Purpose and notes are free text, so they are the most
	// likely place for a pasted credential; each is dropped whole and counted
	// rather than partially rewritten.
	if value, dropped := scrub(m.Purpose); dropped {
		plan.DroppedCredentials++
	} else {
		card.Declared.Purpose = value
	}
	if value, dropped := scrub(m.Notes); dropped {
		plan.DroppedCredentials++
	} else {
		card.Declared.Notes = value
	}
	card.Declared.Keep = strings.EqualFold(strings.TrimSpace(m.Keep), "keep")
	if value, dropped := scrub(m.LoginUser); dropped {
		plan.DroppedCredentials++
	} else {
		card.Declared.LoginUser = value
	}
	if value, dropped := scrub(m.Route); dropped {
		plan.DroppedCredentials++
	} else {
		card.Declared.Route = value
	}
	// A key pointer is a path, never key material (R23). A home-relative
	// `~/…` pointer is storable and is copied verbatim, and so is a
	// store-relative one: the live store's own spelling survives the import
	// (JMS-64, JMS-65), and how each shape resolves at use belongs to
	// model.KeyPointerArgv at argv-build time, never to the import. A value
	// the R23 shape refuses is dropped and counted separately: it is not a
	// credential but it is not a storable pointer either.
	if value, dropped := scrub(m.KeyPointer); dropped {
		plan.DroppedCredentials++
	} else if value != "" {
		if model.IsKeyPointerPath(value) {
			card.Declared.KeyPointer = value
		} else {
			plan.DroppedPointers++
		}
	}
	if model.ValidPort(m.SSHPort) {
		card.Declared.Port = m.SSHPort
	} else {
		card.Declared.Port = 0
	}
	card.Declared.RateSource = rateSource(m.RateSource)
	// The legacy store's disk is a declared fact (R43): hermes-ops recorded the
	// provisioned size on the card, and Machine has decoded it since the import
	// shipped without anything reading it. It lands in the field james now has
	// instead of being dropped a second time. No volume type is invented — the
	// source has no such column — so an imported disk is unpriced, not gp3.
	if m.StorageGB > 0 {
		card.Declared.StorageGB = m.StorageGB
	}

	// Observed facts. Each one that is copied carries the import invocation as
	// its --how; a fact the scrub dropped is counted and omitted.
	setObserved := func(field, value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		switch field {
		case "state":
			card.Observed.State = value
		case "address":
			card.Observed.Address = value
		case "size":
			card.Observed.Size = value
		case "specs":
			card.Observed.Specs = value
		case "provider_id":
			card.Observed.ProviderID = value
		default:
			return
		}
		card.ChangeLog = append(card.ChangeLog, model.Change{
			Field: field, Verb: "observe", How: how,
		})
	}
	observe := func(field, value string) {
		if value == "" {
			return
		}
		if clean, dropped := scrub(value); dropped {
			plan.DroppedCredentials++
			return
		} else {
			setObserved(field, clean)
		}
	}

	observe("state", StateFor(m.State))
	observe("address", m.Address)
	observe("size", m.Size)
	observe("specs", specsFor(m.CPUCount, m.RAMMB))
	observe("provider_id", m.ProviderID)

	// R32.2: seed exactly one incarnation, from the latest id the read
	// returned. The frozen store lists every id a machine has been; MachinesSQL
	// collapses those rows to the highest-numbered (latest) incarnation, so one
	// entry at N=1 is the whole history james can honestly claim — the source's
	// older ids were never read and are never invented. A source with no
	// provider id seeds none. Nothing here stores a scope: E-2 holds.
	if id := card.Observed.ProviderID; id != "" {
		card.Incarnations = []model.Incarnation{{N: 1, ProviderID: id}}
	}

	plan.Card = card
	return plan, nil
}

// specsFor restates the source's CPU and memory numbers; it converts nothing
// and rounds nothing. A machine with neither value records no specs.
func specsFor(cpu, ramMB int) string {
	switch {
	case cpu > 0 && ramMB > 0:
		return fmt.Sprintf("%d vCPU / %d MiB", cpu, ramMB)
	case cpu > 0:
		return fmt.Sprintf("%d vCPU", cpu)
	case ramMB > 0:
		return fmt.Sprintf("%d MiB", ramMB)
	default:
		return ""
	}
}

// rateSource copies the source's rate source when it is one the james schema
// declares; otherwise the card is marked manual because no rate is imported.
func rateSource(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "api", "catalog":
		return strings.ToLower(strings.TrimSpace(value))
	default:
		return ManualRateSource
	}
}

// ImportedCounts is the summary the verb prints: numbers only, never values.
type ImportedCounts struct {
	Cards              int
	DroppedCredentials int
	DroppedPointers    int
}

// PlanStore maps every machine, refusing the whole import on the first machine
// that cannot become a card and on two machines that slugify to one card. It
// is pure; nothing is written.
func PlanStore(machines []Machine, how string) ([]Plan, ImportedCounts, error) {
	plans := make([]Plan, 0, len(machines))
	var counts ImportedCounts
	seen := make(map[string]struct{}, len(machines))
	for _, machine := range machines {
		plan, err := CardFor(machine, how)
		if err != nil {
			return nil, ImportedCounts{}, err
		}
		if _, clash := seen[plan.ID]; clash {
			return nil, ImportedCounts{}, refuse(CodeDuplicateCardName,
				"two machines in the source store use the same card name",
				"rename one machine in the source store; no card is written")
		}
		seen[plan.ID] = struct{}{}
		plans = append(plans, plan)
		counts.Cards++
		counts.DroppedCredentials += plan.DroppedCredentials
		counts.DroppedPointers += plan.DroppedPointers
	}
	return plans, counts, nil
}
