package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/model"
)

// runValidate builds the real verb on a fresh cobra root: the registered root
// command belongs to the parent, so this harness proves the verb we own.
func runValidate(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	var out, errOut bytes.Buffer
	root := &cobra.Command{Use: "james", SilenceErrors: true, SilenceUsage: true}
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.AddCommand(NewValidateVerb())
	root.SetArgs(append([]string{validateName}, args...))
	err := root.Execute()
	if err != nil {
		code = reportError(&errOut, err)
	}
	return out.String(), errOut.String(), code
}

// writeValidateCard writes a card whose id matches its file stem, as the
// validator requires, with one front-matter line replaced for the case.
func writeValidateCard(t *testing.T, stem, old, replacement string) string {
	t.Helper()
	front := fixtureFront
	if old != "" {
		if !strings.Contains(front, old) {
			t.Fatalf("fixture has no %q to replace", old)
		}
		front = strings.Replace(front, old, replacement, 1)
	}
	front = strings.Replace(front, "jms-1", stem, 1)
	path := filepath.Join(t.TempDir(), stem+".yaml")
	data := []byte("---\n" + front + "---\n" + fixtureBody)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write card: %v", err)
	}
	return path
}

func validateFindings(t *testing.T, stdout string) []model.Finding {
	t.Helper()
	_, payload := envelope(t, stdout)
	raw, ok := payload["findings"]
	if !ok {
		t.Fatalf("envelope has no findings member: %q", stdout)
	}
	var findings []model.Finding
	if err := json.Unmarshal(raw, &findings); err != nil {
		t.Fatalf("decode findings: %v; raw=%s", err, raw)
	}
	return findings
}

// TestValidateCatchesMalformedPortAndNonPathKeyPointer pins the value rules
// the embedded schema declares but its pattern/enum/required engine cannot
// enforce. The clean and new-default cards must stay valid.
func TestValidateCatchesMalformedPortAndNonPathKeyPointer(t *testing.T) {
	cases := []struct {
		name, old, replacement, code, field string
		clean                               bool
	}{
		{name: "clean_card", clean: true},
		{name: "new_default_port_zero_is_unset", old: "port: 22", replacement: "port: 0", clean: true},
		{name: "port_above_max", old: "port: 22", replacement: "port: 70000", code: model.PortRangeCode, field: "declared.port"},
		{name: "port_negative", old: "port: 22", replacement: "port: -1", code: model.PortRangeCode, field: "declared.port"},
		{name: "absolute_key_pointer", old: "key_pointer: ssh/jms-1", replacement: "key_pointer: /etc/ssh/id_rsa", code: model.KeyPointerPathCode, field: "declared.key_pointer"},
		{name: "home_relative_key_pointer_is_valid", old: "key_pointer: ssh/jms-1", replacement: "key_pointer: ~/.ssh/kevin-tailscale-tokyo.pem", clean: true},
		{name: "user_home_key_pointer", old: "key_pointer: ssh/jms-1", replacement: "key_pointer: ~root/id_rsa", code: model.KeyPointerPathCode, field: "declared.key_pointer"},
		{name: "traversing_home_key_pointer", old: "key_pointer: ssh/jms-1", replacement: "key_pointer: ~/../id_rsa", code: model.KeyPointerPathCode, field: "declared.key_pointer"},
		{name: "user_at_host_key_pointer", old: "key_pointer: ssh/jms-1", replacement: "key_pointer: ops@203.0.113.10", code: model.KeyPointerPathCode, field: "declared.key_pointer"},
		{name: "inline_key_key_pointer", old: "key_pointer: ssh/jms-1", replacement: `key_pointer: "-----BEGIN OPENSSH PRIVATE KEY-----"`, code: model.KeyPointerPathCode, field: "declared.key_pointer"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeValidateCard(t, "jms-1", tc.old, tc.replacement)
			stdout, stderr, code := runValidate(t, "--json", path)
			if tc.clean {
				if code != ExitOK || stderr != "" {
					t.Fatalf("exit=%d stderr=%q stdout=%q", code, stderr, stdout)
				}
				if findings := validateFindings(t, stdout); len(findings) != 0 {
					t.Errorf("findings=%+v, want none", findings)
				}
				return
			}
			if code != ExitFindings {
				t.Fatalf("exit=%d, want %d; stdout=%q", code, ExitFindings, stdout)
			}
			findings := validateFindings(t, stdout)
			found := false
			for _, f := range findings {
				if f.Code == tc.code && f.Field == tc.field {
					found = true
				}
			}
			if !found {
				t.Errorf("findings=%+v, want %s at %s", findings, tc.code, tc.field)
			}
		})
	}
}

// TestValidateRefusesCredentialShapedKeyPointer proves JMS-66: a hand-edited
// card whose key_pointer carries a credential value is reported by `validate`
// with the same stable code `set` refuses it under, while every shape the
// pointer rule accepts stays clean. The finding text must never echo the
// value it refuses, because that value may be the credential itself.
func TestValidateRefusesCredentialShapedKeyPointer(t *testing.T) {
	cases := []struct {
		name   string
		value  string
		probes []string // substrings that must never reach the finding text
		clean  bool
	}{
		{
			name:   "pem_body",
			value:  "-----BEGIN OPENSSH PRIVATE KEY-----\nMIIEpAIBAAKCAQEA7ZEXAMPLE\n-----END OPENSSH PRIVATE KEY-----",
			probes: []string{"MIIEpAIBAAKCAQEA7ZEXAMPLE", "OPENSSH PRIVATE KEY"},
		},
		{name: "aws_access_key", value: "AKIAIOSFODNN7EXAMPLE", probes: []string{"AKIAIOSFODNN7EXAMPLE"}},
		{name: "password_assignment", value: "password=hunter2-not-a-path", probes: []string{"hunter2-not-a-path"}},
		{name: "user_at_host", value: "ops@203.0.113.10", probes: []string{"203.0.113.10", "ops@"}},
		{name: "plain_path_stays_clean", value: "keys/web-1.pem", clean: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			replacement := "key_pointer: " + strconv.Quote(tc.value)
			path := writeValidateCard(t, "jms-1", "key_pointer: ssh/jms-1", replacement)
			stdout, stderr, code := runValidate(t, "--json", path)
			findings := validateFindings(t, stdout)
			if tc.clean {
				if code != ExitOK || stderr != "" {
					t.Fatalf("exit=%d stderr=%q stdout=%q", code, stderr, stdout)
				}
				if len(findings) != 0 {
					t.Errorf("findings=%+v, want none", findings)
				}
				return
			}
			if code != ExitFindings {
				t.Fatalf("exit=%d, want %d; stdout=%q", code, ExitFindings, stdout)
			}
			found := false
			for _, f := range findings {
				if f.Code == adapter.SecretValueCode && f.Field == "declared.key_pointer" {
					found = true
				}
				for _, probe := range tc.probes {
					if strings.Contains(f.Message, probe) || strings.Contains(f.Fix, probe) {
						t.Errorf("finding %+v echoes %q", f, probe)
					}
				}
			}
			if !found {
				t.Errorf("findings=%+v, want %s at declared.key_pointer", findings, adapter.SecretValueCode)
			}
		})
	}
}

// TestValidatePointerFindingOnTextSurface proves the same R23 rule reaches
// the text output with the path, field and fix an operator can act on.
func TestValidatePointerFindingOnTextSurface(t *testing.T) {
	path := writeValidateCard(t, "jms-1", "port: 22", "port: 70000")
	stdout, _, code := runValidate(t, path)
	if code != ExitFindings {
		t.Fatalf("exit=%d, want %d", code, ExitFindings)
	}
	for _, want := range []string{path, "declared.port", model.PortRangeCode, "fix:"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout %q does not contain %q", stdout, want)
		}
	}
}
