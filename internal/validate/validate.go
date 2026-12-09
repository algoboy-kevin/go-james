// Package validate is the pure per-file validator (ARCHITECTURE A3/A6/A7).
// It reads only the paths supplied by the caller and performs no other I/O:
// no store writes, no clock, no process execution and no package-level state.
// Every problem is collected as a model.Finding with card path, field, message
// and fix; findings are de-duplicated and sorted so output is deterministic.
//
// Ownership checks call internal/fields rather than restating the A4 table,
// and value rules are read from the embedded schemas via internal/schema, so
// neither rule can drift from the shipped source of truth.
package validate

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/algoboy-kevin/go-james/internal/fields"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/schema"
	"github.com/algoboy-kevin/go-james/internal/yamlio"

	adapterrules "github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/awscli"
)

// configName is the only file classified as a config rather than a card.
const configName = "config.yaml"

// IsConfigPath reports whether path names a store config file.
func IsConfigPath(path string) bool { return filepath.Base(path) == configName }

// File validates one path. It classifies by file name, reads the file and
// returns every finding; it never rewrites the file.
func File(path string) []model.Finding {
	data, err := os.ReadFile(path)
	if err != nil {
		return []model.Finding{{
			Code:     "unreadable_file",
			Severity: model.SeverityError,
			Card:     path,
			Message:  fmt.Sprintf("cannot read %q: %v", path, err),
			Fix:      "check the path and file permissions, then validate again",
		}}
	}
	if IsConfigPath(path) {
		return configFindings(path, data)
	}
	return cardFindings(path, data)
}

// Files validates every supplied path and returns all findings in a stable
// order. A bad path never prevents the remaining paths from being checked.
func Files(paths []string) []model.Finding {
	var out []model.Finding
	for _, path := range paths {
		out = append(out, File(path)...)
	}
	return normalise(out)
}

// HasErrors reports whether any finding refuses the document.
func HasErrors(findings []model.Finding) bool {
	for _, f := range findings {
		if f.Severity == model.SeverityError {
			return true
		}
	}
	return false
}

func cardFindings(path string, data []byte) []model.Finding {
	var out []model.Finding
	// Strict decode is the structural pass: delimiters, tabs, duplicates,
	// aliases, ambiguous scalars and unknown fields. It collects every
	// problem and leaves its target untouched if any finding is present.
	var card model.Card
	_, strict := yamlio.Decode(path, data, &card)
	for _, f := range strict {
		out = append(out, fromYAML(f))
	}

	// A lenient tree pass runs independently so field and value findings are
	// still reported when strict decoding refused the document.
	front, _, split := yamlio.Split(path, data)
	if len(split) != 0 {
		return normalise(out)
	}
	doc, ok := parseDoc(front)
	if !ok {
		return normalise(out)
	}
	out = append(out, schemaFindings(path, doc, schema.MachineFile)...)
	out = append(out, ownershipFindings(path, doc)...)
	out = append(out, idFindings(path, doc)...)
	return normalise(out)
}

func configFindings(path string, data []byte) []model.Finding {
	var out []model.Finding
	var cfg model.Config
	for _, f := range yamlio.DecodeYAML(path, data, &cfg) {
		out = append(out, fromYAML(f))
	}
	doc, ok := parseDoc(data)
	if !ok {
		return normalise(out)
	}
	out = append(out, schemaFindings(path, doc, schema.ConfigFile)...)
	out = append(out, configAccountFindings(path, cfg)...)
	return normalise(out)
}

// configAccountFindings applies the R25 rule the embedded schema cannot
// express: an adapter account is a profile/context name, never a credential
// value. An aws account must also have the shape of an AWS CLI profile name,
// because that is the only value that may become the `--profile` slot of an
// argv. Messages and fix lines are fixed text and never echo the value, so a
// config finding cannot print a secret.
func configAccountFindings(path string, cfg model.Config) []model.Finding {
	var out []model.Finding
	for i, adapter := range cfg.Adapters {
		account := strings.TrimSpace(adapter.Account)
		if account == "" {
			continue
		}
		field := fmt.Sprintf("adapters[%d].account", i)
		switch {
		case adapterrules.SecretShaped(account):
			out = append(out, model.Finding{
				Code: adapterrules.SecretValueCode, Severity: model.SeverityError, Card: path,
				Field:   field,
				Message: "an adapter account must be a profile or context name, never a credential value",
				Fix:     "replace it with the name of a profile in ~/.aws/config (or your provider's context); store no key, token or password",
			})
		case strings.EqualFold(strings.TrimSpace(adapter.Name), "aws") && !awscli.ValidProfile(account):
			out = append(out, model.Finding{
				Code: adapterrules.ProfileNameInvalidCode, Severity: model.SeverityError, Card: path,
				Field:   field,
				Message: "an aws account must be an AWS CLI profile name",
				Fix:     "use a name from ~/.aws/config: a letter or digit first, then letters, digits and _+=,.@- only",
			})
		}
	}
	return out
}

func fromYAML(f yamlio.Finding) model.Finding {
	return model.Finding{
		Code:     "invalid_yaml",
		Severity: model.SeverityError,
		Card:     f.Path,
		Field:    f.Field,
		Message:  f.Message,
		Fix:      f.Fix,
	}
}

func parseDoc(data []byte) (map[string]any, bool) {
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil || doc == nil {
		return nil, false
	}
	return doc, true
}

// schemaFindings applies the enum, pattern and required assertions of one
// embedded schema to a decoded document. propertyNames enums are ownership
// checks and are handled by ownershipFindings instead.
func schemaFindings(path string, doc map[string]any, file string) []model.Finding {
	var out []model.Finding
	rules, err := schema.Rules(file)
	if err != nil {
		return []model.Finding{{
			Code: "schema_unavailable", Severity: model.SeverityError, Card: path,
			Message: fmt.Sprintf("cannot read embedded schema %q: %v", file, err),
			Fix:     "rebuild james with the shipped schema files",
		}}
	}
	for _, r := range rules {
		if strings.Contains(r.Path, "propertyNames") {
			continue
		}
		field := docPath(r.Path)
		if r.Pattern != "" {
			re, err := regexp.Compile(r.Pattern)
			if err != nil {
				continue // the A3 pattern test rejects an uncompilable schema
			}
			for _, value := range valuesAt(doc, field) {
				s, ok := value.(string)
				if !ok || re.MatchString(s) {
					continue
				}
				out = append(out, finding(path, field, "pattern_mismatch",
					fmt.Sprintf("%q does not match the required form", s),
					fmt.Sprintf("use a value matching %s", re.String())))
			}
		}
		if len(r.Enum) != 0 {
			for _, value := range valuesAt(doc, field) {
				s, ok := value.(string)
				if !ok || contains(r.Enum, s) {
					continue
				}
				out = append(out, finding(path, field, "enum_violation",
					fmt.Sprintf("%q is not one of %s", s, strings.Join(r.Enum, ", ")),
					"use one of "+strings.Join(r.Enum, ", ")))
			}
		}
		if len(r.Required) != 0 {
			for _, m := range mapsAt(doc, field) {
				for _, name := range r.Required {
					if value, ok := m[name]; ok && value != nil {
						continue
					}
					f := name
					if field != "" {
						f = field + "." + name
					}
					out = append(out, finding(path, f, "missing_field",
						fmt.Sprintf("required field %q is missing", name),
						fmt.Sprintf("add %q to the document", name)))
				}
			}
		}
	}
	return out
}

// ownershipFindings checks the declared/observed split and the change log
// against the A4 table. Every rule comes from internal/fields.
func ownershipFindings(path string, doc map[string]any) []model.Finding {
	var out []model.Finding
	for _, derived := range fields.Names(fields.Derived) {
		if _, present := doc[derived]; present {
			out = append(out, derivedFinding(path, derived))
		}
	}
	for _, section := range []struct {
		name string
		want fields.Owner
	}{
		{"declared", fields.Declared},
		{"observed", fields.Observed},
	} {
		for _, m := range mapsAt(doc, section.name) {
			for name := range m {
				f, ok := fields.Of(name)
				if !ok {
					out = append(out, finding(path, section.name+"."+name, "unknown_field",
						fmt.Sprintf("%q is not an owned field", name),
						fmt.Sprintf("remove %q or add it to the ownership table and the schema", name)))
					continue
				}
				if f.Owner == section.want {
					continue
				}
				if f.Owner == fields.Derived {
					out = append(out, derivedFindingAt(path, section.name+"."+name, name))
					continue
				}
				owner := fields.Writer(name)
				out = append(out, finding(path, section.name+"."+name, "field_owner_violation",
					fmt.Sprintf("%q is written only by %s, not by the %s section", name, owner, section.want),
					fields.RetryCommand(owner, name)))
			}
		}
	}
	for _, item := range sequenceAt(doc, "change_log") {
		verb, _ := item["verb"].(string)
		name, _ := item["field"].(string)
		if verb == "" || name == "" {
			continue // required check already reports the missing member
		}
		// A preflight entry is the permission probe a plan committed to
		// (R41.5/S10 §4): evidence, not a field write. It names no owned
		// field, so the ownership rule does not apply; what it must carry is
		// the exact command, like an observe entry.
		if verb == model.PreflightVerb {
			how, _ := item["how"].(string)
			if strings.TrimSpace(how) == "" {
				out = append(out, finding(path, "change_log."+name+".how", "missing_how",
					"a preflight change entry needs the command that proved the permission",
					"re-plan so the probe records its least-privilege command"))
			}
			continue
		}
		// A batch write appends ONE change entry whose field lists every
		// field it wrote, comma-separated (R52/S16 §4), so the ownership
		// rule must see each written field rather than the joined string:
		// checking "storage_gb,volume_type" against the table reports a
		// field no verb owns, which made the card james had just written
		// fail its own validate.
		for _, written := range changeFields(name) {
			refused, ok := fields.CheckWrite(fields.Verb(verb), written)
			if !ok {
				continue
			}
			out = append(out, model.Finding{
				Code: refused.Code, Severity: refused.Severity, Card: path,
				Field: "change_log." + written, Message: refused.Message, Fix: refused.Fix,
			})
		}
		if verb == string(fields.Observe) {
			how, _ := item["how"].(string)
			if strings.TrimSpace(how) == "" {
				out = append(out, finding(path, "change_log."+name+".how", "missing_how",
					"an observe change entry needs a --how source",
					fields.RetryCommand(fields.Observe, name)))
			}
		}
	}
	return out
}

func idFindings(path string, doc map[string]any) []model.Finding {
	id, _ := doc["id"].(string)
	if id == "" {
		return nil // required check already reports the missing id
	}
	stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if stem == id {
		return nil
	}
	return []model.Finding{finding(path, "id", "id_filename_mismatch",
		fmt.Sprintf("id %q does not match the file name %q", id, stem),
		fmt.Sprintf("rename the file to %q or change id to %q", id, id))}
}

func derivedFinding(path, name string) model.Finding {
	return derivedFindingAt(path, name, name)
}

func derivedFindingAt(path, field, name string) model.Finding {
	refused, _ := fields.CheckWrite(fields.Set, name)
	return model.Finding{
		Code: refused.Code, Severity: refused.Severity, Card: path,
		Field: field, Message: refused.Message, Fix: refused.Fix,
	}
}

func finding(path, field, code, message, fix string) model.Finding {
	return model.Finding{
		Code: code, Severity: model.SeverityError, Card: path,
		Field: field, Message: message, Fix: fix,
	}
}

// docPath maps a schema assertion path to a dotted document path.
func docPath(schemaPath string) string {
	parts := strings.Split(schemaPath, ".")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		switch p {
		case "properties", "items", "$defs", "prefixItems":
			continue
		}
		out = append(out, p)
	}
	return strings.Join(out, ".")
}

func contains(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

// valuesAt returns every scalar reachable at a dotted path, expanding
// sequence sections so one rule covers every element of the change log.
func valuesAt(doc map[string]any, path string) []any {
	if path == "" {
		return nil
	}
	cur := []any{doc}
	for _, seg := range strings.Split(path, ".") {
		var next []any
		for _, v := range cur {
			switch n := v.(type) {
			case map[string]any:
				if value, ok := n[seg]; ok {
					next = append(next, value)
				}
			case []any:
				for _, item := range n {
					if m, ok := item.(map[string]any); ok {
						if value, ok := m[seg]; ok {
							next = append(next, value)
						}
					}
				}
			}
		}
		cur = next
	}
	return cur
}

// mapsAt returns every object reachable at a dotted path (the root for "").
func mapsAt(doc map[string]any, path string) []map[string]any {
	cur := []any{doc}
	if path != "" {
		for _, seg := range strings.Split(path, ".") {
			var next []any
			for _, v := range cur {
				switch n := v.(type) {
				case map[string]any:
					if value, ok := n[seg]; ok {
						next = append(next, value)
					}
				case []any:
					for _, item := range n {
						if m, ok := item.(map[string]any); ok {
							if value, ok := m[seg]; ok {
								next = append(next, value)
							}
						}
					}
				}
			}
			cur = next
		}
	}
	out := make([]map[string]any, 0, len(cur))
	for _, v := range cur {
		if m, ok := v.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func sequenceAt(doc map[string]any, path string) []map[string]any {
	values := valuesAt(doc, path)
	var out []map[string]any
	for _, v := range values {
		if items, ok := v.([]any); ok {
			for _, item := range items {
				if m, ok := item.(map[string]any); ok {
					out = append(out, m)
				}
			}
		}
	}
	return out
}

func normalise(in []model.Finding) []model.Finding {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[model.Finding]bool, len(in))
	out := make([]model.Finding, 0, len(in))
	for _, f := range in {
		if seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Card != b.Card {
			return a.Card < b.Card
		}
		if a.Field != b.Field {
			return a.Field < b.Field
		}
		if a.Code != b.Code {
			return a.Code < b.Code
		}
		if a.Message != b.Message {
			return a.Message < b.Message
		}
		return a.Fix < b.Fix
	})
	return out
}

// changeFields splits a change entry's field list into the names the verb
// actually wrote. A single-field entry (every verb but a batch set) returns
// itself unchanged, so the ownership check sees exactly the same string it
// always did.
func changeFields(field string) []string {
	if !strings.Contains(field, ",") {
		return []string{field}
	}
	parts := strings.Split(field, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
