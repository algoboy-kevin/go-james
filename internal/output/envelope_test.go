package output_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/algoboy-kevin/go-james/internal/cmd"
	"github.com/algoboy-kevin/go-james/internal/output"
)

// nonJSONVerbs is the exhaustive classification of root commands that
// legitimately have no --json (README/A7 flag tables, plus cobra's own
// commands). A new root command must be classified here or be given an
// envelope expectation below; either way it cannot be born outside the
// contract.
// seamJSONVerbs are JSON-capable verbs whose envelope needs an injected
// provider/runner seam: the root command builds production deps, so a fixture
// store alone cannot run them here. Their envelope shape, exit code and
// zero-write behaviour are proven hermetically by the named cmd tests
// (TestPlanVerbPrintsEnvelope, TestDestroyPlanJSONEnvelope,
// TestSSHPrintJSONEnvelope, TestTunnelPrintJSONEnvelope). This test still
// checks their flag, registry entry and golden file.
var seamJSONVerbs = map[string]string{
	"destroy": "billed plan: injected adapter and scoped fixture",
	"plan":    "billed plan: injected adapter and scoped fixture",
	"ssh":     "process seam: injected runner, --print required",
	"tunnel":  "process seam: injected runner, --print required",
}

var nonJSONVerbs = map[string]string{
	"adopt":      "adoption write verb: --account, --region, --name; text-only, writes one card",
	"init":       "write verb: --store, --dry-run, --yes",
	"new":        "write verb: --adapter, --dry-run",
	"start":      "billed action: --plan, --yes",
	"stop":       "billed action: --plan, --yes",
	"export":     "backup verb: --out, --dry-run, --force; text-only, writes a file, never stdout",
	"import-ops": "import verb: --dry-run; text-only, writes one card per machine", "catalog": "catalog command group: five verbs, no --json on the group", "catalog set-price": "overlay write verb: --region, --hourly, --monthly; text-only", "catalog apply": "card write verb: enrich one draft; text-only", "catalog set-image": "image write verb: --ami, --arch, --region, --how; text-only", "catalog show-image": "image read verb: prints one line per recorded image; text-only",
	"help":       "cobra-provided help",
	"completion": "cobra-provided completion",
}

// jsonExpectations pins the exit code and ok bit of every --json verb.
// Version is the one implemented verb at bootstrap; the rest refuse until
// their own cards land, except check, which now runs for real and reports
// "cannot run" (2) on an empty temp store. Adding a verb to the root without
// an entry here fails TestJsonEnvelopeAllVerbs.
var jsonExpectations = map[string]struct {
	exit int
	ok   bool
}{
	"adapters":        {cmd.ExitOK, true},
	"catalog list":    {cmd.ExitOK, true},
	"catalog refresh": {cmd.ExitOK, true},
	"catalog show":    {cmd.ExitOK, true},
	"check":           {cmd.ExitOK, true},
	"doctor":          {cmd.ExitOK, true},
	"list":            {cmd.ExitOK, true},
	"next":            {cmd.ExitOK, true},
	"observe":         {cmd.ExitFindings, false},
	"set":             {cmd.ExitFindings, false},
	"show":            {cmd.ExitOK, true},
	"status":          {cmd.ExitOK, true},
	// sync resolves the default account (JMS-68), so a seeded store with a
	// draft card is a successful no-op rather than the old account refusal.
	"sync": {cmd.ExitOK, true},
	// preflight with no card is a usage error (exit 2) that still owes one
	// envelope; the verdict surfaces are proven in internal/cmd.
	"preflight": {cmd.ExitUsage, false},
	"validate":  {cmd.ExitFindings, false},
	"version":   {cmd.ExitOK, true},
}

// rootVerbs is the enumeration: the cobra command tree, not a hand-written
// verb list. Nested verbs carry their full path name.
func rootVerbs(t *testing.T) []string {
	t.Helper()
	names := allRootVerbNames(t)
	sort.Strings(names)
	return names
}

func run(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := cmd.Execute(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// seedEnvelopeStore redirects HOME to a clean temp store with one valid card,
// so the real read verbs can produce success envelopes instead of the old
// bootstrap stub's refusal.
func seedEnvelopeStore(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	machines := filepath.Join(home, ".james", "machines")
	if err := os.MkdirAll(machines, 0o755); err != nil {
		t.Fatal(err)
	}
	card := fmt.Sprintf(`---
id: fixture
name: fixture
adapter: aws
declared:
  purpose: envelope harness
  rate_source: manual
  hourly_rate: "0.10"
observed:
  state: active
change_log:
  - field: state
    verb: observe
    how: james observe --adapter aws
    at: %q
---
# harness body
`, time.Now().UTC().Format(time.RFC3339))
	if err := os.WriteFile(filepath.Join(machines, "fixture.yaml"), []byte(card), 0o644); err != nil {
		t.Fatal(err)
	}
	// The catalog refresh JSON verb needs one local source file. It is a
	// fixture catalog document, so the verb is exercised offline.
	refresh := `{"schema_version":"1.0","source":"envelope-fixture","overlay":true,"specs":{"t4g.small":{"id":"t4g.small","instance_type":"t4g.small","provider":"aws","arch":"arm64","vcpu":2,"ram_mb":2048,"date":"2026-12-01","prices":{"us-east-1":{"hour":0.01,"day":0.24,"source":"envelope-fixture","date":"2026-12-01"}}}}}`
	if err := os.WriteFile(filepath.Join(home, ".james", "catalog-refresh.json"), []byte(refresh), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestJsonEnvelopeAllVerbs(t *testing.T) {
	seedEnvelopeStore(t)
	root := cmd.NewRootCmd(io.Discard, io.Discard)
	for _, name := range rootVerbs(t) {
		t.Run(name, func(t *testing.T) {
			found, _, err := root.Find(strings.Fields(name))
			if err != nil || found == nil || found.Name() != name[strings.LastIndex(name, " ")+1:] {
				t.Fatalf("cobra root lost verb %s: %v", name, err)
			}
			if reason, classified := nonJSONVerbs[name]; classified {
				if found.Flags().Lookup("json") != nil {
					t.Errorf("verb %s has --json but is classified as %s", name, reason)
				}
				return
			}
			if reason, seam := seamJSONVerbs[name]; seam {
				if found.Flags().Lookup("json") == nil {
					t.Errorf("verb %s has no --json flag", name)
				}
				registered := false
				for _, entry := range output.Registry().Verbs {
					if entry.Name == name {
						registered = true
					}
				}
				if !registered {
					t.Errorf("verb %s (%s) is missing from the output registry", name, reason)
				}
				golden := filepath.Join("..", "..", "testdata", "json", name+".json")
				if _, err := os.Stat(golden); err != nil {
					t.Errorf("verb %s golden %s: %v", name, golden, err)
				}
				return
			}
			want, expected := jsonExpectations[name]
			if !expected {
				t.Fatalf("verb %s is on the root but has no envelope expectation", name)
			}
			if found.Flags().Lookup("json") == nil {
				t.Fatalf("verb %s has no --json flag", name)
			}

			// A nested verb is addressed by its full path; the two catalog
			// verbs with required input get a fixture id or local file.
			args := append(strings.Fields(name), "--json")
			switch name {
			case "show":
				args = []string{name, "fixture.yaml", "--json"}
			case "catalog show":
				args = []string{"catalog", "show", "t4g.small", "--json"}
			case "catalog refresh":
				source := filepath.Join(os.Getenv("HOME"), ".james", "catalog-refresh.json")
				args = []string{"catalog", "refresh", "--from", source, "--json"}
			}
			code, stdout, stderr := run(args...)
			if code != want.exit {
				t.Fatalf("%s --json exit = %d, want %d (stdout %q stderr %q)", name, code, want.exit, stdout, stderr)
			}
			if stderr != "" {
				t.Errorf("%s --json wrote to stderr: %q", name, stderr)
			}
			if strings.Count(stdout, "\n") != 1 || !strings.HasSuffix(stdout, "\n") {
				t.Fatalf("%s --json = %q, want exactly one newline-terminated line", name, stdout)
			}
			line := []byte(strings.TrimSuffix(stdout, "\n"))
			prefix := fmt.Sprintf("{\"schema\":%d,\"command\":%q,\"ok\":", output.SchemaVersion, name)
			if !strings.HasPrefix(string(line), prefix) {
				t.Errorf("%s --json = %s, want prefix %s", name, line, prefix)
			}
			if err := output.CheckEnvelope(line, name); err != nil {
				t.Fatalf("%s --json envelope: %v (%s)", name, err, line)
			}
			h, fields, err := output.DecodeEnvelope(line)
			if err != nil {
				t.Fatalf("decode %s: %v", name, err)
			}
			if h.OK != want.ok {
				t.Errorf("%s ok = %v, want %v", name, h.OK, want.ok)
			}
			raw, hasError := fields["error"]
			if want.ok {
				if hasError {
					t.Errorf("%s success envelope has an error member: %s", name, raw)
				}
				return
			}
			if !hasError {
				t.Fatalf("%s refusal envelope has no error member: %s", name, line)
			}
			if err := output.ValidateFinding(raw); err != nil {
				t.Fatalf("%s finding shape: %v", name, err)
			}
			var f output.Finding
			if err := json.Unmarshal(raw, &f); err != nil {
				t.Fatalf("%s finding decode: %v", name, err)
			}
			if f.Code == "" || !strings.Contains(f.Message, name) {
				t.Errorf("%s finding = %+v, want a non-empty code and a message naming the verb", name, f)
			}
		})
	}
}

func TestExitCodeMap(t *testing.T) {
	seedEnvelopeStore(t)
	tests := []struct {
		name   string
		args   []string
		want   int
		stdout bool // expect non-empty stdout
		stderr bool // expect non-empty stderr
	}{
		{"success", []string{"version", "--json"}, cmd.ExitOK, true, false},
		{"success text", []string{"version"}, cmd.ExitOK, true, false},
		{"refusal", []string{"show", "missing", "--json"}, cmd.ExitFindings, true, false},
		{"init preview", []string{"init", "--dry-run", "--store", t.TempDir()}, cmd.ExitOK, true, false},
		{"bad flag", []string{"list", "--not-a-flag"}, cmd.ExitUsage, false, true},
		{"unknown verb", []string{"bogus"}, cmd.ExitUsage, false, true},
		{"no args", nil, cmd.ExitUsage, false, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := run(tc.args...)
			if code != tc.want {
				t.Errorf("%v exit = %d, want %d (stdout %q stderr %q)", tc.args, code, tc.want, stdout, stderr)
			}
			if (stdout != "") != tc.stdout {
				t.Errorf("%v stdout = %q, want non-empty=%v", tc.args, stdout, tc.stdout)
			}
			if (stderr != "") != tc.stderr {
				t.Errorf("%v stderr = %q, want non-empty=%v", tc.args, stderr, tc.stderr)
			}
		})
	}
	if got := cmd.ExitCode(nil); got != cmd.ExitOK {
		t.Errorf("ExitCode(nil) = %d, want %d", got, cmd.ExitOK)
	}
	if got := cmd.ExitCode(fmt.Errorf("cannot run")); got != cmd.ExitUsage {
		t.Errorf("ExitCode(unknown) = %d, want %d", got, cmd.ExitUsage)
	}
}

func TestEnvelopeShapes(t *testing.T) {
	tests := []struct {
		name    string
		command string
		ok      bool
		finding any
		payload []output.Field
		want    string
	}{
		{
			name: "success with payload", command: "list", ok: true,
			payload: []output.Field{{Name: "count", Value: json.RawMessage(`2`)}},
			want:    `{"schema":1,"command":"list","ok":true,"count":2}`,
		},
		{
			name: "refusal", command: "show", ok: false,
			finding: output.Finding{Code: "not_implemented", Message: "show is not implemented in this bootstrap", Fix: "use a build that implements show"},
			want:    `{"schema":1,"command":"show","ok":false,"error":{"code":"not_implemented","message":"show is not implemented in this bootstrap","fix":"use a build that implements show"}}`,
		},
		{
			name: "success no payload", command: "check", ok: true,
			want: `{"schema":1,"command":"check","ok":true}`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := output.BuildEnvelope(tc.command, tc.ok, tc.finding, tc.payload...)
			if err != nil {
				t.Fatalf("BuildEnvelope: %v", err)
			}
			if string(got) != tc.want {
				t.Errorf("BuildEnvelope = %s, want %s", got, tc.want)
			}
			if err := output.CheckEnvelope(got, tc.command); err != nil {
				t.Errorf("CheckEnvelope(%s): %v", got, err)
			}
		})
	}
}

func TestBuildEnvelopeRejectsBadInput(t *testing.T) {
	for _, name := range []string{"schema", "command", "ok", "error", ""} {
		if _, err := output.BuildEnvelope("list", true, nil, output.Field{Name: name, Value: json.RawMessage(`1`)}); err == nil {
			t.Errorf("BuildEnvelope accepted reserved payload field %q", name)
		}
	}
	if _, err := output.BuildEnvelope("", true, nil); err == nil {
		t.Error("BuildEnvelope accepted an empty command")
	}
}

func TestDecodeEnvelopeRejectsBadHeaders(t *testing.T) {
	for _, data := range []string{
		`{"schema":2,"command":"list","ok":true}`,
		`{"command":"list","ok":true}`,
		`{"schema":1,"ok":true}`,
		`{"schema":1,"command":"list"}`,
		`{"schema":1,"command":"list","ok":"true"}`,
		`[{"schema":1,"command":"list","ok":true}]`,
		`{"schema":1,"command":"list","ok":true}{"schema":1}`,
		`{"schema":1,`,
	} {
		if err := output.CheckEnvelope([]byte(data), "list"); err == nil {
			t.Errorf("CheckEnvelope(%s) = nil, want an error", data)
		}
	}
	if err := output.CheckEnvelope([]byte(`{"schema":1,"command":"show","ok":true}`), "list"); err == nil {
		t.Error("CheckEnvelope accepted the wrong command")
	}
}

func TestValidateFinding(t *testing.T) {
	good := `{"code":"not_implemented","message":"m","fix":"f"}`
	if err := output.ValidateFinding(json.RawMessage(good)); err != nil {
		t.Errorf("valid finding: %v", err)
	}
	for _, raw := range []string{
		`{"code":"","message":"m","fix":"f"}`,
		`{"code":"c","message":"","fix":"f"}`,
		`{"code":"c","message":"m","fix":""}`,
		`[]`,
	} {
		if err := output.ValidateFinding(json.RawMessage(raw)); err == nil {
			t.Errorf("ValidateFinding(%s) = nil, want an error", raw)
		}
	}
}

func TestFieldsRoundTrip(t *testing.T) {
	originals := []string{
		`{"schema":1,"command":"list","ok":true,"count":2}`,
		`{"schema":1,"command":"version","ok":true,"version":"(devel)"}`,
		`{"schema":1,"command":"show","ok":false,"error":{"code":"not_implemented","message":"m","fix":"f"}}`,
	}
	for _, original := range originals {
		fields, err := output.Fields([]byte(original))
		if err != nil {
			t.Fatalf("Fields(%s): %v", original, err)
		}
		h, _, err := output.DecodeEnvelope([]byte(original))
		if err != nil {
			t.Fatalf("DecodeEnvelope(%s): %v", original, err)
		}
		var finding any
		payload := make([]output.Field, 0, len(fields))
		for _, f := range fields {
			if f.Name == "error" {
				finding = f.Value
			} else {
				payload = append(payload, f)
			}
		}
		got, err := output.BuildEnvelope(h.Command, h.OK, finding, payload...)
		if err != nil {
			t.Fatalf("BuildEnvelope(%s): %v", original, err)
		}
		if string(got) != original {
			t.Errorf("round trip = %s, want %s", got, original)
		}
	}
}
