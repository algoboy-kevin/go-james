package yamlio

import (
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/model"
)

func document(front, body string) []byte {
	return []byte("---\n" + front + "---\n" + body)
}

func hasFinding(findings []Finding, field, message string) bool {
	for _, f := range findings {
		if field != "" && f.Field != field {
			continue
		}
		if strings.Contains(f.Message, message) {
			return true
		}
	}
	return false
}

func checkFindingShape(t *testing.T, findings []Finding) {
	t.Helper()
	for _, f := range findings {
		if f.Path == "" || f.Message == "" || f.Fix == "" {
			t.Errorf("finding is missing path/message/fix: %+v", f)
		}
	}
}

// TestDecodeRejects is the A11 acceptance table: every forbidden construct is
// a finding, with a field name wherever a field can be named.
func TestDecodeRejects(t *testing.T) {
	cases := []struct {
		name    string
		front   string
		field   string
		message string
	}{
		{"unknown field", "schema_version: 1\nstray: x\n", "stray", "unknown field"},
		{"duplicate key", "schema_version: 1\nschema_version: 2\n", "schema_version", "duplicate key"},
		{"alias", "defaults: &d\n  adapter: aws\nclone: *d\n", "clone", "alias"},
		{"anchor", "defaults: &d\n  adapter: aws\n", "defaults", "anchor"},
		{"tab", "schema_version:\t1\n", "", "tab"},
		{"non-mapping root", "- schema_version: 1\n", "", "root"},
		{"yaml 1.1 boolean", "defaults:\n  adapter: yes\n", "defaults.adapter", "ambiguous"},
		{"decimal-looking scalar", "defaults:\n  adapter: 1.25\n", "defaults.adapter", "ambiguous"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var cfg model.Config
			_, findings := Decode("config.yaml", document(tc.front, "body\n"), &cfg)
			if !hasFinding(findings, tc.field, tc.message) {
				t.Fatalf("findings = %+v, want field %q message containing %q", findings, tc.field, tc.message)
			}
			checkFindingShape(t, findings)
		})
	}
}

func TestDecodeAcceptsStrictConfig(t *testing.T) {
	front := "schema_version: 1\n" +
		"adapters:\n" +
		"  - name: aws\n" +
		"    account: default\n" +
		"    regions:\n" +
		"      - us-east-1\n" +
		"defaults:\n" +
		"  adapter: \"yes\"\n" +
		"  max_age: 24h\n" +
		"  cost_source: catalog\n"
	const body = "first\n---\nsecond\n"
	var cfg model.Config
	gotBody, findings := Decode("config.yaml", document(front, body), &cfg)
	if len(findings) != 0 {
		t.Fatalf("findings = %+v, want none", findings)
	}
	if string(gotBody) != body {
		t.Errorf("body = %q, want %q", gotBody, body)
	}
	if cfg.SchemaVersion != 1 || len(cfg.Adapters) != 1 || cfg.Adapters[0].Name != "aws" ||
		cfg.Adapters[0].Account != "default" || len(cfg.Adapters[0].Regions) != 1 ||
		cfg.Adapters[0].Regions[0] != "us-east-1" {
		t.Errorf("decoded config = %+v, want the fixture values", cfg)
	}
	if cfg.Defaults.Adapter != "yes" || cfg.Defaults.MaxAge != "24h" || cfg.Defaults.CostSource != "catalog" {
		t.Errorf("decoded defaults = %+v, want quoted yes / 24h / catalog", cfg.Defaults)
	}
}

func TestDecodeCollectsAllFindings(t *testing.T) {
	front := "schema_version: 1\nschema_version: 2\nstray: x\ndefaults:\n  adapter: no\n"
	var cfg model.Config
	_, findings := Decode("config.yaml", document(front, "body\n"), &cfg)
	if len(findings) < 3 {
		t.Fatalf("findings = %+v, want at least three independent problems", findings)
	}
	for _, want := range []string{"duplicate key", "unknown field", "ambiguous"} {
		if !hasFinding(findings, "", want) {
			t.Errorf("findings = %+v, want a %q finding", findings, want)
		}
	}
	checkFindingShape(t, findings)
}

func TestSplitPreservesBody(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		wantBody string
		wantMsg  string
	}{
		{"delimiter in body is data", "---\nschema_version: 1\n---\nfirst\n---\nsecond\n", "first\n---\nsecond\n", ""},
		{"crlf delimiters", "---\r\nschema_version: 1\r\n---\r\nfirst\r\n", "first\r\n", ""},
		{"body without final newline", "---\nschema_version: 1\n---\nbody", "body", ""},
		{"closing at eof", "---\nschema_version: 1\n---", "", ""},
		{"missing opening", "schema_version: 1\nbody\n", "schema_version: 1\nbody\n", "opening"},
		{"missing closing", "---\nschema_version: 1\nbody\n", "", "closing"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			front, body, findings := Split("config.yaml", []byte(tc.raw))
			if string(body) != tc.wantBody {
				t.Errorf("body = %q, want %q", body, tc.wantBody)
			}
			if tc.wantMsg == "" {
				if len(findings) != 0 {
					t.Fatalf("findings = %+v, want none", findings)
				}
				if tc.name == "delimiter in body is data" && string(front) != "schema_version: 1\n" {
					t.Errorf("front = %q, want exact fixture bytes", front)
				}
				return
			}
			if !hasFinding(findings, "", tc.wantMsg) {
				t.Fatalf("findings = %+v, want %q", findings, tc.wantMsg)
			}
			checkFindingShape(t, findings)
		})
	}
}
