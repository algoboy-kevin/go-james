package validate_test

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/cmd"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/validate"
)

const validCard = `---
id: aws-prod-01
name: prod web
adapter: ec2
declared:
  purpose: web tier
  notes: owner notes
  keep: true
  key_pointer: ops/prod
  login_user: ubuntu
  port: 22
  route: ssh bastion
  hourly_rate: "0.10"
  monthly_rate: "72.00"
  rate_source: catalog
  desired_build: v1
observed:
  state: running
  address: 1.2.3.4
  size: t3.small
  specs: 2cpu
  running_build: v1
  provider_id: i-123
change_log:
  - field: state
    verb: observe
    how: "aws ec2 describe-instances"
    at: "2026-12-01T00:00:00Z"
---
# prod web
`

const validConfig = `schema_version: 1
adapters:
  - name: ec2
    account: prod-profile
    regions:
      - us-east-1
defaults:
  adapter: ec2
  max_age: 24h
  cost_source: catalog
`

func write(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	return path
}

func codes(findings []model.Finding) []string {
	out := make([]string, 0, len(findings))
	for _, f := range findings {
		out = append(out, f.Code)
	}
	sort.Strings(out)
	return out
}

func hasCode(findings []model.Finding, want string) bool {
	for _, f := range findings {
		if f.Code == want {
			return true
		}
	}
	return false
}

func fieldOf(findings []model.Finding, code string) string {
	for _, f := range findings {
		if f.Code == code {
			return f.Field
		}
	}
	return ""
}

func TestFile(t *testing.T) {
	cases := []struct {
		name     string
		fileName string
		body     string
		want     []string
		field    map[string]string
	}{
		{
			name: "valid card", fileName: "aws-prod-01.md", body: validCard,
		},
		{
			name: "bad rate source", fileName: "aws-prod-01.md",
			body:  strings.Replace(validCard, "rate_source: catalog", "rate_source: bogus", 1),
			want:  []string{"enum_violation"},
			field: map[string]string{"enum_violation": "declared.rate_source"},
		},
		{
			name: "derived field typed", fileName: "aws-prod-01.md",
			body:  strings.Replace(validCard, "  purpose: web tier", "  cost_per_day: \"1.00\"\n  purpose: web tier", 1),
			want:  []string{"derived_field_typed"},
			field: map[string]string{"derived_field_typed": "declared.cost_per_day"},
		},
		{
			name: "observed field under declared", fileName: "aws-prod-01.md",
			body:  strings.Replace(validCard, "  purpose: web tier", "  state: stopped\n  purpose: web tier", 1),
			want:  []string{"field_owner_violation"},
			field: map[string]string{"field_owner_violation": "declared.state"},
		},
		{
			name: "bad id and filename", fileName: "wrong-name.md",
			body:  strings.Replace(validCard, "id: aws-prod-01", "id: AWS_PROD", 1),
			want:  []string{"pattern_mismatch", "id_filename_mismatch"},
			field: map[string]string{"pattern_mismatch": "id", "id_filename_mismatch": "id"},
		},
		{
			name: "missing required field", fileName: "aws-prod-01.md",
			body:  strings.Replace(validCard, "  purpose: web tier\n", "", 1),
			want:  []string{"missing_field"},
			field: map[string]string{"missing_field": "declared.purpose"},
		},
		{
			name: "wrong change verb owner", fileName: "aws-prod-01.md",
			body:  strings.Replace(validCard, "  - field: state\n    verb: observe", "  - field: purpose\n    verb: observe", 1),
			want:  []string{"field_owner_violation"},
			field: map[string]string{"field_owner_violation": "change_log.purpose"},
		},
		{
			name: "observe without how", fileName: "aws-prod-01.md",
			body:  strings.Replace(validCard, "    how: \"aws ec2 describe-instances\"\n", "", 1),
			want:  []string{"missing_how"},
			field: map[string]string{"missing_how": "change_log.state.how"},
		},
		{
			name: "unknown field", fileName: "aws-prod-01.md",
			body:  strings.Replace(validCard, "  purpose: web tier", "  surprise: 1\n  purpose: web tier", 1),
			want:  []string{"invalid_yaml"},
			field: map[string]string{"invalid_yaml": "declared.surprise"},
		},
		{
			name: "valid config", fileName: "config.yaml", body: validConfig,
		},
		{
			name: "bad cost source", fileName: "config.yaml",
			body:  strings.Replace(validConfig, "cost_source: catalog", "cost_source: guess", 1),
			want:  []string{"enum_violation"},
			field: map[string]string{"enum_violation": "defaults.cost_source"},
		},
		{
			name: "bad max age", fileName: "config.yaml",
			body:  strings.Replace(validConfig, "max_age: 24h", `max_age: "24"`, 1),
			want:  []string{"pattern_mismatch"},
			field: map[string]string{"pattern_mismatch": "defaults.max_age"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := write(t, dir, tc.fileName, tc.body)
			findings := validate.File(path)
			if len(tc.want) == 0 {
				if len(findings) != 0 {
					t.Fatalf("findings = %+v, want none", findings)
				}
				if validate.HasErrors(findings) {
					t.Fatal("HasErrors = true for a clean document")
				}
				return
			}
			if !validate.HasErrors(findings) {
				t.Fatal("HasErrors = false, want true")
			}
			for _, want := range tc.want {
				if !hasCode(findings, want) {
					t.Errorf("codes = %v, want %q", codes(findings), want)
				}
			}
			for _, f := range findings {
				if f.Card != path {
					t.Errorf("finding card = %q, want %q", f.Card, path)
				}
				if f.Field == "" || f.Message == "" || f.Fix == "" {
					t.Errorf("finding %+v needs a non-empty path, field, message and fix", f)
				}
			}
			for code, field := range tc.field {
				if got := fieldOf(findings, code); got != field {
					t.Errorf("%s field = %q, want %q (all %+v)", code, got, field, findings)
				}
			}
		})
	}
}

func TestFilesCollectsAllAndSorts(t *testing.T) {
	dir := t.TempDir()
	bad := write(t, dir, "b-bad.md", strings.Replace(validCard, "rate_source: catalog", "rate_source: bogus", 1))
	clean := write(t, dir, "a-clean.md", validCard)
	missing := filepath.Join(dir, "missing.md")

	findings := validate.Files([]string{bad, missing, clean})
	if len(findings) < 2 {
		t.Fatalf("findings = %+v, want at least one from the bad card and one unreadable path", findings)
	}
	if !hasCode(findings, "unreadable_file") || !hasCode(findings, "enum_violation") {
		t.Fatalf("codes = %v, want unreadable_file and enum_violation", codes(findings))
	}
	for i := 1; i < len(findings); i++ {
		if findings[i-1].Card > findings[i].Card ||
			(findings[i-1].Card == findings[i].Card && findings[i-1].Field > findings[i].Field) {
			t.Fatalf("findings are not sorted by (path, field): %+v", findings)
		}
	}
}

func TestFilesWritesNothing(t *testing.T) {
	dir := t.TempDir()
	path := write(t, dir, "aws-prod-01.md", strings.Replace(validCard, "rate_source: catalog", "rate_source: bogus", 1))
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	entriesBefore, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	validate.Files([]string{path})
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("validate rewrote the supplied card")
	}
	entriesAfter, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entriesBefore) != len(entriesAfter) {
		t.Fatalf("directory entries = %d, want %d (zero store writes)", len(entriesAfter), len(entriesBefore))
	}
	for i := range entriesBefore {
		if entriesBefore[i].Name() != entriesAfter[i].Name() {
			t.Fatalf("new file %q appeared", entriesAfter[i].Name())
		}
	}
}

// TestValidateVerbExit proves the reviewer-runnable acceptance at the command
// layer: a seeded invalid card prints path, field and fix and exits non-zero,
// while a clean card exits 0. The verb is mounted on a fresh cobra root so
// root.go (a JMS-3 file outside this card's write roots) is untouched.
func TestValidateVerbExit(t *testing.T) {
	runVerb := func(t *testing.T, args ...string) (int, string, string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		root := &cobra.Command{Use: "james", SilenceErrors: true, SilenceUsage: true}
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		root.AddCommand(cmd.NewValidateVerb())
		root.SetArgs(args)
		err := root.Execute()
		return cmd.ExitCode(err), stdout.String(), stderr.String()
	}

	dir := t.TempDir()
	bad := write(t, dir, "aws-prod-01.md",
		strings.Replace(validCard, "rate_source: catalog", "rate_source: bogus", 1))
	before, err := os.ReadFile(bad)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("text findings and non-zero exit", func(t *testing.T) {
		code, stdout, stderr := runVerb(t, "validate", bad)
		if code != cmd.ExitFindings || code == cmd.ExitOK {
			t.Fatalf("exit = %d, want %d", code, cmd.ExitFindings)
		}
		for _, want := range []string{bad, "declared.rate_source", "enum_violation", "fix:"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("stdout %q does not contain %q", stdout, want)
			}
		}
		if stderr != "" {
			t.Errorf("stderr = %q, want empty", stderr)
		}
		after, err := os.ReadFile(bad)
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) {
			t.Fatal("validate rewrote the seeded card")
		}
	})

	t.Run("json envelope", func(t *testing.T) {
		code, stdout, _ := runVerb(t, "validate", "--json", bad)
		if code != cmd.ExitFindings {
			t.Fatalf("exit = %d, want %d", code, cmd.ExitFindings)
		}
		line := []byte(strings.TrimSuffix(stdout, "\n"))
		if err := output.CheckEnvelope(line, "validate"); err != nil {
			t.Fatalf("CheckEnvelope: %v (%s)", err, line)
		}
		_, fields, err := output.DecodeEnvelope(line)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := fields["findings"]; !ok {
			t.Fatalf("envelope has no findings member: %s", line)
		}
		if raw, ok := fields["error"]; !ok {
			t.Fatalf("envelope has no error member: %s", line)
		} else if err := output.ValidateFinding(raw); err != nil {
			t.Fatalf("error finding: %v", err)
		}
	})

	t.Run("clean card exits zero", func(t *testing.T) {
		clean := write(t, dir, "clean-01.md", strings.Replace(validCard, "id: aws-prod-01", "id: clean-01", 1))
		code, stdout, _ := runVerb(t, "validate", clean)
		if code != cmd.ExitOK {
			t.Fatalf("exit = %d, want 0 (stdout %q)", code, stdout)
		}
	})

	t.Run("no paths refuses with an envelope", func(t *testing.T) {
		code, stdout, stderr := runVerb(t, "validate", "--json")
		if code != cmd.ExitFindings {
			t.Fatalf("exit = %d, want %d", code, cmd.ExitFindings)
		}
		if stderr != "" {
			t.Errorf("stderr = %q, want empty", stderr)
		}
		if err := output.CheckEnvelope([]byte(strings.TrimSuffix(stdout, "\n")), "validate"); err != nil {
			t.Fatalf("CheckEnvelope: %v (%s)", err, stdout)
		}
		if !strings.Contains(stdout, "validate") {
			t.Errorf("refusal message %q does not name the verb", stdout)
		}
	})
}

// TestConfigAccountMustBeAProfileName is the JMS-68 config gate: an adapter
// account is a profile name, so a credential value is `secret_value_refused`
// and an aws value that cannot be a `--profile` slot is `profile_name_invalid`.
// Neither finding may echo the value.
func TestConfigAccountMustBeAProfileName(t *testing.T) {
	awsConfig := strings.Replace(validConfig, "  - name: ec2", "  - name: aws", 1)
	cases := []struct {
		name string
		body string
		code string
	}{
		{
			name: "credential value",
			body: strings.Replace(awsConfig, "account: prod-profile", "account: AKIAIOSFODNN7EXAMPLE", 1),
			code: "secret_value_refused",
		},
		{
			name: "aws name that cannot be a profile",
			body: strings.Replace(awsConfig, "account: prod-profile", `account: "kevin prod"`, 1),
			code: "profile_name_invalid",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := write(t, dir, "config.yaml", tc.body)
			findings := validate.File(path)
			if !hasCode(findings, tc.code) {
				t.Fatalf("codes = %v, want %q", codes(findings), tc.code)
			}
			if got := fieldOf(findings, tc.code); got != "adapters[0].account" {
				t.Errorf("field = %q, want adapters[0].account", got)
			}
			for _, f := range findings {
				if strings.Contains(f.Message+f.Fix, "AKIA") || strings.Contains(f.Message+f.Fix, "kevin prod") {
					t.Errorf("finding echoes the refused value: %+v", f)
				}
			}
		})
	}

	t.Run("configured aws profile is clean", func(t *testing.T) {
		dir := t.TempDir()
		path := write(t, dir, "config.yaml", awsConfig)
		if findings := validate.File(path); len(findings) != 0 {
			t.Fatalf("findings = %+v, want none", findings)
		}
	})
}

// TestPreflightObservationValidatesCleanly is the R41.5 half of the storage
// card: an applied --best-effort plan stamps `permissions` and appends one
// preflight observation. Neither is a field write, so validate accepts them;
// the observation carries a command, not an owner.
func TestPreflightObservationValidatesCleanly(t *testing.T) {
	// An applied --best-effort plan stamps `permissions` and appends one
	// preflight observation (R41.5). Neither is a field write, so validate
	// must accept them: the observation carries a command, not an owner.
	withEntry := strings.Replace(validCard, "change_log:", "permissions: unverified\nchange_log:", 1)
	withEntry = strings.Replace(withEntry, `    at: "2026-12-01T00:00:00Z"`,
		`    at: "2026-12-01T00:00:00Z"
  - field: permissions
    verb: preflight
    how: "aws --profile prod --region us-east-1 ec2 start-instances --dry-run"
    at: "2026-12-01T00:00:00Z"`, 1)

	dir := t.TempDir()
	path := write(t, dir, "aws-prod-01.md", withEntry)
	if findings := validate.File(path); len(findings) != 0 {
		t.Fatalf("findings = %+v, want none", findings)
	}

	// The entry is evidence: dropping its command is the one refusal.
	withoutHow := strings.Replace(withEntry, `    how: "aws --profile prod --region us-east-1 ec2 start-instances --dry-run"`, "", 1)
	path = write(t, dir, "aws-prod-01.md", withoutHow)
	found := false
	for _, f := range validate.File(path) {
		if f.Code == "missing_how" {
			found = true
		}
	}
	if !found {
		t.Fatal("a preflight entry without a command was accepted")
	}
}

// TestScopeStorageValidatesCleanly is the v1.3.0 compatibility half of the
// scope/incarnation storage card (JMS-77). A v1.2.1 card carries neither
// member and must still yield zero findings; a card that carries both must
// strict-decode and validate just as cleanly, because the two members are
// storage, not checks. The refusal for a missing scope belongs to the billed
// verbs (JMS-79), never to `validate`.
func TestScopeStorageValidatesCleanly(t *testing.T) {
	withScope := strings.Replace(validCard, "change_log:", `scope:
  account: prod-profile
  region: us-east-1
incarnations:
  - n: 1
    provider_id: i-123
  - n: 2
    provider_id: i-456
change_log:`, 1)

	cases := []struct {
		name string
		body string
	}{
		{"v1.2.1 card", validCard},
		{"card with scope and incarnations", withScope},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(validCard, "scope:") {
				t.Fatal("the v1.2.1 fixture gained a scope: the compatibility case would prove nothing")
			}
			dir := t.TempDir()
			path := write(t, dir, "aws-prod-01.md", tc.body)
			if findings := validate.File(path); len(findings) != 0 {
				t.Fatalf("findings = %+v, want none", findings)
			}
		})
	}
}

// TestBatchChangeEntrySplitsItsFieldList is R52/S16 §4 at the validate layer:
// a batch set appends ONE change entry whose field is a comma-separated list,
// so the ownership rule must judge each written field rather than the joined
// string. Without the split, the card james had just written failed its own
// validate with `unknown_field: set cannot write unknown field
// "storage_gb,volume_type"`.
func TestBatchChangeEntrySplitsItsFieldList(t *testing.T) {
	batch := strings.Replace(validCard, `  - field: state
    verb: observe`, `  - field: storage_gb,volume_type
    verb: set`, 1)
	if !strings.Contains(batch, "storage_gb,volume_type") {
		t.Fatal("fixture did not take the batch entry")
	}
	dir := t.TempDir()
	if findings := validate.File(write(t, dir, "aws-prod-01.md", batch)); len(findings) != 0 {
		t.Fatalf("a batch entry naming two owned fields reported %+v, want no findings", findings)
	}

	// One unknown name inside the list is still refused, and the finding names
	// that name, not the joined string.
	bad := strings.Replace(batch, "storage_gb,volume_type", "storage_gb,bogus_field", 1)
	badDir := t.TempDir()
	found := validate.File(write(t, badDir, "aws-prod-01.md", bad))
	if len(found) != 1 {
		t.Fatalf("findings = %+v, want exactly one", found)
	}
	if found[0].Code != "unknown_field" || found[0].Field != "change_log.bogus_field" {
		t.Fatalf("finding = %+v, want unknown_field on change_log.bogus_field", found[0])
	}
}
