package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/fields"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// fixtureBody is carried through a set unchanged: the write re-renders front
// matter only and must never touch the Markdown part of a card.
const fixtureBody = "# body marker\nsecond body line\n"

const fixtureFront = `id: jms-1
name: jms-1
adapter: ec2
declared:
  purpose: old purpose
  notes: old notes
  keep: false
  key_pointer: ssh/jms-1
  login_user: ubuntu
  port: 22
  route: direct
  hourly_rate: "10.00"
  monthly_rate: "100.00"
  rate_source: manual
  desired_build: v1
observed:
  state: active
  address: 10.0.0.1
  size: small
  specs: 1cpu
  running_build: v1
  provider_id: i-1
change_log:
  - field: state
    verb: observe
    how: probe
`

func newFixture(t *testing.T) (path string, original []byte) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".james", "machines")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create store: %v", err)
	}
	path = filepath.Join(dir, "jms-1.yaml")
	original = []byte("---\n" + fixtureFront + "---\n" + fixtureBody)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	return path, original
}

// cardRefFromPath names a fixture card the way a user does - `machines/<file>`
// relative to its store root - and returns the HOME that root belongs to, so a
// test can point the verb at the fixture store. The verbs take a reference,
// never a host path (R49.4): a test holding an absolute fixture path hands the
// CLI the reference instead.
func cardRefFromPath(arg string) (ref, home string, ok bool) {
	cleaned := filepath.Clean(arg)
	if !filepath.IsAbs(cleaned) {
		return "", "", false
	}
	machines := string(filepath.Separator) + "machines" + string(filepath.Separator)
	i := strings.LastIndex(cleaned, machines)
	if i <= 0 {
		return "", "", false
	}
	storeRoot := cleaned[:i]
	home = storeRoot
	if filepath.Base(storeRoot) == ".james" {
		home = filepath.Dir(storeRoot)
	}
	return "machines/" + cleaned[i+len(machines):], home, true
}

// runSet runs the real set verb through a cobra root with the real exit-code
// mapping and error printer. The root deliberately has only this verb: root.go
// registration belongs to the parent, so a missing registration here would be
// a test-harness bug, not a card failure. A fixture given by absolute path is
// named as the store-relative reference the verb accepts, with HOME pointed at
// that store, so every case drives the same resolution the binary does.
func runSet(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	if len(args) != 0 {
		if ref, root, ok := cardRefFromPath(args[0]); ok {
			t.Setenv("HOME", root)
			args = append([]string{ref}, args[1:]...)
		}
	}
	var out, errOut bytes.Buffer
	root := &cobra.Command{Use: "james", SilenceErrors: true, SilenceUsage: true}
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetIn(strings.NewReader(""))
	root.AddCommand(NewSetVerb())
	root.SetArgs(append([]string{setName}, args...))
	err := root.Execute()
	if err != nil {
		code = reportError(&errOut, err)
	}
	return out.String(), errOut.String(), code
}

func decodeCard(t *testing.T, path string) (model.Card, string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read card: %v", err)
	}
	var card model.Card
	body, findings := yamlio.Decode(path, data, &card)
	if len(findings) != 0 {
		t.Fatalf("written card does not strictly decode: %+v\n%s", findings, data)
	}
	return card, string(body)
}

func envelope(t *testing.T, stdout string) (output.Header, map[string]json.RawMessage) {
	t.Helper()
	h, fields, err := output.DecodeEnvelope([]byte(stdout))
	if err != nil {
		t.Fatalf("not one schema-1 envelope: %v; stdout=%q", err, stdout)
	}
	return h, fields
}

func findingOf(t *testing.T, raw json.RawMessage) output.Finding {
	t.Helper()
	if err := output.ValidateFinding(raw); err != nil {
		t.Fatalf("invalid finding: %v; raw=%s", err, raw)
	}
	var f output.Finding
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("decode finding: %v", err)
	}
	return f
}

func declaredString(card model.Card, name string) string {
	target := reflect.ValueOf(card.Declared)
	t := target.Type()
	for i := 0; i < t.NumField(); i++ {
		if strings.Split(t.Field(i).Tag.Get("yaml"), ",")[0] != name {
			continue
		}
		return fmt.Sprint(target.Field(i).Interface())
	}
	return ""
}

// TestSetVerbChangesDeclaredFields covers every declared field through the
// real verb: exactly that field changes, the body and observed data survive,
// and one append-only set entry is recorded.
func TestSetVerbChangesDeclaredFields(t *testing.T) {
	values := map[string]string{
		"purpose":       "new purpose",
		"notes":         "new notes",
		"keep":          "true",
		"key_pointer":   "ssh/new",
		"login_user":    "ec2-user",
		"port":          "2222",
		"route":         "bastion",
		"hourly_rate":   "12.50",
		"monthly_rate":  "250.00",
		"rate_source":   "catalog",
		"desired_build": "v2",
		"storage_gb":    "10", "provider_key": "james-web-1", // R59: packed so cited lines below keep their numbers
		"volume_type": "gp3", "network_group": "sg-0a1b2c3d", "network_subnet": "subnet-0a1b2c3d",
	}
	names := fields.Names(fields.Declared)
	if len(names) != len(values)+1 {
		t.Fatalf("declared table has %d names, value table has %d plus one keyed member", len(names), len(values))
	}
	for _, name := range names {
		// desired_builds is keyed: it has no bare assignment, and its one-entry
		// write is proven by TestSetWritesOneDesiredBuildEntry (R38.3).
		if name == "desired_builds" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			path, _ := newFixture(t)
			before, beforeBody := decodeCard(t, path)
			value := values[name]

			stdout, stderr, code := runSet(t, path, name+"="+value, "--json")
			if code != ExitOK || stderr != "" {
				t.Fatalf("exit=%d stderr=%q stdout=%q", code, stderr, stdout)
			}
			h, payload := envelope(t, stdout)
			if h.Command != setName || !h.OK {
				t.Fatalf("header=%+v, want command=set ok=true", h)
			}
			if string(payload["field"]) != `"`+name+`"` || string(payload["value"]) != `"`+value+`"` {
				t.Errorf("payload field=%s value=%s, want %q/%q", payload["field"], payload["value"], name, value)
			}

			after, body := decodeCard(t, path)
			if got := declaredString(after, name); got != value {
				t.Errorf("%s = %q, want %q", name, got, value)
			}
			for _, other := range names {
				if other == name {
					continue
				}
				if got, want := declaredString(after, other), declaredString(before, other); got != want {
					t.Errorf("unrelated field %s = %q, want %q", other, got, want)
				}
			}
			if !reflect.DeepEqual(after.Observed, before.Observed) {
				t.Errorf("observed section changed: %+v -> %+v", before.Observed, after.Observed)
			}
			if body != beforeBody || body != fixtureBody {
				t.Errorf("body changed: %q", body)
			}
			if len(after.ChangeLog) != len(before.ChangeLog)+1 {
				t.Fatalf("change_log has %d entries, want %d", len(after.ChangeLog), len(before.ChangeLog)+1)
			}
			entry := after.ChangeLog[len(after.ChangeLog)-1]
			if entry.Field != name || entry.Verb != string(fields.Set) || entry.How != "" {
				t.Errorf("change entry = %+v, want field=%s verb=set empty how", entry, name)
			}
			entries, err := os.ReadDir(filepath.Dir(path))
			if err != nil || len(entries) != 1 {
				t.Errorf("store has %d entries after write (err=%v), want 1; temp file left behind?", len(entries), err)
			}
		})
	}
}

// TestSetVerbRefusesObservedFields proves the A11 ownership rule end to end:
// no write, exact owning verb and retry command in the shared envelope.
func TestSetVerbRefusesObservedFields(t *testing.T) {
	for _, name := range fields.Names(fields.Observed) {
		t.Run(name, func(t *testing.T) {
			path, original := newFixture(t)
			stdout, stderr, code := runSet(t, path, name+"=hacked", "--json")
			if code != ExitFindings {
				t.Fatalf("exit=%d, want %d; stdout=%q stderr=%q", code, ExitFindings, stdout, stderr)
			}
			if stderr != "" {
				t.Errorf("refusal wrote to stderr: %q", stderr)
			}
			h, payload := envelope(t, stdout)
			if h.Command != setName || h.OK {
				t.Fatalf("header=%+v, want command=set ok=false", h)
			}
			f := findingOf(t, payload["error"])
			if f.Code != "field_owner_violation" {
				t.Errorf("code=%q, want field_owner_violation", f.Code)
			}
			if !strings.Contains(f.Message, name) || !strings.Contains(f.Message, string(fields.Observe)) {
				t.Errorf("message=%q, want field and owning verb observe", f.Message)
			}
			if want := fields.RetryCommand(fields.Observe, name); f.Fix != want {
				t.Errorf("fix=%q, want exact retry command %q", f.Fix, want)
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, original) {
				t.Errorf("refused write changed the card: err=%v equal=%v", err, bytes.Equal(got, original))
			}
			entries, err := os.ReadDir(filepath.Dir(path))
			if err != nil || len(entries) != 1 {
				t.Errorf("refusal left %d entries (err=%v), want 1", len(entries), err)
			}
		})
	}
}

// TestSetVerbRefusesDerivedFields proves derived values are never writable
// through the verb and carry no retry command.
func TestSetVerbRefusesDerivedFields(t *testing.T) {
	for _, name := range fields.Names(fields.Derived) {
		t.Run(name, func(t *testing.T) {
			path, original := newFixture(t)
			stdout, _, code := runSet(t, path, name+"=9", "--json")
			if code != ExitFindings {
				t.Fatalf("exit=%d, want %d; stdout=%q", code, ExitFindings, stdout)
			}
			_, payload := envelope(t, stdout)
			f := findingOf(t, payload["error"])
			if f.Code != "derived_field_typed" {
				t.Errorf("code=%q, want derived_field_typed", f.Code)
			}
			if retry := fields.RetryCommand(fields.Set, name); retry != "" && f.Fix == retry {
				t.Errorf("derived field suggested a retry command: %q", f.Fix)
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, original) {
				t.Errorf("refused write changed the card: err=%v equal=%v", err, bytes.Equal(got, original))
			}
		})
	}
}

// TestSetVerbTextRefusal keeps the non-JSON surface on the same refusal
// finding, including the exact retry command, with exit code 1.
func TestSetVerbTextRefusal(t *testing.T) {
	path, original := newFixture(t)
	stdout, stderr, code := runSet(t, path, "state=active")
	if code != ExitFindings {
		t.Fatalf("exit=%d, want %d", code, ExitFindings)
	}
	if stdout != "" {
		t.Errorf("stdout=%q, want empty on the text refusal path", stdout)
	}
	wantFix := "fix: " + fields.RetryCommand(fields.Observe, "state")
	if !strings.Contains(stderr, wantFix) {
		t.Errorf("stderr=%q, want exact retry line %q", stderr, wantFix)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, original) {
		t.Errorf("refused write changed the card: err=%v equal=%v", err, bytes.Equal(got, original))
	}
}

// TestSetVerbUsageRefusals exercises the remaining error exits: every one is
// a schema-1 envelope with exit code 1, and the ownership gate runs before the
// card is read (unknown-field beats unreadable-file).
func TestSetVerbUsageRefusals(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		code     string
		keepPath bool // deliberately unreadable path, to prove gate-before-read
	}{
		{"no_args", []string{"--json"}, "usage", false},
		{"one_arg", []string{"/no/such/card.yaml", "--json"}, "usage", false},
		{"no_equals", []string{"/no/such/card.yaml", "purpose", "--json"}, "usage", false},
		{"empty_value", []string{"/no/such/card.yaml", "purpose=", "--json"}, "usage", false},
		{"unknown_field_before_read", []string{"/no/such/card.yaml", "bogus=x", "--json"}, "unknown_field", true},
		{"bad_bool", []string{"/no/such/card.yaml", "keep=maybe", "--json"}, "invalid_value", false},
		{"bad_int", []string{"/no/such/card.yaml", "port=abc", "--json"}, "invalid_value", false},
		{"missing_card", []string{"machines/no-such-card.yaml", "purpose=x", "--json"}, unresolvedCardCode, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string(nil), tc.args...)
			if tc.keepPath {
				// An empty store: the reference must resolve against a real
				// root, never the developer's own ~/.james.
				t.Setenv("HOME", t.TempDir())
			} else {
				path, _ := newFixture(t)
				for i, a := range args {
					if a == "/no/such/card.yaml" {
						args[i] = path
					}
				}
			}
			stdout, stderr, code := runSet(t, args...)
			if code != ExitFindings {
				t.Fatalf("exit=%d, want %d; stdout=%q stderr=%q", code, ExitFindings, stdout, stderr)
			}
			h, payload := envelope(t, stdout)
			if h.Command != setName || h.OK {
				t.Fatalf("header=%+v, want command=set ok=false", h)
			}
			f := findingOf(t, payload["error"])
			if f.Code != tc.code {
				t.Errorf("code=%q, want %q", f.Code, tc.code)
			}
		})
	}
}

// TestSetVerbValueWithEquals proves an assignment value may contain '=' and
// still lands as one declared field.
func TestSetVerbValueWithEquals(t *testing.T) {
	path, _ := newFixture(t)
	stdout, stderr, code := runSet(t, path, "notes=a=b", "--json")
	if code != ExitOK || stderr != "" {
		t.Fatalf("exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	card, _ := decodeCard(t, path)
	if got := declaredString(card, "notes"); got != "a=b" {
		t.Errorf("notes=%q, want a=b", got)
	}
}

// TestR23PointerFieldsAreDeclaredAndSetOnly proves R23.1 and R23.2: the four
// names are declared fields, their only writer is set, and neither observe
// nor new can put a value into them.
func TestR23PointerFieldsAreDeclaredAndSetOnly(t *testing.T) {
	want := []string{"key_pointer", "login_user", "port", "route"}
	if got := model.PointerFields(); !reflect.DeepEqual(got, want) {
		t.Fatalf("model.PointerFields() = %v, want %v", got, want)
	}
	declared := reflect.TypeOf(model.DeclaredFields{})
	for _, name := range want {
		found := false
		for i := 0; i < declared.NumField(); i++ {
			if strings.Split(declared.Field(i).Tag.Get("yaml"), ",")[0] == name {
				found = true
			}
		}
		if !found {
			t.Errorf("%s is not a field of model.DeclaredFields", name)
		}
		if writer := fields.Writer(name); writer != fields.Set {
			t.Errorf("fields.Writer(%q) = %q, want set", name, writer)
		}
	}

	for _, name := range want {
		t.Run("observe_"+name, func(t *testing.T) {
			path, original := newFixture(t)
			var out, errOut bytes.Buffer
			reachedSink := false
			root := &cobra.Command{Use: "james", SilenceErrors: true, SilenceUsage: true}
			root.SetOut(&out)
			root.SetErr(&errOut)
			root.AddCommand(NewObserveVerb(func(batch []Observation) error {
				reachedSink = true
				return nil
			}))
			root.SetArgs([]string{"observe", path, name + "=hacked", "--how", "hermes ops show WEB-1"})
			if err := root.Execute(); err == nil {
				t.Fatal("observe accepted a declared pointer field")
			}
			if reachedSink {
				t.Fatal("a refused observe reached the write sink")
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, original) {
				t.Errorf("observe changed the card: err=%v equal=%v", err, bytes.Equal(got, original))
			}
		})

		t.Run("new_"+name, func(t *testing.T) {
			store := newTestStore(t)
			_, _, err, plans := runNew(t, store, "--adapter", "aws", "pointer probe")
			if err != nil || len(plans) != 1 {
				t.Fatalf("new: err=%v plans=%d", err, len(plans))
			}
			var card model.Card
			if _, findings := yamlio.Decode(plans[0].Path, plans[0].Data, &card); len(findings) != 0 {
				t.Fatalf("new card does not strictly decode: %+v", findings)
			}
			for _, field := range want {
				value := declaredString(card, field)
				if field == "port" && value != "0" {
					t.Errorf("new wrote port=%q, want the unset default 0", value)
				}
				if field != "port" && value != "" {
					t.Errorf("new wrote %s=%q, want empty", field, value)
				}
			}
			// An assignment-shaped argument is refused before any plan exists.
			_, _, err, extra := runNew(t, newTestStore(t), "--adapter", "aws", "pointer probe", name+"=hacked")
			if err == nil || len(extra) != 0 {
				t.Errorf("new accepted an assignment for %s: err=%v plans=%d", name, err, len(extra))
			}
		})
	}
}

// TestR23RefusesCredentialValues proves R23.3: a PEM header, an inline key,
// a token and a user@host value are refused in every connection field with
// the existing stable secret code, without echoing the value or writing.
func TestR23RefusesCredentialValues(t *testing.T) {
	const pem = "-----BEGIN OPENSSH PRIVATE KEY-----\nbXllaw-example\n-----END OPENSSH PRIVATE KEY-----"
	const inline = "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQC7EXAMPLEEXAMPLEEXAMPLE"
	const token = "AKIAABCDEFGHIJKLMNOP"
	if !adapter.SecretShaped(pem) || !model.CredentialMaterialShaped(inline) || !adapter.SecretShaped(token) {
		t.Fatal("a test value is not credential-shaped; the refusals below would prove nothing")
	}
	cases := []struct {
		name, field, value string
	}{
		{"pem_key_pointer", "key_pointer", pem},
		{"inline_key_key_pointer", "key_pointer", inline},
		{"user_at_host_key_pointer", "key_pointer", "ops@203.0.113.10"},
		{"token_login_user", "login_user", token},
		{"pem_login_user", "login_user", pem},
		{"token_route", "route", "ghp_abcdefghijklmnopqrstuvwxyz0123456789"},
		{"user_at_host_route", "route", "ops@203.0.113.10"},
		{"token_port", "port", token},
		// JMS-85: an inline assignment is a credential, not a relative path,
		// even though the shared adapter prefix rule lets "=" through so a
		// path stays usable. `validate` already reports this shape at
		// declared.key_pointer; `set` must refuse exactly the same values.
		{"password_assignment_key_pointer", "key_pointer", "password=hunter2-not-a-path"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path, original := newFixture(t)
			stdout, stderr, code := runSet(t, path, tc.field+"="+tc.value, "--json")
			if code != ExitFindings {
				t.Fatalf("exit=%d, want %d; stdout=%q stderr=%q", code, ExitFindings, stdout, stderr)
			}
			_, payload := envelope(t, stdout)
			f := findingOf(t, payload["error"])
			if f.Code != adapter.SecretValueCode {
				t.Errorf("code=%q, want %q", f.Code, adapter.SecretValueCode)
			}
			if strings.Contains(stdout+stderr, tc.value) {
				t.Error("the refusal echoed the credential value")
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, original) {
				t.Errorf("refused write changed the card: err=%v equal=%v", err, bytes.Equal(got, original))
			}
		})
	}
}

// TestR23PortRange pins the stable range code and the 1..65535 boundaries.
func TestR23PortRange(t *testing.T) {
	for _, tc := range []struct{ name, value, code string }{
		{"zero", "0", model.PortRangeCode},
		{"above_max", "70000", model.PortRangeCode},
		{"max_plus_one", "65536", model.PortRangeCode},
		{"not_a_number", "abc", "invalid_value"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, original := newFixture(t)
			stdout, _, code := runSet(t, path, "port="+tc.value, "--json")
			if code != ExitFindings {
				t.Fatalf("exit=%d, want %d; stdout=%q", code, ExitFindings, stdout)
			}
			_, payload := envelope(t, stdout)
			if f := findingOf(t, payload["error"]); f.Code != tc.code {
				t.Errorf("code=%q, want %q", f.Code, tc.code)
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, original) {
				t.Errorf("refused write changed the card: err=%v equal=%v", err, bytes.Equal(got, original))
			}
		})
	}
	for _, value := range []string{"1", "65535"} {
		t.Run("accept_"+value, func(t *testing.T) {
			path, _ := newFixture(t)
			stdout, stderr, code := runSet(t, path, "port="+value, "--json")
			if code != ExitOK || stderr != "" {
				t.Fatalf("exit=%d stderr=%q stdout=%q", code, stderr, stdout)
			}
			card, _ := decodeCard(t, path)
			if got := declaredString(card, "port"); got != value {
				t.Errorf("port=%q, want %q", got, value)
			}
		})
	}
}

// TestR43StorageSizeIsPositive mirrors the port rule for the declared disk
// (R43/F16): a negative size is refused before any byte is written, 0 clears
// the declaration, and a positive whole number is stored.
func TestR43StorageSizeIsPositive(t *testing.T) {
	for _, value := range []string{"-10", "-1"} {
		t.Run("refuse_"+value, func(t *testing.T) {
			path, original := newFixture(t)
			stdout, _, code := runSet(t, path, "storage_gb="+value, "--json")
			if code != ExitFindings {
				t.Fatalf("exit=%d, want %d; stdout=%q", code, ExitFindings, stdout)
			}
			_, payload := envelope(t, stdout)
			if f := findingOf(t, payload["error"]); f.Code != model.StorageRangeCode {
				t.Errorf("code=%q, want %q", f.Code, model.StorageRangeCode)
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, original) {
				t.Errorf("refused write changed the card: err=%v equal=%v", err, bytes.Equal(got, original))
			}
		})
	}

	path, _ := newFixture(t)
	if stdout, stderr, code := runSet(t, path, "storage_gb=10", "--json"); code != ExitOK || stderr != "" {
		t.Fatalf("storage_gb=10: exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	card, _ := decodeCard(t, path)
	if got := declaredString(card, "storage_gb"); got != "10" {
		t.Errorf("storage_gb=%q, want 10", got)
	}

	// 0 is a clearing write: omitempty drops the member, so the card renders
	// exactly as it did before the disk was declared.
	if stdout, stderr, code := runSet(t, path, "storage_gb=0", "--json"); code != ExitOK || stderr != "" {
		t.Fatalf("storage_gb=0: exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	cleared, _ := decodeCard(t, path)
	if cleared.Declared.StorageGB != 0 {
		t.Errorf("storage_gb=%d after clearing, want 0 (undeclared)", cleared.Declared.StorageGB)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read cleared card: %v", err)
	}
	if bytes.Contains(data, []byte("storage_gb:")) {
		t.Errorf("a cleared disk still renders the member:\n%s", data)
	}
}

// TestR23KeyPointerIsRelative proves a pointer is a relative path, never an
// absolute path or a traversal, and never a key name. A home-relative `~/…`
// pointer is the owner's real spelling (JMS-57) and is stored verbatim:
// nothing is resolved here, because resolution happens only when the pointer
// becomes an argv (JMS-64, JMS-65).
func TestR23KeyPointerIsRelative(t *testing.T) {
	for _, value := range []string{"/etc/ssh/id_rsa", "../outside/key", "ssh/../../key", "~/../outside"} {
		t.Run("refuse_"+value, func(t *testing.T) {
			path, original := newFixture(t)
			stdout, _, code := runSet(t, path, "key_pointer="+value, "--json")
			if code != ExitFindings {
				t.Fatalf("exit=%d, want %d; stdout=%q", code, ExitFindings, stdout)
			}
			_, payload := envelope(t, stdout)
			if f := findingOf(t, payload["error"]); f.Code != model.KeyPointerPathCode {
				t.Errorf("code=%q, want %q", f.Code, model.KeyPointerPathCode)
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, original) {
				t.Errorf("refused write changed the card: err=%v equal=%v", err, bytes.Equal(got, original))
			}
		})
	}
	for _, value := range []string{"ssh/jms-1", "aws/prod-key", "~/.ssh/kevin-tailscale-tokyo.pem"} {
		t.Run("accept_"+value, func(t *testing.T) {
			path, _ := newFixture(t)
			stdout, stderr, code := runSet(t, path, "key_pointer="+value, "--json")
			if code != ExitOK || stderr != "" {
				t.Fatalf("exit=%d stderr=%q stdout=%q", code, stderr, stdout)
			}
			card, _ := decodeCard(t, path)
			if got := declaredString(card, "key_pointer"); got != value {
				t.Errorf("key_pointer=%q, want %q stored verbatim", got, value)
			}
		})
	}
}

// TestR23KeyPointerDoesNotRequireAnExistingFile proves `set` checks the
// pointer's SHAPE only: a card may name a key that lives on the remote host or
// arrives later, so a missing file is not a write-time error. Existence is a
// use-time rule (key_pointer_missing), where it is actionable.
func TestR23KeyPointerDoesNotRequireAnExistingFile(t *testing.T) {
	const value = "~/.ssh/not-created-yet.pem"
	path, _ := newFixture(t)
	stdout, stderr, code := runSet(t, path, "key_pointer="+value, "--json")
	if code != ExitOK || stderr != "" {
		t.Fatalf("exit=%d stderr=%q stdout=%q; want the pointer stored without a file check", code, stderr, stdout)
	}
	card, _ := decodeCard(t, path)
	if got := declaredString(card, "key_pointer"); got != value {
		t.Errorf("key_pointer=%q, want %q", got, value)
	}
}

// --- JMS-78: a card's scope is immutable through `set` --------------------

// TestSetRefusesScopeImmutable is JMS-78's write gate: scope is written once by
// the verb that created the card, so every scope assignment is refused with a
// stable code before the card is read, and the file stays byte-identical.
func TestSetRefusesScopeImmutable(t *testing.T) {
	assignments := []string{"scope.account=other", "scope.region=eu-west-1", "scope=other"}
	for _, assignment := range assignments {
		t.Run(assignment, func(t *testing.T) {
			path, original := newFixture(t)
			stdout, stderr, code := runSet(t, path, assignment, "--json")
			if code != ExitFindings {
				t.Fatalf("exit=%d, want %d; stdout=%q stderr=%q", code, ExitFindings, stdout, stderr)
			}
			if stderr != "" {
				t.Errorf("refusal wrote to stderr: %q", stderr)
			}
			h, payload := envelope(t, stdout)
			if h.Command != setName || h.OK {
				t.Fatalf("header=%+v, want command=set ok=false", h)
			}
			f := findingOf(t, payload["error"])
			if f.Code != scopeImmutableCode {
				t.Fatalf("code=%q, want %q", f.Code, scopeImmutableCode)
			}
			if !strings.Contains(f.Message, "scope") || f.Fix == "" {
				t.Errorf("finding %+v; want a scope message and a retry line", f)
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, original) {
				t.Errorf("refused scope write changed the card: err=%v equal=%v", err, bytes.Equal(got, original))
			}
			entries, err := os.ReadDir(filepath.Dir(path))
			if err != nil || len(entries) != 1 {
				t.Errorf("refusal left %d entries (err=%v), want 1", len(entries), err)
			}
		})
	}
}

// TestSetScopeRefusalRunsBeforeTheRead keeps the gate where the ownership gate
// is: a scope assignment on an absent card is refused as a scope write, never
// as an unreadable card, so the refusal never depends on a file existing.
func TestSetScopeRefusalRunsBeforeTheRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "absent.yaml")
	_, stderr, code := runSet(t, path, "scope.account=other")
	if code != ExitFindings {
		t.Fatalf("exit=%d, want %d", code, ExitFindings)
	}
	if !strings.Contains(stderr, "scope") || strings.Contains(stderr, "absent.yaml") {
		t.Errorf("stderr=%q; want a scope refusal that never opens the missing card", stderr)
	}
}

// TestSetWatchDeclaresAndClears is the R35.1 proof through the real verb: the
// four watch members are declared and each records a set change-log entry,
// each clearing write removes its member, and clearing the last member removes
// the block instead of leaving an empty `watch:`.
func TestSetWatchDeclaresAndClears(t *testing.T) {
	path, _ := newFixture(t)

	steps := []struct {
		assignment string
		want       func(t *testing.T, card model.Card)
	}{
		{"watch.paths=/srv/app,/var/log/app.log", func(t *testing.T, card model.Card) {
			if card.Watch == nil || !reflect.DeepEqual(card.Watch.Paths, []string{"/srv/app", "/var/log/app.log"}) {
				t.Errorf("watch.paths = %+v", card.Watch)
			}
		}},
		{"watch.processes=nginx", func(t *testing.T, card model.Card) {
			if card.Watch == nil || !reflect.DeepEqual(card.Watch.Processes, []string{"nginx"}) {
				t.Errorf("watch.processes = %+v", card.Watch)
			}
		}},
		{"watch.services=nginx,sshd", func(t *testing.T, card model.Card) {
			if card.Watch == nil || !reflect.DeepEqual(card.Watch.Services, []string{"nginx", "sshd"}) {
				t.Errorf("watch.services = %+v", card.Watch)
			}
		}},
		{"watch.freshness=30m", func(t *testing.T, card model.Card) {
			if card.Watch == nil || card.Watch.Freshness != "30m" {
				t.Errorf("watch.freshness = %+v", card.Watch)
			}
		}},
		{"watch.paths=", func(t *testing.T, card model.Card) {
			// A cleared member is an empty list after the YAML round trip,
			// which the read rules treat exactly like an absent one.
			if card.Watch == nil || len(card.Watch.Paths) != 0 {
				t.Errorf("cleared watch.paths = %+v", card.Watch)
			}
			if !reflect.DeepEqual(card.Watch.Processes, []string{"nginx"}) {
				t.Errorf("clearing paths changed processes: %+v", card.Watch)
			}
		}},
		{"watch.processes=", func(t *testing.T, card model.Card) {
			if card.Watch == nil || len(card.Watch.Processes) != 0 {
				t.Errorf("cleared watch.processes = %+v", card.Watch)
			}
		}},
		{"watch.services=", func(t *testing.T, card model.Card) {
			if card.Watch == nil || len(card.Watch.Services) != 0 {
				t.Errorf("cleared watch.services = %+v", card.Watch)
			}
		}},
	}

	for _, step := range steps {
		before, beforeBody := decodeCard(t, path)
		stdout, stderr, code := runSet(t, path, step.assignment, "--json")
		if code != ExitOK || stderr != "" {
			t.Fatalf("%s: exit=%d stderr=%q stdout=%q", step.assignment, code, stderr, stdout)
		}
		h, payload := envelope(t, stdout)
		if h.Command != setName || !h.OK {
			t.Fatalf("%s: header=%+v", step.assignment, h)
		}
		name := step.assignment[:strings.IndexByte(step.assignment, '=')]
		if string(payload["field"]) != `"`+name+`"` {
			t.Errorf("%s: payload field=%s", step.assignment, payload["field"])
		}
		after, body := decodeCard(t, path)
		if body != beforeBody || body != fixtureBody {
			t.Errorf("%s changed the body: %q", step.assignment, body)
		}
		if !reflect.DeepEqual(after.Observed, before.Observed) {
			t.Errorf("%s changed the observed section: %+v", step.assignment, after.Observed)
		}
		if len(after.ChangeLog) != len(before.ChangeLog)+1 {
			t.Fatalf("%s: change_log has %d entries, want %d", step.assignment, len(after.ChangeLog), len(before.ChangeLog)+1)
		}
		entry := after.ChangeLog[len(after.ChangeLog)-1]
		if entry.Field != name || entry.Verb != string(fields.Set) || entry.How != "" {
			t.Errorf("%s: change entry = %+v, want field=%s verb=set empty how", step.assignment, entry, name)
		}
		step.want(t, after)
	}

	stdout, stderr, code := runSet(t, path, "watch.freshness=", "--json")
	if code != ExitOK || stderr != "" {
		t.Fatalf("clear freshness: exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	after, _ := decodeCard(t, path)
	if after.Watch != nil {
		t.Fatalf("watch block survived a full clear: %+v", after.Watch)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read card: %v", err)
	}
	if strings.Contains(string(raw), "\nwatch:") {
		t.Errorf("cleared card still renders a watch block:\n%s", raw)
	}
}

// TestSetWatchRefusals proves each value rule refuses with its stable code and
// writes nothing: a credential, a non-absolute path, a non-positive window and
// an empty list element. It also proves the R22 derived names still refuse as
// derived even though a watch member now carries the `watch.` prefix.
func TestSetWatchRefusals(t *testing.T) {
	const token = "ghp_0123456789abcdef"
	if !adapter.SecretShaped(token) {
		t.Fatal("the credential sample is not credential-shaped; the refusal below would prove nothing")
	}
	cases := []struct {
		name, assignment, code string
	}{
		{"credential_paths", "watch.paths=" + token, adapter.SecretValueCode},
		{"credential_processes", "watch.processes=" + token, adapter.SecretValueCode},
		{"relative_path", "watch.paths=srv/app", watchInvalidCode},
		{"empty_element", "watch.paths=/srv/app,,/var/log/app.log", watchInvalidCode},
		{"zero_window", "watch.freshness=0", watchInvalidCode},
		{"negative_window", "watch.freshness=-5m", watchInvalidCode},
		{"unparsable_window", "watch.freshness=thirty", watchInvalidCode},
		{"derived_liveness", "liveness=live", model.DerivedTypedCode},
		{"derived_freshness", "freshness=fresh", model.DerivedTypedCode},
		{"derived_service_set", "service_set=nginx", model.DerivedTypedCode},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path, original := newFixture(t)
			stdout, stderr, code := runSet(t, path, tc.assignment, "--json")
			if code != ExitFindings {
				t.Fatalf("exit=%d, want %d; stdout=%q stderr=%q", code, ExitFindings, stdout, stderr)
			}
			if stderr != "" {
				t.Errorf("refusal wrote to stderr: %q", stderr)
			}
			_, payload := envelope(t, stdout)
			f := findingOf(t, payload["error"])
			if f.Code != tc.code {
				t.Errorf("code=%q, want %q; message=%q", f.Code, tc.code, f.Message)
			}
			if strings.Contains(f.Message, token) {
				t.Errorf("refusal echoed the credential value: %q", f.Message)
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, original) {
				t.Errorf("refused write changed the card: err=%v equal=%v", err, bytes.Equal(got, original))
			}
			entries, err := os.ReadDir(filepath.Dir(path))
			if err != nil || len(entries) != 1 {
				t.Errorf("refusal left %d entries (err=%v), want 1", len(entries), err)
			}
		})
	}
}
