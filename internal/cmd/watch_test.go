package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/runner"
	"github.com/algoboy-kevin/go-james/internal/status"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// watchFakeRunner is an in-memory process seam: it records every invocation
// and returns canned results, so no watch test starts a process.
type watchFakeRunner struct {
	results []runner.Result
	err     error
	calls   []runner.Invocation
}

func (f *watchFakeRunner) Run(_ context.Context, inv runner.Invocation) (runner.Result, error) {
	f.calls = append(f.calls, inv)
	if f.err != nil {
		return runner.Result{}, f.err
	}
	if len(f.calls) <= len(f.results) {
		return f.results[len(f.calls)-1], nil
	}
	return runner.Result{}, nil
}

const watchCardYAML = `---
id: web-1
name: web-1
adapter: aws
declared:
  purpose: test
  notes: ""
  keep: true
  key_pointer: ""
  login_user: ubuntu
  port: 22
  route: ""
  hourly_rate: "0.10"
  monthly_rate: ""
  rate_source: manual
  desired_build: v1
observed:
  state: active
  address: 10.0.0.8
  size: ""
  specs: ""
  running_build: v1
  provider_id: i-fixture
watch:
  paths:
    - /srv/app
  processes:
    - nginx
  services:
    - nginx
  freshness: 30m
change_log: []
---
`

const watchNow = int64(1_700_003_600)

type watchMemStore struct {
	files map[string][]byte
}

func (s watchMemStore) List() ([]string, error) {
	out := make([]string, 0, len(s.files))
	for name := range s.files {
		out = append(out, name)
	}
	return out, nil
}

func (s watchMemStore) Read(name string) ([]byte, error) {
	return s.files[name], nil
}

func writeWatchFixture(t *testing.T, name, text string) (string, []byte) {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	data := []byte(text)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write fixture %s: %v", name, err)
	}
	return path, data
}

func watchDeps(data []byte) ReadDeps {
	return ReadDeps{
		Store: watchMemStore{files: map[string][]byte{"machines/web-1.yaml": data}},
		Now:   func() time.Time { return time.Unix(watchNow, 0) },
	}
}

func cannedWatchRunner() *watchFakeRunner {
	return &watchFakeRunner{results: []runner.Result{
		{Stdout: []byte("1 nginx -g daemon off\n2 sshd\n")},
		{Stdout: []byte("1700001800\n")}, // exactly 30m before watchNow
	}}
}

func runWatchStatus(t *testing.T, deps ReadDeps, fake *watchFakeRunner, args ...string) (string, error) {
	t.Helper()
	cmd := NewStatusVerbWithRunner(deps, fake)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs(append([]string{"--json"}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func runWatchStatusText(t *testing.T, deps ReadDeps, fake *watchFakeRunner) string {
	t.Helper()
	cmd := NewStatusVerbWithRunner(deps, fake)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs(nil)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("status text: %v; stdout=%q", err, out.String())
	}
	return out.String()
}

func derivedCodesFromStatus(t *testing.T, stdout string) []string {
	t.Helper()
	_, fields, err := output.DecodeEnvelope([]byte(stdout))
	if err != nil {
		t.Fatalf("decode status envelope: %v; stdout=%q", err, stdout)
	}
	var findings []model.Finding
	if err := json.Unmarshal(fields["derived_findings"], &findings); err != nil {
		t.Fatalf("decode derived findings: %v; raw=%s", err, fields["derived_findings"])
	}
	codes := make([]string, 0, len(findings))
	for _, f := range findings {
		codes = append(codes, f.Code)
	}
	return codes
}

func hasCode(codes []string, want string) bool {
	for _, code := range codes {
		if code == want {
			return true
		}
	}
	return false
}

// TestR22StatusComputesFromProbes covers R22.1-R22.3 through the verb: argv
// goes through the process seam and the derived section is computed on read.
func TestR22StatusComputesFromProbes(t *testing.T) {
	fake := cannedWatchRunner()
	stdout, err := runWatchStatus(t, watchDeps([]byte(watchCardYAML)), fake)
	if err != nil {
		t.Fatalf("status: %v; stdout=%q", err, stdout)
	}
	derivedCodes := derivedCodesFromStatus(t, stdout)
	if len(derivedCodes) != 0 {
		t.Fatalf("derived_findings = %q, want no findings for a fresh watched card", derivedCodes)
	}
	text := runWatchStatusText(t, watchDeps([]byte(watchCardYAML)), cannedWatchRunner())
	if !strings.Contains(text, "liveness=live freshness=fresh services=nginx") {
		t.Fatalf("text status did not render the derived section: %q", text)
	}
	if len(fake.calls) != 2 {
		t.Fatalf("probe calls = %d, want a ps probe and one stat probe", len(fake.calls))
	}
	for _, call := range fake.calls {
		if call.Program != "ssh" || call.Timeout != watchProbeTimeout {
			t.Errorf("call = %+v, want a bounded ssh invocation", call)
		}
		for _, arg := range call.Args {
			if strings.ContainsAny(arg, ";|&$`") {
				t.Errorf("probe argv carries shell syntax: %q", arg)
			}
		}
	}
}

// TestR22DeniedProbeMutatesNothing is R22.4 at the verb boundary: a denied
// source renders UNKNOWN with the stable code and leaves card bytes untouched.
func TestR22DeniedProbeMutatesNothing(t *testing.T) {
	data := []byte(watchCardYAML)
	deps := watchDeps(data)
	fake := &watchFakeRunner{err: errors.New("watch-sentinel-denied")}
	stdout, err := runWatchStatus(t, deps, fake)
	if err != nil {
		t.Fatalf("status with denied probe: %v; stdout=%q", err, stdout)
	}
	codes := derivedCodesFromStatus(t, stdout)
	if !hasCode(codes, status.CodeProbeDenied) {
		t.Fatalf("derived_findings = %q, want %s", codes, status.CodeProbeDenied)
	}
	text := runWatchStatusText(t, deps, &watchFakeRunner{err: errors.New("watch-sentinel-denied")})
	if !strings.Contains(text, "liveness=live freshness=UNKNOWN services=UNKNOWN") {
		t.Fatalf("denied text = %q, want live and two UNKNOWN values", text)
	}
	if got := deps.Store.(watchMemStore).files["machines/web-1.yaml"]; !bytes.Equal(got, data) {
		t.Fatalf("card bytes changed after denied probe: %q", got)
	}
}

// TestR22ShowRendersDerived checks the second read surface, including the
// derived section selector and the JSON envelope.
func TestR22ShowRendersDerived(t *testing.T) {
	cmd := NewShowVerbWithRunner(watchDeps([]byte(watchCardYAML)), cannedWatchRunner())
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"web-1", "--json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("show: %v; stdout=%q", err, out.String())
	}
	_, fields, err := output.DecodeEnvelope(out.Bytes())
	if err != nil {
		t.Fatalf("show envelope: %v", err)
	}
	var findings []model.Finding
	if err := json.Unmarshal(fields["findings"], &findings); err != nil {
		t.Fatalf("show findings: %v; raw=%s", err, fields["findings"])
	}
	if len(findings) != 0 {
		t.Fatalf("show findings for a fresh watched card = %+v, want none", findings)
	}

	var detail bytes.Buffer
	detailCmd := NewShowVerbWithRunner(watchDeps([]byte(watchCardYAML)), cannedWatchRunner())
	detailCmd.SetOut(&detail)
	detailCmd.SetArgs([]string{"web-1"})
	if err := detailCmd.Execute(); err != nil {
		t.Fatalf("show detail: %v", err)
	}
	if !strings.Contains(detail.String(), "liveness: live\nfreshness: fresh\nservices: nginx") {
		t.Fatalf("show detail did not render the derived section: %q", detail.String())
	}

	var section bytes.Buffer
	sectionCmd := NewShowVerbWithRunner(watchDeps([]byte(watchCardYAML)), cannedWatchRunner())
	sectionCmd.SetOut(&section)
	sectionCmd.SetArgs([]string{"web-1", "--section", "derived"})
	if err := sectionCmd.Execute(); err != nil {
		t.Fatalf("show --section derived: %v", err)
	}
	if !strings.Contains(section.String(), "liveness: live") || !strings.Contains(section.String(), "freshness: fresh") {
		t.Fatalf("derived section = %q", section.String())
	}
}

// TestR22SetRefusesDerived is R22.5: set refuses every derived name with the
// stable code before it reads or writes the card.
func TestR22SetRefusesDerived(t *testing.T) {
	path, original := writeWatchFixture(t, "web-1.yaml", watchCardYAML)
	for _, name := range model.R22DerivedFields() {
		_, _, code := runSet(t, path, name+"=live")
		if code != 1 {
			t.Errorf("set %s exit = %d, want 1", name, code)
		}
	}
	cmd := NewSetVerb()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{path, "liveness=live"})
	if err := cmd.Execute(); err == nil || refusalCode(err) != model.DerivedTypedCode {
		t.Fatalf("set liveness refusal = %v (%q), want %s", err, refusalCode(err), model.DerivedTypedCode)
	}
	if got := mustReadCard(t, path); !bytes.Equal(got, original) {
		t.Fatalf("set wrote a derived value: %q", got)
	}
}

// TestR22ValidateRefusesTypedDerived proves a hand-edited card cannot hide a
// derived value from validate, even though strict YAML decoding rejects it.
func TestR22ValidateRefusesTypedDerived(t *testing.T) {
	path, _ := writeWatchFixture(t, "web-1.yaml",
		strings.Replace(watchCardYAML, "id: web-1", "id: web-1\nliveness: live", 1))
	var out bytes.Buffer
	cmd := NewValidateVerb()
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--json", path})
	_ = cmd.Execute()
	_, fields, err := output.DecodeEnvelope(out.Bytes())
	if err != nil {
		t.Fatalf("validate envelope: %v; stdout=%q", err, out.String())
	}
	var findings []struct {
		Code  string `json:"code"`
		Field string `json:"field"`
	}
	if err := json.Unmarshal(fields["findings"], &findings); err != nil {
		t.Fatalf("validate findings: %v; raw=%s", err, fields["findings"])
	}
	found := false
	for _, f := range findings {
		if f.Code == model.DerivedTypedCode && f.Field == "liveness" {
			found = true
		}
	}
	if !found {
		t.Fatalf("validate findings = %+v, want %s at liveness", findings, model.DerivedTypedCode)
	}
}

// TestR22SchemaRoundTripNewSetStatus is the card's round-trip gate: a card
// created by new and changed by set keeps its watch block through encode,
// decode and a status read that mutates nothing.
func TestR22SchemaRoundTripNewSetStatus(t *testing.T) {
	store := newTestStore(t)
	_, _, err, plans := runNew(t, store, "--adapter", "aws", "prod web")
	if err != nil || len(plans) != 1 {
		t.Fatalf("new: err=%v plans=%d", err, len(plans))
	}
	path := plans[0].Path
	_, _, code := runSet(t, path, "purpose=round trip")
	if code != 0 {
		t.Fatalf("set purpose exit = %d, want 0", code)
	}
	data := mustReadCard(t, path)
	body, strict := yamlio.Decode(path, data, &model.Card{})
	if len(strict) != 0 {
		t.Fatalf("decode after set: %+v", strict)
	}
	var card model.Card
	if _, strict := yamlio.Decode(path, data, &card); len(strict) != 0 {
		t.Fatalf("decode card: %+v", strict)
	}
	card.Observed.Address = "10.0.0.8"
	card.Observed.ProviderID = "i-fixture"
	card.Declared.LoginUser = "ubuntu"
	card.Declared.Port = 22
	card.Watch = &model.WatchConfig{
		Paths: []string{"/srv/app"}, Processes: []string{"nginx"},
		Services: []string{"nginx"}, Freshness: "30m",
	}
	front, err := yaml.Marshal(&card)
	if err != nil {
		t.Fatalf("marshal card: %v", err)
	}
	updated := append(append([]byte("---\n"), front...), append([]byte("---\n"), body...)...)
	if err := os.WriteFile(path, updated, 0o644); err != nil {
		t.Fatalf("write watch block: %v", err)
	}
	before := mustReadCard(t, path)

	statusText := runWatchStatusText(t, ReadDeps{
		Store: watchMemStore{files: map[string][]byte{"machines/" + filepath.Base(path): before}},
		Now:   func() time.Time { return time.Unix(watchNow, 0) },
	}, cannedWatchRunner())
	if !strings.Contains(statusText, "freshness=fresh services=nginx") {
		t.Fatalf("status after round trip = %q, want freshness=fresh services=nginx", statusText)
	}
	if got := mustReadCard(t, path); !bytes.Equal(got, before) {
		t.Fatalf("status changed the card bytes")
	}
	var reloaded model.Card
	if _, strict := yamlio.Decode(path, before, &reloaded); len(strict) != 0 {
		t.Fatalf("re-decode after status: %+v", strict)
	}
	if !reflect.DeepEqual(reloaded.Watch, card.Watch) {
		t.Fatalf("watch block changed: %+v, want %+v", reloaded.Watch, card.Watch)
	}
}
