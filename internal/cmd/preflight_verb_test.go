// File preflight_verb_test.go: R53/S17 §1-3 end to end through the cobra verb.
//
// Every case injects a fixture store and the recording fake prober, so no case
// starts aws, reads ~/.james or touches a credential. The only difference from
// the plan-gate tests is the card shape: these cards are DRAFTS, which is the
// shape `planFor` refuses before it ever reaches the probe (start.go:452).
package cmd

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// newDraftFixture is a card with no observed.provider_id: the shape that has
// never been launched, and the one the operator needed to ask about.
func newDraftFixture(t *testing.T) fixture {
	t.Helper()
	root := t.TempDir()
	name := "machines/jms-53-draft.yaml"
	if err := os.MkdirAll(filepath.Join(root, "machines"), 0o755); err != nil {
		t.Fatal(err)
	}
	card := model.Card{
		ID:      "jms-53-draft",
		Name:    "preflight-draft",
		Adapter: "aws",
		Scope:   &model.Scope{Account: scopedAccount, Region: scopedRegion},
		Declared: model.DeclaredFields{
			Purpose: "preflight a draft", LoginUser: "ubuntu", Port: 22,
			HourlyRate: "0.10", RateSource: "manual",
		},
		Observed: model.ObservedFields{State: "draft", Size: "t3.micro"},
	}
	writeCardFile(t, filepath.Join(root, filepath.FromSlash(name)), card, "draft card\n")
	return fixture{store: dirStore{root: root}, root: root, name: name, card: card}
}

// preflightFixtureDeps is the one injection point these cases share.
func preflightFixtureDeps(fx fixture, prober gates.Prober) PreflightDeps {
	return PreflightDeps{Store: fx.store, Prober: prober}
}

// preflightCmd silences cobra's own error/usage dump the way the root does, so
// a refusal is printed once by the shared printer and not as a usage block.
func preflightCmd(t *testing.T, deps PreflightDeps) *cobra.Command {
	t.Helper()
	cmd := NewPreflightVerb(deps)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	return cmd
}

// draftVerdictLines runs preflight in text mode and returns its lines.
func draftVerdictLines(t *testing.T, out string) []string {
	t.Helper()
	trimmed := strings.TrimSpace(out)
	if trimmed == "" {
		t.Fatal("preflight printed nothing")
	}
	return strings.Split(trimmed, "\n")
}

// TestPreflightDraftCardPrintsOneLinePerAction is R53.1: a draft card prints
// one line per required action carrying OK/MISSING/PARTIAL, the action and the
// scope, and every word comes from the plan vocabulary (R53.3).
func TestPreflightDraftCardPrintsOneLinePerAction(t *testing.T) {
	fx := newDraftFixture(t)
	prober := &preflightProber{denied: map[string]bool{"ec2:DescribeVolumes": true}}

	out, err := runCommand(preflightCmd(t, preflightFixtureDeps(fx, prober)), fx.name)
	if code := ExitCode(err); code != ExitOK {
		t.Fatalf("a PARTIAL-only run exited %d, want 0: %q (%v)", code, out, err)
	}
	lines := draftVerdictLines(t, out)
	if len(lines) != 3 {
		t.Fatalf("preflight printed %d lines, want one per required action:\n%s", len(lines), out)
	}
	wantActions := []string{"ec2:RunInstances", "ec2:DescribeInstances", "ec2:DescribeVolumes"}
	for i, line := range lines {
		for _, want := range []string{"create", wantActions[i], scopedAccount, scopedRegion} {
			if !strings.Contains(line, want) {
				t.Errorf("line %d = %q, does not name %q", i, line, want)
			}
		}
	}
	if !strings.Contains(lines[0], gates.VerdictOK) {
		t.Errorf("RunInstances line = %q, want OK", lines[0])
	}
	if !strings.Contains(lines[2], gates.VerdictPartial) || !strings.Contains(lines[2], gates.PolicyPartialCode) {
		t.Errorf("DescribeVolumes line = %q, want PARTIAL/%s", lines[2], gates.PolicyPartialCode)
	}
	// The draft is probed for its launch intent only, with no instance id.
	if len(prober.verbs) != 1 || prober.verbs[0] != "create" {
		t.Errorf("probed verbs = %v, want [create]", prober.verbs)
	}
	if prober.scopes[0].InstanceID != "" {
		t.Errorf("draft probe carried instance id %q", prober.scopes[0].InstanceID)
	}
	if planIDPattern.MatchString(out) || strings.Contains(out, "plan_id") {
		t.Errorf("preflight printed a plan id: %q", out)
	}
}

// TestPreflightExitFollowsMissing is R53.2: non-zero when any verdict is
// MISSING, zero when every verdict is OK or PARTIAL.
func TestPreflightExitFollowsMissing(t *testing.T) {
	for _, tc := range []struct {
		name   string
		denied map[string]bool
		want   int
	}{
		{"every permission held", nil, ExitOK},
		{"optional denied", map[string]bool{"ec2:DescribeVolumes": true}, ExitOK},
		{"required denied", map[string]bool{"ec2:RunInstances": true}, ExitFindings},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newDraftFixture(t)
			prober := &preflightProber{denied: tc.denied}
			out, err := runCommand(preflightCmd(t, preflightFixtureDeps(fx, prober)), fx.name)
			if code := ExitCode(err); code != tc.want {
				t.Fatalf("exit = %d, want %d; output %q", code, tc.want, out)
			}
			if tc.want == ExitFindings {
				if !strings.Contains(out, gates.VerdictMissing) || !strings.Contains(out, gates.PolicyMissingCode) {
					t.Errorf("a MISSING run does not carry MISSING/%s: %q", gates.PolicyMissingCode, out)
				}
			}
		})
	}
}

// TestPreflightWritesNothingAndMintsNoPlan is R53.4: the card file is
// byte-identical after the run (hash comparison), and no plan id exists.
func TestPreflightWritesNothingAndMintsNoPlan(t *testing.T) {
	fx := newDraftFixture(t)
	prober := &preflightProber{denied: map[string]bool{"ec2:RunInstances": true}}
	path := filepath.Join(fx.root, filepath.FromSlash(fx.name))

	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out, err := runCommand(preflightCmd(t, preflightFixtureDeps(fx, prober)), fx.name, "--json")
	if code := ExitCode(err); code != ExitFindings {
		t.Fatalf("exit = %d, want %d; output %q", code, ExitFindings, out)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprintf("%x", sha256.Sum256(before)) != fmt.Sprintf("%x", sha256.Sum256(after)) {
		t.Fatal("preflight changed the card; it must write no byte at all")
	}
	if strings.Contains(out, "plan_id") || strings.Contains(out, "expires_at") {
		t.Errorf("preflight minted plan state: %q", out)
	}
	// The card is still a draft: nothing recorded a permissions stamp (R41.5
	// leaves that to an applied plan).
	var card model.Card
	if _, findings := yamlio.Decode(fx.name, after, &card); len(findings) != 0 {
		t.Fatalf("card no longer decodes: %+v", findings)
	}
	if strings.TrimSpace(card.Permissions) != "" {
		t.Errorf("preflight stamped permissions %q", card.Permissions)
	}
}

// TestPreflightJSONCarriesTheSameVerdicts is R53.5: --json emits one envelope
// whose verdicts are the same rows the text surface prints.
func TestPreflightJSONCarriesTheSameVerdicts(t *testing.T) {
	fx := newDraftFixture(t)
	prober := &preflightProber{denied: map[string]bool{"ec2:DescribeVolumes": true}}

	text, err := runCommand(preflightCmd(t, preflightFixtureDeps(fx, prober)), fx.name)
	if code := ExitCode(err); code != ExitOK {
		t.Fatalf("text run exit = %d: %q", code, text)
	}
	raw, err := runCommand(preflightCmd(t, preflightFixtureDeps(fx, prober)), fx.name, "--json")
	if code := ExitCode(err); code != ExitOK {
		t.Fatalf("json run exit = %d: %q", code, raw)
	}
	if strings.Count(strings.TrimSpace(raw), "\n") != 0 {
		t.Fatalf("--json printed more than one envelope: %q", raw)
	}
	var env struct {
		Schema   int                      `json:"schema"`
		Command  string                   `json:"command"`
		OK       bool                     `json:"ok"`
		Card     string                   `json:"card"`
		Adapter  string                   `json:"adapter"`
		Verdicts []gates.PreflightVerdict `json:"verdicts"`
	}
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		t.Fatalf("decode envelope: %v; raw=%q", err, raw)
	}
	if env.Schema != 1 || env.Command != "preflight" || !env.OK {
		t.Fatalf("envelope = %+v, want schema 1, command preflight, ok true", env)
	}
	if env.Card != "jms-53-draft" || env.Adapter != "aws" {
		t.Errorf("envelope card/adapter = %q/%q", env.Card, env.Adapter)
	}
	if len(env.Verdicts) != 3 {
		t.Fatalf("verdicts = %+v, want 3", env.Verdicts)
	}
	for i, want := range []string{"ec2:RunInstances", "ec2:DescribeInstances", "ec2:DescribeVolumes"} {
		if env.Verdicts[i].Action != want || env.Verdicts[i].Verb != "create" {
			t.Errorf("verdict %d = %+v, want create/%s", i, env.Verdicts[i], want)
		}
	}
	if env.Verdicts[2].Verdict != gates.VerdictPartial || env.Verdicts[2].Code != gates.PolicyPartialCode {
		t.Errorf("DescribeVolumes verdict = %+v, want PARTIAL/%s", env.Verdicts[2], gates.PolicyPartialCode)
	}
	// The text surface prints exactly these rows.
	for _, verdict := range env.Verdicts {
		if !strings.Contains(text, verdict.Action) || !strings.Contains(text, verdict.Verdict) {
			t.Errorf("text surface lost verdict %+v: %q", verdict, text)
		}
	}
}

// TestPreflightUsageIsExitTwo is S17 §2's usage class, on both surfaces.
func TestPreflightUsageIsExitTwo(t *testing.T) {
	fx := newDraftFixture(t)
	verb := preflightCmd(t, preflightFixtureDeps(fx, &preflightProber{}))

	out, err := runCommand(verb, "--json")
	if code := ExitCode(err); code != ExitUsage {
		t.Fatalf("no-card --json exit = %d, want %d: %q", code, ExitUsage, out)
	}
	var env struct {
		Command string `json:"command"`
		OK      bool   `json:"ok"`
		Error   struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("usage envelope: %v; raw=%q", err, out)
	}
	if env.Command != "preflight" || env.OK || env.Error.Code != "usage" {
		t.Fatalf("usage envelope = %+v", env)
	}

	out, err = runCommand(preflightCmd(t, preflightFixtureDeps(fx, &preflightProber{})))
	if code := ExitCode(err); code != ExitUsage {
		t.Fatalf("no-card text exit = %d, want %d: %q", code, ExitUsage, out)
	}
}

// TestPreflightBoundCardProbesItsNextVerb proves the other half of the shape
// ruling: a bound card is probed for the verb its state makes next, and the
// probe carries the instance the verb would act on.
func TestPreflightBoundCardProbesItsNextVerb(t *testing.T) {
	fx := newPreflightFixture(t, "stopped")
	prober := &preflightProber{}
	out, err := runCommand(preflightCmd(t, preflightFixtureDeps(fx, prober)), fx.name)
	if code := ExitCode(err); code != ExitOK {
		t.Fatalf("exit = %d: %q", code, out)
	}
	if len(prober.verbs) != 1 || prober.verbs[0] != "start" {
		t.Fatalf("probed verbs = %v, want [start]", prober.verbs)
	}
	if prober.scopes[0].InstanceID != "i-0123456789abcdef0" {
		t.Errorf("probe scope instance = %q", prober.scopes[0].InstanceID)
	}
	lines := draftVerdictLines(t, out)
	if len(lines) != 3 {
		t.Fatalf("start prints %d lines, want 3:\n%s", len(lines), out)
	}
	if !strings.Contains(lines[0], "ec2:StartInstances") || !strings.Contains(lines[0], gates.VerdictOK) {
		t.Errorf("first line = %q, want ec2:StartInstances OK", lines[0])
	}
}

// TestPreflightVocabularyIsThePlanVocabulary is R53.3: the codes preflight
// prints are the ones plan produces. A full run emits only POLICY.MISSING and
// POLICY.PARTIAL (OK carries none), and the third code in that vocabulary,
// CAPABILITY.NOT_SUPPORTED, is exactly what plan refuses `create` with.
func TestPreflightVocabularyIsThePlanVocabulary(t *testing.T) {
	fx := newDraftFixture(t)
	prober := &preflightProber{denied: map[string]bool{
		"ec2:RunInstances":    true,
		"ec2:DescribeVolumes": true,
	}}
	raw, err := runCommand(preflightCmd(t, preflightFixtureDeps(fx, prober)), fx.name, "--json")
	if code := ExitCode(err); code != ExitFindings {
		t.Fatalf("exit = %d: %q", code, raw)
	}
	var env struct {
		Verdicts []gates.PreflightVerdict `json:"verdicts"`
	}
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	allowed := map[string]bool{
		"":                      true,
		gates.PolicyMissingCode: true,
		gates.PolicyPartialCode: true,
	}
	sawMissing, sawPartial := false, false
	for _, verdict := range env.Verdicts {
		if !allowed[verdict.Code] {
			t.Errorf("verdict %+v carries code %q, which plan never produces", verdict, verdict.Code)
		}
		switch verdict.Code {
		case gates.PolicyMissingCode:
			sawMissing = true
		case gates.PolicyPartialCode:
			sawPartial = true
		}
	}
	if !sawMissing || !sawPartial {
		t.Errorf("codes seen = %+v, want both POLICY.MISSING and POLICY.PARTIAL", env.Verdicts)
	}

	// The third code is the plan gate's own refusal for the same verb.
	deps := preflightDeps(fx, &recordingSink{}, &testAdapter{facts: testFacts()}, prober)
	out, err := runCommand(newPlanVerbWith(deps), "create", fx.name)
	if err == nil {
		t.Fatalf("plan create was accepted: %q", out)
	}
	if code := preflightRefusalCode(t, err); code != gates.CapabilityNotSupportedCode {
		t.Errorf("plan create code = %q, want %q", code, gates.CapabilityNotSupportedCode)
	}
}

// TestPreflightRefusesWithoutScope keeps the probe honest: a card that cannot
// say where it lives refuses instead of probing the adapter default.
func TestPreflightRefusesWithoutScope(t *testing.T) {
	fx := newDraftFixture(t)
	fx.card.Scope = nil
	writeCardFile(t, filepath.Join(fx.root, filepath.FromSlash(fx.name)), fx.card, "draft card\n")

	prober := &preflightProber{}
	_, err := runCommand(preflightCmd(t, preflightFixtureDeps(fx, prober)), fx.name)
	if err == nil {
		t.Fatal("a scopeless draft was probed")
	}
	if code := preflightRefusalCode(t, err); code != adapter.ProviderScopeMissingCode {
		t.Errorf("code = %q, want %q", code, adapter.ProviderScopeMissingCode)
	}
	if prober.calls != 0 {
		t.Errorf("a scopeless card made %d probe call(s)", prober.calls)
	}
}
