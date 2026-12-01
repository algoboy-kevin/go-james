// Package schema embeds the shipped JSON Schemas for james documents
// (ARCHITECTURE A3). Each schema is one Draft 2020-12 file embedded byte-for-
// byte with go:embed; a later `james init` writes those bytes unchanged, so
// this package never transforms them.
//
// The package is pure: bytes in, rules out. No file, network, clock or stdout
// I/O and no package-level mutable state. Rules exposes the four assertions
// the A3 drift test checks (required, enum, pattern, additionalProperties) so
// the schema and the Go tables cannot silently disagree. Field ownership is
// NOT restated here: internal/fields owns that table.
package schema

import (
	"embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Dialect is the JSON Schema dialect every embedded file must declare.
const Dialect = "https://json-schema.org/draft/2020-12/schema"

// MachineFile and ConfigFile are the embedded file names. Callers use these
// rather than spelling a path, so an embedded file cannot be addressed by a
// caller-supplied (and possibly traversal-bearing) name.
const (
	MachineFile = "machine.schema.json"
	ConfigFile  = "config.schema.json"
)

// Canonical value rules. These are the Go side of the A3 drift check: the
// embedded JSON must carry exactly these strings at the paths named in
// schema_test.go. Patterns are deliberately RE2/ECMA-262 compatible (no
// non-capturing groups) so one text is valid in both regexp dialects.
const (
	// IDPattern is the immutable machine-card id form. The D8 scheme is open;
	// this is the D1 design choice used by the shipped card schema.
	IDPattern = `^[a-z0-9]+(-[a-z0-9]+)*$`
	// AdapterPattern is the adapter name form.
	AdapterPattern = `^[a-z][a-z0-9_-]*$`
	// DurationPattern accepts a Go duration string such as 24h or 1h30m.
	DurationPattern = `^[0-9]+(\.[0-9]+)?(ns|us|ms|s|m|h)([0-9]+(\.[0-9]+)?(ns|us|ms|s|m|h))*$`
)

// RateSources is the named-source enum from internal/model/card.go (the
// rate_source comment) and the A4 field meaning. It is not an ownership table.
var RateSources = []string{"api", "catalog", "manual"}

//go:embed *.schema.json
var embedded embed.FS

// Names returns the embedded schema file names in deterministic order.
func Names() []string {
	entries, err := embedded.ReadDir(".")
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".schema.json") {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// Bytes returns a fresh copy of one embedded schema's unchanged bytes.
func Bytes(name string) ([]byte, error) {
	if !known(name) {
		return nil, fmt.Errorf("schema %q is not embedded", name)
	}
	b, err := embedded.ReadFile(name)
	if err != nil {
		return nil, fmt.Errorf("read embedded schema %q: %w", name, err)
	}
	return append([]byte(nil), b...), nil
}

// DialectOf returns the $schema declaration of one embedded schema.
func DialectOf(name string) (string, error) {
	doc, err := document(name)
	if err != nil {
		return "", err
	}
	s, _ := doc["$schema"].(string)
	return s, nil
}

// Rule is one object's drift-checked assertions. Path is a dotted location in
// the JSON document (for example "properties.declared.propertyNames"). A nil
// slice or empty string means the assertion is absent; AdditionalProperties
// is nil when absent, so an explicit false is distinguishable from no rule.
type Rule struct {
	Path                 string
	Required             []string
	Enum                 []string
	Pattern              string
	AdditionalProperties *bool
}

// Rules returns every assertion-bearing object in one embedded schema, in
// deterministic depth-first order with sorted object keys.
func Rules(name string) ([]Rule, error) {
	doc, err := document(name)
	if err != nil {
		return nil, err
	}
	var out []Rule
	walkRules(doc, "", &out)
	return out, nil
}

// RuleFor returns the assertions at an exact dotted schema path.
func RuleFor(name, path string) (Rule, bool) {
	rules, err := Rules(name)
	if err != nil {
		return Rule{}, false
	}
	for _, r := range rules {
		if r.Path == path {
			return r, true
		}
	}
	return Rule{}, false
}

func known(name string) bool {
	for _, n := range Names() {
		if n == name {
			return true
		}
	}
	return false
}

func document(name string) (map[string]any, error) {
	b, err := Bytes(name)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("decode embedded schema %q: %w", name, err)
	}
	return doc, nil
}

func walkRules(v any, path string, out *[]Rule) {
	switch node := v.(type) {
	case map[string]any:
		r := Rule{Path: path}
		has := false
		if raw, ok := node["required"]; ok {
			r.Required = stringSlice(raw)
			has = true
		}
		if raw, ok := node["enum"]; ok {
			r.Enum = stringSlice(raw)
			has = true
		}
		if raw, ok := node["pattern"].(string); ok {
			r.Pattern = raw
			has = true
		}
		if raw, ok := node["additionalProperties"].(bool); ok {
			b := raw
			r.AdditionalProperties = &b
			has = true
		}
		if has {
			*out = append(*out, r)
		}
		keys := make([]string, 0, len(node))
		for k := range node {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			child := path
			if child != "" {
				child += "."
			}
			walkRules(node[k], child+k, out)
		}
	case []any:
		for i, child := range node {
			walkRules(child, fmt.Sprintf("%s[%d]", path, i), out)
		}
	}
}

func stringSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		s, ok := item.(string)
		if !ok {
			return nil
		}
		out = append(out, s)
	}
	return out
}
