// Package model holds the pure Go types for james documents (ARCHITECTURE A1).
// This file is the config model only: no I/O, no clock, no package-level state.
package model

import "strings"

// Config is the decoded shape of ~/.james/config.yaml (PRD §6, §14). Fields
// are deliberately named from the PRD/README vocabulary; the exact spellings
// of card fields remain open under D1 and are not decided here.
//
// The strict decoder in internal/yamlio uses the yaml tags below as its
// allow-list, so a new field must be added here and to the schema/template
// together (A3/A4). No derived value is stored: cost/day, stale and mismatch
// are computed at read time (PRD §6 rule 2).
type Config struct {
	// SchemaVersion is an integer; an unsupported store is refused (A14).
	SchemaVersion int `yaml:"schema_version"`

	// Adapters lists the configured providers and their named credentials.
	// Account holds a profile/context name, never a credential value (A8/A9).
	Adapters []AdapterConfig `yaml:"adapters"`

	// Defaults supplies the read-model defaults used when a verb's flag is
	// absent. MaxAge is a duration string (for example "24h"); it is parsed
	// and compared by the command layer, never by this pure model.
	Defaults ConfigDefaults `yaml:"defaults"`
}

// AdapterConfig is one provider entry in Config.Adapters.
type AdapterConfig struct {
	Name    string   `yaml:"name"`
	Account string   `yaml:"account"`
	Regions []string `yaml:"regions"`
}

// DefaultAdapterAccount is the account a verb uses when neither --account nor
// the store config names one for the adapter. "default" is the AWS CLI profile
// every pre-JMS-68 build used, so an unconfigured store keeps its behaviour.
const DefaultAdapterAccount = "default"

// AdapterAccount returns the account configured for the adapter called name,
// or DefaultAdapterAccount when the store configures none. The lookup is by
// provider name and case-insensitive; an empty account entry is "not
// configured" rather than a profile named "". The value is a profile or
// context name, never a credential value.
func (c Config) AdapterAccount(name string) string {
	want := strings.ToLower(strings.TrimSpace(name))
	for _, adapter := range c.Adapters {
		if strings.ToLower(strings.TrimSpace(adapter.Name)) != want {
			continue
		}
		if account := strings.TrimSpace(adapter.Account); account != "" {
			return account
		}
	}
	return DefaultAdapterAccount
}

// ConfigDefaults are the values a command uses before any flag override.
// CostSource is a named source (api, catalog or manual), not a rate (A5/A6).
type ConfigDefaults struct {
	Adapter    string `yaml:"adapter"`
	MaxAge     string `yaml:"max_age"`
	CostSource string `yaml:"cost_source"`
}
