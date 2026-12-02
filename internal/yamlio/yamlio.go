// Package yamlio is the pure front-matter splitter and strict YAML decoder
// (ARCHITECTURE A3). It does no file, network or clock I/O and keeps no
// package-level mutable state. Every check contributes a Finding; the first
// problem never hides the rest.
package yamlio

import (
	"bytes"
	"fmt"
	"io"
	"reflect"
	"strings"

	"go.yaml.in/yaml/v3"
)

const delimiter = "---"

// Finding is one strict-decode problem. Path is the caller-supplied document
// path; Field is a dotted YAML path; Message and Fix are user-facing text.
type Finding struct {
	Path    string
	Field   string
	Message string
	Fix     string
}

func finding(path, field, message, fix string) Finding {
	return Finding{Path: path, Field: field, Message: message, Fix: fix}
}

// nextLine returns one line without its terminating '\n' and the remainder.
// A trailing '\r' is kept so CRLF delimiters can be recognised without
// normalising (or otherwise touching) the document bytes.
func nextLine(data []byte) (line, rest []byte, ok bool) {
	if len(data) == 0 {
		return nil, nil, false
	}
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		return data[:i], data[i+1:], true
	}
	return data, nil, true
}

func isDelimiter(line []byte) bool {
	return string(line) == delimiter || string(line) == delimiter+"\r"
}

// Split separates '---'-delimited front matter from the document body. The
// opening delimiter must be the first line; the first later exact '---' line
// closes the front matter. Front matter and body are subslices of data: the
// body is preserved byte-for-byte, including later '---' lines, CRLFs and a
// missing final newline. Problems are returned as findings, not errors.
func Split(path string, data []byte) (front, body []byte, findings []Finding) {
	line, rest, ok := nextLine(data)
	if !ok || !isDelimiter(line) {
		return nil, data, []Finding{finding(path, "", "missing opening '---' front-matter delimiter",
			"begin the file with a line containing exactly ---")}
	}
	start := len(data) - len(rest)
	for len(rest) > 0 {
		line, after, _ := nextLine(rest)
		if isDelimiter(line) {
			return data[start : len(data)-len(rest)], after, nil
		}
		rest = after
	}
	return data[start:], nil, []Finding{finding(path, "", "missing closing '---' front-matter delimiter",
		"add a line containing exactly --- after the front matter")}
}

// Decode splits a document, strictly decodes its front matter into out and
// returns the byte-for-byte body plus every finding. If any finding is
// present, out is left untouched: a partly decoded document is never handed
// to a caller. out must be a non-nil pointer to a struct.
func Decode(path string, data []byte, out any) ([]byte, []Finding) {
	front, body, findings := Split(path, data)
	if len(findings) != 0 {
		return body, findings
	}
	return body, DecodeYAML(path, front, out)
}

// DecodeYAML strictly decodes one YAML document without front matter, for
// files such as ~/.james/config.yaml. It applies the same checks as Decode.
func DecodeYAML(path string, data []byte, out any) []Finding {
	findings := tabFindings(path, data)

	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		return append(findings, finding(path, "", fmt.Sprintf("invalid YAML: %v", err),
			"fix the YAML syntax before validating the document"))
	}
	var extra yaml.Node
	switch err := dec.Decode(&extra); {
	case err == nil:
		findings = append(findings, finding(path, "", "front matter contains more than one YAML document",
			"keep exactly one YAML document in the front matter"))
	case err != io.EOF:
		findings = append(findings, finding(path, "", fmt.Sprintf("invalid trailing YAML: %v", err),
			"remove the trailing YAML content"))
	}

	root := &doc
	if root.Kind == yaml.DocumentNode {
		if len(root.Content) == 0 {
			return append(findings, finding(path, "", "empty YAML document", "write a mapping of key: value pairs"))
		}
		root = root.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		findings = append(findings, finding(path, "", fmt.Sprintf("front matter root is %s, want a mapping", kindName(root.Kind)),
			"write front matter as key: value lines"))
	}

	findings = append(findings, structuralFindings(path, root)...)

	t := reflect.TypeOf(out)
	if t == nil || t.Kind() != reflect.Pointer || t.Elem().Kind() != reflect.Struct ||
		reflect.ValueOf(out).IsNil() {
		findings = append(findings, finding(path, "", "decode target must be a non-nil pointer to a struct",
			"pass &value, where value is a model struct"))
		return findings
	}
	findings = append(findings, fieldFindings(path, root, t.Elem(), "")...)

	if len(findings) != 0 {
		return findings
	}
	strict := yaml.NewDecoder(bytes.NewReader(data))
	strict.KnownFields(true)
	if err := strict.Decode(out); err != nil {
		findings = append(findings, finding(path, "", fmt.Sprintf("strict decode failed: %v", err),
			"use documented fields with plain YAML values"))
	}
	return findings
}

func kindName(k yaml.Kind) string {
	switch k {
	case yaml.DocumentNode:
		return "a document"
	case yaml.SequenceNode:
		return "a sequence"
	case yaml.ScalarNode:
		return "a scalar"
	case yaml.AliasNode:
		return "an alias"
	case yaml.MappingNode:
		return "a mapping"
	default:
		return "an unsupported node"
	}
}

func tabFindings(path string, data []byte) []Finding {
	var out []Finding
	line := 1
	for i, b := range data {
		switch b {
		case '\n':
			line++
		case '\t':
			out = append(out, finding(path, "", fmt.Sprintf("tab character at line %d (byte %d)", line, i),
				"remove the tab and use spaces instead"))
		}
	}
	return out
}

// structuralFindings rejects anchors, aliases, duplicate keys and non-scalar
// keys everywhere in the tree, independent of the target type.
func structuralFindings(path string, root *yaml.Node) []Finding {
	var out []Finding
	var walk func(n *yaml.Node, field string)
	walk = func(n *yaml.Node, field string) {
		if n == nil {
			return
		}
		if n.Anchor != "" {
			out = append(out, finding(path, field, fmt.Sprintf("anchor %q is not allowed", n.Anchor),
				"remove the anchor and write the value literally"))
		}
		if n.Kind == yaml.AliasNode {
			out = append(out, finding(path, field, fmt.Sprintf("alias %q is not allowed", n.Value),
				"replace the alias with its literal value"))
		}
		if n.Kind == yaml.MappingNode {
			seen := make(map[string]bool)
			for i := 0; i+1 < len(n.Content); i += 2 {
				key, value := n.Content[i], n.Content[i+1]
				keyField := field
				if key.Kind != yaml.ScalarNode {
					out = append(out, finding(path, field, "mapping key is not a scalar",
						"use a simple string as the key"))
				} else {
					keyField = joinField(field, key.Value)
					if seen[key.Value] {
						out = append(out, finding(path, keyField, fmt.Sprintf("duplicate key %q", key.Value),
							fmt.Sprintf("keep one definition of %q", key.Value)))
					} else {
						seen[key.Value] = true
					}
				}
				walk(key, keyField)
				walk(value, keyField)
			}
			return
		}
		for _, child := range n.Content {
			walk(child, field)
		}
	}
	walk(root, "")
	return out
}

func joinField(parent, child string) string {
	if parent == "" {
		return child
	}
	return parent + "." + child
}

// structFields maps the yaml names of t's fields to their types and reports
// whether an inline field is present. Keys accepted by an inline field cannot
// be name-checked here; the structural checks still apply to their values.
// The map is local to each call: this package holds no mutable state.
func structFields(t reflect.Type) (map[string]reflect.Type, bool) {
	fields := make(map[string]reflect.Type)
	hasInline := false
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		tag := strings.Split(field.Tag.Get("yaml"), ",")
		name := tag[0]
		if name == "-" {
			continue
		}
		if name == "" {
			name = strings.ToLower(field.Name)
		}
		inline := false
		for _, option := range tag[1:] {
			if option == "inline" {
				inline = true
			}
		}
		if inline {
			hasInline = true
			continue
		}
		fields[name] = field.Type
	}
	return fields, hasInline
}

// fieldFindings checks unknown fields and ambiguous plain scalars against
// the target type, recursing through structs, pointers, maps and slices.
func fieldFindings(path string, n *yaml.Node, t reflect.Type, field string) []Finding {
	if n == nil || t == nil {
		return nil
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	var out []Finding
	switch n.Kind {
	case yaml.MappingNode:
		switch {
		case t.Kind() == reflect.Interface:
			return nil
		case t.Kind() == reflect.Map:
			elem := t.Elem()
			for i := 0; i+1 < len(n.Content); i += 2 {
				key, value := n.Content[i], n.Content[i+1]
				name := "?"
				if key.Kind == yaml.ScalarNode {
					name = key.Value
				}
				out = append(out, fieldFindings(path, value, elem, joinField(field, name))...)
			}
		case t.Kind() == reflect.Struct:
			fields, hasInline := structFields(t)
			for i := 0; i+1 < len(n.Content); i += 2 {
				key, value := n.Content[i], n.Content[i+1]
				if key.Kind != yaml.ScalarNode {
					continue
				}
				name := key.Value
				fieldType, ok := fields[name]
				keyField := joinField(field, name)
				if !ok {
					if hasInline {
						continue
					}
					out = append(out, finding(path, keyField, fmt.Sprintf("unknown field %q", name),
						fmt.Sprintf("remove %q or add it to the model and schema", name)))
					continue
				}
				out = append(out, fieldFindings(path, value, fieldType, keyField)...)
			}
		}
	case yaml.SequenceNode:
		if t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
			for i, child := range n.Content {
				out = append(out, fieldFindings(path, child, t.Elem(), fmt.Sprintf("%s[%d]", field, i))...)
			}
		}
	case yaml.ScalarNode:
		if t.Kind() == reflect.String && n.Style == 0 && ambiguousPlainScalar(n.Value) {
			out = append(out, finding(path, field,
				fmt.Sprintf("ambiguous plain scalar %q in string field %q", n.Value, field),
				fmt.Sprintf("quote %q so it stays a string", n.Value)))
		}
	}
	return out
}

func ambiguousPlainScalar(value string) bool {
	switch strings.ToLower(value) {
	case "y", "yes", "n", "no", "true", "false", "on", "off":
		return true
	}
	return looksDecimal(value)
}

// looksDecimal reports whether value is a plain decimal number (an optional
// sign, digits with an optional fraction, and an optional exponent). Hex,
// time-like strings and ordinary words are not decimal-looking.
func looksDecimal(value string) bool {
	i := 0
	if i < len(value) && (value[i] == '+' || value[i] == '-') {
		i++
	}
	digits := 0
	for i < len(value) && value[i] >= '0' && value[i] <= '9' {
		i++
		digits++
	}
	if i < len(value) && value[i] == '.' {
		i++
		for i < len(value) && value[i] >= '0' && value[i] <= '9' {
			i++
			digits++
		}
	}
	if digits == 0 || i != len(value) {
		return false
	}
	if i < len(value) && (value[i] == 'e' || value[i] == 'E') {
		i++
		if i < len(value) && (value[i] == '+' || value[i] == '-') {
			i++
		}
		exponent := 0
		for i < len(value) && value[i] >= '0' && value[i] <= '9' {
			i++
			exponent++
		}
		if exponent == 0 {
			return false
		}
	}
	return i == len(value)
}
