package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
)

// draftCardYAML is the card `new --adapter aws --region us-east-1` writes: no
// observed facts at all, a creation scope, and no provider id. It is the shape
// R51 is about.
const draftCardYAML = `---
id: aws-draft-1
name: draft one
adapter: aws
declared:
  purpose: draft
  notes: ""
  keep: true
  key_pointer: ""
  login_user: ubuntu
  port: 22
  route: ""
  hourly_rate: "0.10"
  monthly_rate: ""
  rate_source: manual
  desired_build: ""
observed:
  state: ""
  address: ""
  size: ""
  specs: ""
  running_build: ""
  provider_id: ""
scope:
  account: default
  region: us-east-1
change_log: []
---
`

// draftReadDeps writes the draft card into a throwaway store and returns read
// deps whose clock stands after the freshness window, so a bound card with no
// observation is unambiguously stale while a draft must not be.
func draftReadDeps(t *testing.T) (ReadDeps, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, ".james")
	dir := filepath.Join(root, "machines")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create store: %v", err)
	}
	path := filepath.Join(dir, "aws-draft-1.yaml")
	if err := os.WriteFile(path, []byte(draftCardYAML), 0o600); err != nil {
		t.Fatalf("write card: %v", err)
	}
	return ReadDeps{
		Store:  dirReadStore{root: root},
		Now:    func() time.Time { return time.Now().Add(72 * time.Hour) },
		MaxAge: 24 * time.Hour,
	}, path
}

// listDraftRows runs `list --json` and returns the emitted rows.
func listDraftRows(t *testing.T, deps ReadDeps) []listRow {
	t.Helper()
	verb := NewListVerb(deps)
	var out bytes.Buffer
	verb.SetOut(&out)
	verb.SetArgs([]string{"--json"})
	if err := verb.Execute(); err != nil {
		t.Fatalf("list --json: %v; stdout=%q", err, out.String())
	}
	_, fields, err := output.DecodeEnvelope(out.Bytes())
	if err != nil {
		t.Fatalf("decode list envelope: %v; stdout=%q", err, out.String())
	}
	var rows []listRow
	if err := json.Unmarshal(fields["cards"], &rows); err != nil {
		t.Fatalf("decode list cards: %v; raw=%s", err, fields["cards"])
	}
	return rows
}

// runDraftStatus runs `status` with the injected probe seam and returns text.
func runDraftStatus(t *testing.T, deps ReadDeps, args ...string) (string, string) {
	t.Helper()
	verb := NewStatusVerbWithRunner(deps, &watchFakeRunner{})
	var out, errOut bytes.Buffer
	verb.SetOut(&out)
	verb.SetErr(&errOut)
	verb.SetArgs(args)
	err := verb.Execute()
	if err != nil {
		if _, ok := err.(*readExit); !ok {
			t.Fatalf("status: %v; stdout=%q", err, out.String())
		}
	}
	return out.String(), errOut.String()
}

// TestDraftRendersInListShowAndStatus is R51.1/R51.2/R51.5 on the three read
// surfaces: state draft, not stale, no derived finding, and the missing launch
// inputs named once.
func TestDraftRendersInListShowAndStatus(t *testing.T) {
	deps, _ := draftReadDeps(t)

	rows := listDraftRows(t, deps)
	if len(rows) != 1 {
		t.Fatalf("list rows = %d, want 1", len(rows))
	}
	if rows[0].State != model.StateDraft {
		t.Fatalf("list state = %q, want %q", rows[0].State, model.StateDraft)
	}
	if rows[0].Stale {
		t.Fatal("list marked a draft stale; a draft has no observation to age")
	}

	listText := NewListVerb(deps)
	var listOut bytes.Buffer
	listText.SetOut(&listOut)
	listText.SetArgs(nil)
	if err := listText.Execute(); err != nil {
		t.Fatalf("list: %v; stdout=%q", err, listOut.String())
	}
	if !strings.Contains(listOut.String(), "state=draft") || !strings.Contains(listOut.String(), "stale=false") {
		t.Fatalf("list text = %q, want state=draft and stale=false", listOut.String())
	}

	show := NewShowVerbWithRunner(deps, &watchFakeRunner{})
	var showOut bytes.Buffer
	show.SetOut(&showOut)
	show.SetArgs([]string{"aws-draft-1"})
	if err := show.Execute(); err != nil {
		if _, ok := err.(*readExit); !ok {
			t.Fatalf("show: %v; stdout=%q", err, showOut.String())
		}
	}
	text := showOut.String()
	if !strings.Contains(text, "state: draft") {
		t.Fatalf("show text = %q, want state: draft", text)
	}
	if !strings.Contains(text, "liveness: UNKNOWN\nfreshness: UNKNOWN\nservices: UNKNOWN\n") {
		t.Fatalf("show text = %q, want the three UNKNOWN values", text)
	}
	if !strings.Contains(text, "next: draft:") {
		t.Fatalf("show text = %q, want the draft advice", text)
	}
	if strings.Contains(text, "watch_not_configured") || strings.Contains(text, "liveness_unknown_state") {
		t.Fatalf("show fabricated a derived finding for a draft: %q", text)
	}

	statusText, _ := runDraftStatus(t, deps)
	if !strings.Contains(statusText, "state draft: 1") {
		t.Fatalf("status text = %q, want one draft counted", statusText)
	}
	if !strings.Contains(statusText, "draft: aws-draft-1  missing: size, key_pointer") {
		t.Fatalf("status text = %q, want the missing launch input line", statusText)
	}
	if !strings.Contains(statusText, "stale: \n") {
		t.Fatalf("status text = %q, want zero stale cards", statusText)
	}
	if strings.Contains(statusText, "watch_not_configured") || strings.Contains(statusText, "liveness_unknown_state") {
		t.Fatalf("status fabricated a derived finding for a draft: %q", statusText)
	}
	if !strings.Contains(statusText, "next: draft:") {
		t.Fatalf("status text = %q, want the draft advice", statusText)
	}

	jsonText, _ := runDraftStatus(t, deps, "--json")
	_, fields, err := output.DecodeEnvelope([]byte(jsonText))
	if err != nil {
		t.Fatalf("decode status envelope: %v; stdout=%q", err, jsonText)
	}
	var stale []string
	if err := json.Unmarshal(fields["stale"], &stale); err != nil || len(stale) != 0 {
		t.Fatalf("status stale = %s, want zero cards (err=%v)", fields["stale"], err)
	}
	var derivedFindings []model.Finding
	if err := json.Unmarshal(fields["derived_findings"], &derivedFindings); err != nil || len(derivedFindings) != 0 {
		t.Fatalf("status derived_findings = %s, want none (err=%v)", fields["derived_findings"], err)
	}
	var derived []derivedJSON
	if err := json.Unmarshal(fields["derived"], &derived); err != nil || len(derived) != 1 {
		t.Fatalf("status derived = %s, want one row (err=%v)", fields["derived"], err)
	}
	if derived[0].Liveness != "UNKNOWN" || derived[0].Freshness != "UNKNOWN" ||
		len(derived[0].ServiceSet) != 1 || derived[0].ServiceSet[0] != "UNKNOWN" {
		t.Fatalf("status derived row = %+v, want three UNKNOWN values", derived[0])
	}
	var counts []struct {
		State string `json:"state"`
		Count int    `json:"count"`
	}
	if err := json.Unmarshal(fields["counts"], &counts); err != nil || len(counts) != 1 ||
		counts[0].State != model.StateDraft || counts[0].Count != 1 {
		t.Fatalf("status counts = %s, want one draft (err=%v)", fields["counts"], err)
	}

	// The per-card wire surface renders the same draft state and the same
	// advice, so a script reading `status --by-card` is not sent to observe.
	byCardText, _ := runDraftStatus(t, deps, "--json", "--by-card")
	_, byCardFields, err := output.DecodeEnvelope([]byte(byCardText))
	if err != nil {
		t.Fatalf("decode status by-card envelope: %v; stdout=%q", err, byCardText)
	}
	var byCard []statusByCardRow
	if err := json.Unmarshal(byCardFields["cards"], &byCard); err != nil || len(byCard) != 1 {
		t.Fatalf("status by-card rows = %s, want one (err=%v)", byCardFields["cards"], err)
	}
	if byCard[0].State != model.StateDraft || byCard[0].Stale {
		t.Fatalf("by-card row = %+v, want a non-stale draft", byCard[0])
	}
	if byCard[0].Next.Code != draftActionCode {
		t.Fatalf("by-card next = %+v, want the draft advice", byCard[0].Next)
	}
}

// TestDraftNextNamesLaunchOrBind is R51.3: `next` advises launching or binding
// the machine and never the stale-observation step.
func TestDraftNextNamesLaunchOrBind(t *testing.T) {
	deps, _ := draftReadDeps(t)
	verb := NewNextVerb(deps)
	var out bytes.Buffer
	verb.SetOut(&out)
	verb.SetArgs(nil)
	if err := verb.Execute(); err != nil {
		t.Fatalf("next: %v; stdout=%q", err, out.String())
	}
	text := out.String()
	if !strings.Contains(text, "next: "+draftActionCode) {
		t.Fatalf("next = %q, want the draft action", text)
	}
	if !strings.Contains(text, "launch") || !strings.Contains(text, "james adopt") {
		t.Fatalf("next = %q, want the launch and binding steps", text)
	}
	if strings.Contains(text, "last observation") || strings.Contains(text, "no longer stale") {
		t.Fatalf("next sent a draft to the stale-observation step: %q", text)
	}

	jsonVerb := NewNextVerb(deps)
	var jsonOut bytes.Buffer
	jsonVerb.SetOut(&jsonOut)
	jsonVerb.SetArgs([]string{"--json"})
	if err := jsonVerb.Execute(); err != nil {
		t.Fatalf("next --json: %v; stdout=%q", err, jsonOut.String())
	}
	_, fields, err := output.DecodeEnvelope(jsonOut.Bytes())
	if err != nil {
		t.Fatalf("decode next envelope: %v; stdout=%q", err, jsonOut.String())
	}
	var action struct {
		Code  string   `json:"code"`
		Files []string `json:"files"`
	}
	if err := json.Unmarshal(fields["action"], &action); err != nil {
		t.Fatalf("decode next action: %v; raw=%s", err, fields["action"])
	}
	if action.Code != draftActionCode {
		t.Fatalf("next action code = %q, want %q", action.Code, draftActionCode)
	}
	if len(action.Files) != 1 || action.Files[0] != "machines/aws-draft-1.yaml" {
		t.Fatalf("next files = %v, want the draft's path", action.Files)
	}
}

// TestBindingProviderIDFlipsDraftInTheSameRun is R51.4: writing the id with
// `observe` is enough; the very next read of the same store applies the bound
// rules, with no second run and no cached state.
func TestBindingProviderIDFlipsDraftInTheSameRun(t *testing.T) {
	deps, path := draftReadDeps(t)
	before := listDraftRows(t, deps)
	if len(before) != 1 || before[0].State != model.StateDraft || before[0].Stale {
		t.Fatalf("before binding, list = %+v, want one non-stale draft", before)
	}

	stdout, stderr, code := runObserveStore(t, "machines/aws-draft-1.yaml",
		"provider_id=i-0123456789abcdef0", "--how", "aws ec2 describe-instances")
	if code != ExitOK {
		t.Fatalf("observe: exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}

	after := listDraftRows(t, deps)
	if len(after) != 1 {
		t.Fatalf("after binding, list rows = %d, want 1", len(after))
	}
	if after[0].State == model.StateDraft {
		t.Fatalf("after binding, list state = %q, want the bound rules", after[0].State)
	}
	if !after[0].Stale {
		t.Fatalf("after binding, list stale = false; a bound card with no fresh observation must be stale: %+v", after[0])
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read card: %v", err)
	}
	if !strings.Contains(string(data), "provider_id: i-0123456789abcdef0") {
		t.Fatalf("card does not carry the bound id: %q", data)
	}
}

// TestDraftLineStatesTheImageSeparately is the R51.2/R57 seam: the draft row
// used to say "launch inputs are complete" for a card `new` refused because no
// image was recorded. It now states the image on its own, so the two surfaces
// cannot contradict each other.
func TestDraftLineStatesTheImageSeparately(t *testing.T) {
	entry := draftEntry{Card: model.Card{ID: "aws-draft-9", Adapter: "aws"}}

	missing := draftLine(entry, false)
	if strings.Contains(missing, "complete") {
		t.Fatalf("draft line %q still claims completeness without checking the image", missing)
	}
	if !strings.Contains(missing, "image: not recorded") {
		t.Fatalf("draft line %q does not name the unrecorded image", missing)
	}
	if !strings.Contains(missing, "catalog set-image") {
		t.Fatalf("draft line %q does not name the verb that records one", missing)
	}

	recorded := draftLine(entry, true)
	if !strings.Contains(recorded, "image: recorded") {
		t.Fatalf("draft line %q does not report a recorded image", recorded)
	}
}
