package cmd_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/algoboy-kevin/go-james/internal/cmd"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/status"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// These tests are the R38 evidence: every one drives a real verb (the root
// command or the check verb with an injected store) over a throwaway store, so
// a passing line names the verb's own behaviour rather than a helper's.

// observeWorkload runs one workload observation through the front door and
// fails the test unless the verb exits clean. The card is named the way the
// first-class seedCard test creates it, so HOME decides which store is read.
func observeWorkload(t *testing.T, assignment string) {
	t.Helper()
	code, stdout, stderr := frontDoor(t, "observe", "aws-probe-one-1", assignment, "--how", frontDoorHow)
	if code != cmd.ExitOK {
		t.Fatalf("observe %s: exit=%d stdout=%q stderr=%q", assignment, code, stdout, stderr)
	}
}

// setRef names a seeded card the way the verbs take it: a store-relative
// reference, never the fixture's host path (R49/S14 §2).
func setRef(path string) string { return "machines/" + filepath.Base(path) }

// setDeclared runs one declared write through the front door and fails the
// test unless the verb exits clean. The fixture's absolute card path is named
// as the store-relative reference the verb accepts (R49/S14 §2): the CLI never
// takes a host path.
func setDeclared(t *testing.T, path, assignment string) {
	t.Helper()
	code, stdout, stderr := frontDoor(t, "set", setRef(path), assignment)
	if code != cmd.ExitOK {
		t.Fatalf("set %s: exit=%d stdout=%q stderr=%q", assignment, code, stdout, stderr)
	}
}

// TestObserveWritesOneWorkloadEntry is R38.1: `observe <card>
// workloads.<name>=<version>` writes or replaces that one entry and leaves the
// other entries and their order untouched.
func TestObserveWritesOneWorkloadEntry(t *testing.T) {
	path := seedCard(t)
	for _, assignment := range []string{
		"workloads.gms=v0.1.2-dev-aff9ff8",
		"workloads.gmd=v0.3.1",
		"workloads.grafana=11.2.0",
	} {
		observeWorkload(t, assignment)
	}

	// A second observation of one name replaces it in place: the entry keeps
	// its position and the two names after it keep theirs.
	observeWorkload(t, "workloads.gms=v0.2.0")

	card, body, raw := readSeededCard(t, path)
	if got := card.Observed.Workloads; !reflect.DeepEqual(got, []model.Workload{{Name: "gms", Version: "v0.2.0"}, {Name: "gmd", Version: "v0.3.1"}, {Name: "grafana", Version: "11.2.0"}}) {
		t.Fatalf("workloads = %+v, want gms replaced in place with gmd and grafana after it", got)
	}
	if len(body) != 0 {
		t.Fatalf("observation changed the Markdown body: %q", body)
	}
	// The observed list is rendered where the order was observed, and the
	// scalar build is still absent rather than invented.
	if !bytes.Contains(raw, []byte("workloads:\n        - name: gms\n          version: v0.2.0\n        - name: gmd")) {
		t.Fatalf("card does not render the observed order:\n%s", raw)
	}
	if card.Observed.RunningBuild != "" {
		t.Fatalf("running_build = %q, want it untouched by a workload observation", card.Observed.RunningBuild)
	}
	if len(card.ChangeLog) != 4 {
		t.Fatalf("change_log has %d entries, want one per observation (4)", len(card.ChangeLog))
	}
}

// TestObserveClearsOneWorkloadAndDropsTheMember is R38.2: an empty value
// removes that one entry, and clearing the last entry drops the member so the
// card bytes go back to the no-workloads form.
func TestObserveClearsOneWorkloadAndDropsTheMember(t *testing.T) {
	path := seedCard(t)
	observeWorkload(t, "workloads.gms=v0.1.2-dev-aff9ff8")
	observeWorkload(t, "workloads.gmd=v0.3.1")

	observeWorkload(t, "workloads.gms=")
	card, _, _ := readSeededCard(t, path)
	if !reflect.DeepEqual(card.Observed.Workloads, []model.Workload{{Name: "gmd", Version: "v0.3.1"}}) {
		t.Fatalf("workloads = %+v, want only gmd after clearing gms", card.Observed.Workloads)
	}

	observeWorkload(t, "workloads.gmd=")
	card, _, raw := readSeededCard(t, path)
	if card.Observed.Workloads != nil || bytes.Contains(raw, []byte("workloads:")) {
		t.Fatalf("clearing the last entry left a member behind: %+v\n%s", card.Observed.Workloads, raw)
	}

	// The same rule at the model boundary: the last removal nil-s the list, so
	// "no workloads" is one value rather than an empty-but-present member.
	held := &model.Card{Observed: model.ObservedFields{Workloads: []model.Workload{{Name: "gms", Version: "v0.1.2-dev-aff9ff8"}}}}
	if findings := cmd.Apply(held, cmd.Observation{Card: "c.yaml", Field: "workloads.gms", Value: "", How: truthfulHow}); len(findings) != 0 {
		t.Fatalf("clearing the last entry was refused: %+v", findings)
	}
	if held.Observed.Workloads != nil {
		t.Fatalf("clearing the last entry left %+v, want a nil member", held.Observed.Workloads)
	}
}

// TestSetWritesOneDesiredBuildEntry is R38.3: `set <card>
// desired_builds.<name>=<version>` writes the per-workload expectation, one
// entry at a time, replacing an existing entry in place, and the bare member is
// refused because one assignment writes one entry.
//
// The clearing half is proven here too: `set <card> desired_builds.gms=`
// removes that one entry (the parser accepts the keyed empty assignment and
// hands it to assignDesiredBuild), and clearing the last entry drops the member
// so the card renders without `desired_builds:` at all (S9 §4).
func TestSetWritesOneDesiredBuildEntry(t *testing.T) {
	path := seedCard(t)
	setDeclared(t, path, "desired_builds.gms=v0.1.2-dev-aff9ff8")
	setDeclared(t, path, "desired_builds.gmd=v0.3.1")
	setDeclared(t, path, "desired_builds.gms=v0.2.0")

	card, _, raw := readSeededCard(t, path)
	if !reflect.DeepEqual(card.Declared.DesiredBuilds, map[string]string{"gms": "v0.2.0", "gmd": "v0.3.1"}) {
		t.Fatalf("desired_builds = %+v, want gms replaced and gmd untouched", card.Declared.DesiredBuilds)
	}

	// The bare member has no whole-map assignment: one invocation writes one
	// entry, so a bare write is refused and writes nothing.
	before := append([]byte(nil), raw...)
	code, stdout, _ := frontDoor(t, "set", setRef(path), "desired_builds=v9", "--json")
	if code != cmd.ExitFindings || !bytes.Contains([]byte(stdout), []byte(`"workload_key_required"`)) {
		t.Fatalf("bare desired_builds: exit=%d stdout=%q, want workload_key_required", code, stdout)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, before) {
		t.Fatalf("a refused bare write changed the card: err=%v", err)
	}

	// An empty value removes that one entry and leaves the others alone.
	setDeclared(t, path, "desired_builds.gms=")
	card, _, raw = readSeededCard(t, path)
	if !reflect.DeepEqual(card.Declared.DesiredBuilds, map[string]string{"gmd": "v0.3.1"}) {
		t.Fatalf("after clearing gms, desired_builds = %+v, want gmd only", card.Declared.DesiredBuilds)
	}

	// Clearing the last entry drops the member: the card goes back to the
	// no-workloads form rather than keeping an empty `desired_builds:`.
	setDeclared(t, path, "desired_builds.gmd=")
	card, _, raw = readSeededCard(t, path)
	if card.Declared.DesiredBuilds != nil || bytes.Contains(raw, []byte("desired_builds:")) {
		t.Fatalf("after clearing the last entry: map=%+v raw has the member=%v, want both gone", card.Declared.DesiredBuilds, bytes.Contains(raw, []byte("desired_builds:")))
	}
}

// TestWorkloadScalarAndCollectionCannotCoexist is R38.4: a card cannot carry
// both a scalar build and a workload collection, in either write order, for
// the declared pair and the observed pair; the write is refused with
// `workloads_conflict` and the card bytes stay unchanged. A hand-written card
// that carries both is reported by `validate`.
func TestWorkloadScalarAndCollectionCannotCoexist(t *testing.T) {
	cases := []struct {
		name   string
		first  func(t *testing.T, path string)
		second func(t *testing.T, path string) (int, string)
	}{
		{
			name:  "declared scalar then collection",
			first: func(t *testing.T, path string) { setDeclared(t, path, "desired_build=v1") },
			second: func(t *testing.T, path string) (int, string) {
				code, stdout, _ := frontDoor(t, "set", setRef(path), "desired_builds.gms=v2", "--json")
				return code, stdout
			},
		},
		{
			name:  "declared collection then scalar",
			first: func(t *testing.T, path string) { setDeclared(t, path, "desired_builds.gms=v2") },
			second: func(t *testing.T, path string) (int, string) {
				code, stdout, _ := frontDoor(t, "set", setRef(path), "desired_build=v1", "--json")
				return code, stdout
			},
		},
		{
			name:  "observed scalar then collection",
			first: func(t *testing.T, path string) { observeWorkload(t, "running_build=v1") },
			second: func(t *testing.T, path string) (int, string) {
				code, stdout, _ := frontDoor(t, "observe", "aws-probe-one-1", "workloads.gms=v2", "--how", frontDoorHow, "--json")
				return code, stdout
			},
		},
		{
			name:  "observed collection then scalar",
			first: func(t *testing.T, path string) { observeWorkload(t, "workloads.gms=v2") },
			second: func(t *testing.T, path string) (int, string) {
				code, stdout, _ := frontDoor(t, "observe", "aws-probe-one-1", "running_build=v1", "--how", frontDoorHow, "--json")
				return code, stdout
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := seedCard(t)
			tc.first(t, path)
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read card: %v", err)
			}
			code, stdout := tc.second(t, path)
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read card after the refused write: %v", err)
			}
			finding := envelopeError(t, stdout)
			if code != cmd.ExitFindings || !bytes.Contains(finding, []byte(`"workloads_conflict"`)) || !bytes.Equal(after, before) {
				t.Fatalf("conflicting write: exit=%d finding=%s unchanged=%v, want workloads_conflict and identical bytes",
					code, finding, bytes.Equal(after, before))
			}
		})
	}

	// A hand-edited card that carries both pairs is what `validate` reports.
	conflicting := `---
id: conflicting
name: conflicting
adapter: aws
declared:
  purpose: test
  login_user: ubuntu
  port: 22
  rate_source: manual
  desired_build: v1
  desired_builds:
    gms: v2
observed:
  state: active
  address: 10.0.0.8
  running_build: v1
  workloads:
    - name: gmd
      version: v3
change_log: []
---
`
	path := writeStoreCard(t, "conflicting.yaml", []byte(conflicting))
	code, stdout, _ := frontDoor(t, "validate", path, "--json")
	findings := validateFindingsOf(t, stdout)
	if code != cmd.ExitFindings || !hasFinding(findings, model.WorkloadsConflictCode) {
		t.Fatalf("validate exit=%d findings=%+v, want %s on a card carrying both answers", code, findings, model.WorkloadsConflictCode)
	}
}

// TestWorkloadNameRulesAreEnforced is R38.7: a name outside the S9 §3 shape is
// refused with `workload_name_invalid` by both writers and reported by
// `validate`, and a duplicate name is reported with `workload_name_duplicate`
// by `validate` and `check`.
func TestWorkloadNameRulesAreEnforced(t *testing.T) {
	// Both writers refuse the same bad name and write nothing.
	writers := []struct {
		name string
		run  func(t *testing.T, path string) (int, string)
	}{
		{
			name: "set",
			run: func(t *testing.T, path string) (int, string) {
				code, stdout, _ := frontDoor(t, "set", setRef(path), "desired_builds.GMS=v1", "--json")
				return code, stdout
			},
		},
		{
			name: "observe",
			run: func(t *testing.T, path string) (int, string) {
				code, stdout, _ := frontDoor(t, "observe", "aws-probe-one-1", "workloads.gms.bad=v1", "--how", frontDoorHow, "--json")
				return code, stdout
			},
		},
	}
	for _, writer := range writers {
		t.Run(writer.name, func(t *testing.T) {
			path := seedCard(t)
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read card: %v", err)
			}
			code, stdout := writer.run(t, path)
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read card after the refused write: %v", err)
			}
			finding := envelopeError(t, stdout)
			if code != cmd.ExitFindings || !bytes.Contains(finding, []byte(`"workload_name_invalid"`)) || !bytes.Equal(after, before) {
				t.Fatalf("bad name: exit=%d finding=%s unchanged=%v, want workload_name_invalid and identical bytes",
					code, finding, bytes.Equal(after, before))
			}
		})
	}

	// `validate` reports both a bad name and a duplicate on a hand-written card.
	duplicated := `---
id: names
name: names
adapter: aws
declared:
  purpose: test
  login_user: ubuntu
  port: 22
  rate_source: manual
observed:
  state: active
  address: 10.0.0.8
  workloads:
    - name: GMS
      version: v1
    - name: gms
      version: v1
    - name: gms
      version: v2
change_log: []
---
`
	path := writeStoreCard(t, "names.yaml", []byte(duplicated))
	code, stdout, _ := frontDoor(t, "validate", path, "--json")
	findings := validateFindingsOf(t, stdout)
	if code != cmd.ExitFindings || !hasFinding(findings, model.WorkloadNameCode) || !hasFinding(findings, model.WorkloadDuplicateCode) {
		t.Fatalf("validate exit=%d findings=%+v, want %s and %s", code, findings, model.WorkloadNameCode, model.WorkloadDuplicateCode)
	}

	// `check` reports the duplicate as well, with the same stable code.
	checkFindings := runCheckFindings(t, workloadStore{files: map[string][]byte{"machines/names.yaml": []byte(duplicated)}})
	if !hasFinding(checkFindings, model.WorkloadDuplicateCode) {
		t.Fatalf("check findings=%+v, want %s", checkFindings, model.WorkloadDuplicateCode)
	}
}

// TestCheckReportsWorkloadAbsent is R38.5: a desired workload with no
// observation is `workload_absent`, never a silent pass and never a mismatch.
func TestCheckReportsWorkloadAbsent(t *testing.T) {
	card := `---
id: host
name: host
adapter: aws
declared:
  purpose: test
  login_user: ubuntu
  port: 22
  rate_source: manual
  desired_builds:
    gms: v0.4.0
observed:
  state: active
  address: 10.0.0.8
  workloads:
    - name: gmd
      version: v0.3.1
change_log: []
---
`
	findings := runCheckFindings(t, workloadStore{files: map[string][]byte{"machines/host.yaml": []byte(card)}})
	absent := findingsWithCode(findings, model.WorkloadAbsentCode)
	if len(absent) != 1 || absent[0].Code != model.WorkloadAbsentCode {
		t.Fatalf("findings = %+v, want one %s for gms", findings, model.WorkloadAbsentCode)
	}
	if hasFinding(findings, status.MismatchCode) {
		t.Fatalf("findings = %+v, want no build_mismatch: an unobserved workload is absent, not drifted", findings)
	}
}

// TestCheckReportsOneMismatchPerDriftedWorkload is R38.6: a drifted workload is
// one `build_mismatch` finding whose field names the workload key.
func TestCheckReportsOneMismatchPerDriftedWorkload(t *testing.T) {
	card := `---
id: host
name: host
adapter: aws
declared:
  purpose: test
  login_user: ubuntu
  port: 22
  rate_source: manual
  desired_builds:
    gms: v0.4.0
    grafana: 11.2.0
observed:
  state: active
  address: 10.0.0.8
  workloads:
    - name: gms
      version: v0.3.1
    - name: gmd
      version: v0.3.1
    - name: grafana
      version: 11.2.0
    - name: prometheus
      version: 2.53.0
change_log: []
---
`
	findings := runCheckFindings(t, workloadStore{files: map[string][]byte{"machines/host.yaml": []byte(card)}})
	mismatches := findingsWithCode(findings, status.MismatchCode)
	if len(mismatches) != 1 || mismatches[0].Field != "observed.workloads.gms.version" {
		t.Fatalf("findings = %+v, want exactly one build_mismatch at observed.workloads.gms.version", findings)
	}
}

// TestCardWithNoWorkloadMembersMatchesV130 is R38.8: a card that carries
// neither member renders and prints byte-identically to a v1.3.0 card. The two
// goldens under testdata/v1-3-0/ were produced by the v1.3.0 binary: card.yaml
// is the file `james new --adapter aws "wave shape"` wrote at tag v1.3.0, and
// show.json is what that binary printed for `show aws-wave-shape-1 --json`.
func TestCardWithNoWorkloadMembersMatchesV130(t *testing.T) {
	v130Card, err := os.ReadFile(filepath.Join("..", "..", "testdata", "v1-3-0", "card.yaml"))
	if err != nil {
		t.Fatalf("read the v1.3.0 card golden: %v", err)
	}
	v130Show, err := os.ReadFile(filepath.Join("..", "..", "testdata", "v1-3-0", "show.json"))
	if err != nil {
		t.Fatalf("read the v1.3.0 show golden: %v", err)
	}

	// Rendering: decode the v1.3.0 card with the current model and render it
	// back. The bytes must equal the bytes v1.3.0 wrote, so neither member
	// appears on a card that carries neither.
	var card model.Card
	body, findings := yamlio.Decode("card.yaml", v130Card, &card)
	if len(findings) != 0 {
		t.Fatalf("the v1.3.0 card does not decode strictly: %+v", findings)
	}
	rendered, err := yaml.Marshal(&card)
	if err != nil {
		t.Fatalf("render the v1.3.0 card: %v", err)
	}
	writeStoreCard(t, "aws-wave-shape-1.yaml", v130Card)

	// Printing: the real `show` verb over the real store must print the same
	// envelope the v1.3.0 binary printed, member for member and value for
	// value — with the two values R51 changes: an unbound card renders
	// `state: draft` and withholds the derived findings the old binary
	// fabricated for a machine that does not exist (S15 §1-§2). The R38
	// claim this test guards is the member shape, so it still fails if a
	// workload member (or any other key) appears or moves.
	code, stdout, stderr := frontDoor(t, "show", "aws-wave-shape-1", "--json")
	if code != cmd.ExitOK {
		t.Fatalf("show exit=%d stderr=%q", code, stderr)
	}
	if got := "---\n" + string(rendered) + "---\n" + string(body); got != string(v130Card) {
		t.Fatalf("a card with neither workload member is not byte-identical to v1.3.0:\nrendered card=%q\nwant card=%q", got, v130Card)
	}
	if !sameJSONMembers(t, v130Show, []byte(stdout)) {
		t.Fatalf("show envelope member order moved: %q", stdout)
	}
	_, wantFields, err := output.DecodeEnvelope(v130Show)
	if err != nil {
		t.Fatalf("decode v1.3.0 show golden: %v", err)
	}
	_, gotFields, err := output.DecodeEnvelope([]byte(stdout))
	if err != nil {
		t.Fatalf("decode show envelope: %v", err)
	}
	for name, want := range wantFields {
		switch name {
		case "card":
			if !sameCardExceptState(t, want, gotFields[name]) {
				t.Fatalf("show card changed beyond the draft state: got %s want %s", gotFields[name], want)
			}
		case "findings":
			var findings []model.Finding
			if err := json.Unmarshal(gotFields[name], &findings); err != nil || len(findings) != 0 {
				t.Fatalf("a draft must withhold derived findings: got %s err=%v", gotFields[name], err)
			}
		default:
			if !bytes.Equal(gotFields[name], want) {
				t.Fatalf("show member %q = %s, want the v1.3.0 value %s", name, gotFields[name], want)
			}
		}
	}
}

// sameJSONMembers reports whether two envelopes carry the same payload members
// in the same order. Exactly one additive member is permitted: R55/S18 §4 adds
// a `cost` object to `show`, directly after cost_per_day. Every other member —
// and any second new key — still fails, so the v1.3.0 claim that no workload
// member appears or moves is intact.
func sameJSONMembers(t *testing.T, want, got []byte) bool {
	t.Helper()
	wantFields, err := output.Fields(want)
	if err != nil {
		t.Fatalf("fields of the v1.3.0 golden: %v", err)
	}
	gotFields, err := output.Fields(got)
	if err != nil {
		t.Fatalf("fields of the show envelope: %v", err)
	}
	filtered := make([]struct{ Name string }, 0, len(gotFields))
	costAt, costPerDayAt := -1, -1
	for i, field := range gotFields {
		switch field.Name {
		case "cost":
			costAt = i
			continue
		case "cost_per_day":
			costPerDayAt = i
		}
		filtered = append(filtered, struct{ Name string }{Name: field.Name})
	}
	if costAt != costPerDayAt+1 {
		return false
	}
	if len(wantFields) != len(filtered) {
		return false
	}
	for i := range wantFields {
		if wantFields[i].Name != filtered[i].Name {
			return false
		}
	}
	return true
}

// sameCardExceptState compares two show `card` projections while allowing the
// one R51 change: observed.state is the derived draft state. Every other key
// and value must match, so a new or reordered member fails.
func sameCardExceptState(t *testing.T, want, got []byte) bool {
	t.Helper()
	var wantCard, gotCard map[string]json.RawMessage
	if err := json.Unmarshal(want, &wantCard); err != nil {
		t.Fatalf("decode v1.3.0 card: %v", err)
	}
	if err := json.Unmarshal(got, &gotCard); err != nil {
		t.Fatalf("decode show card: %v", err)
	}
	if len(wantCard) != len(gotCard) {
		return false
	}
	for key, wantValue := range wantCard {
		gotValue, ok := gotCard[key]
		if !ok {
			return false
		}
		if key != "observed" {
			if !bytes.Equal(gotValue, wantValue) {
				return false
			}
			continue
		}
		var wantObserved, gotObserved map[string]json.RawMessage
		if err := json.Unmarshal(wantValue, &wantObserved); err != nil {
			t.Fatalf("decode v1.3.0 observed: %v", err)
		}
		if err := json.Unmarshal(gotValue, &gotObserved); err != nil {
			t.Fatalf("decode show observed: %v", err)
		}
		if len(wantObserved) != len(gotObserved) {
			return false
		}
		for member, observedValue := range wantObserved {
			gotMember, ok := gotObserved[member]
			if !ok {
				return false
			}
			if member == "state" {
				if string(gotMember) != `"draft"` {
					return false
				}
				continue
			}
			if !bytes.Equal(gotMember, observedValue) {
				return false
			}
		}
	}
	return true
}

// workloadStore is the read-only store the check verb reads in these tests.
type workloadStore struct {
	files map[string][]byte
}

func (s workloadStore) List() ([]string, error) {
	names := make([]string, 0, len(s.files))
	for name := range s.files {
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

func (s workloadStore) Read(name string) ([]byte, error) {
	data, ok := s.files[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	return data, nil
}

// runCheckFindings runs `james check --json` against an injected store and
// returns its findings. Warnings keep exit 0, so the exit code is asserted
// separately where a test cares.
func runCheckFindings(t *testing.T, store cmd.CheckStore) []model.Finding {
	t.Helper()
	command := cmd.NewCheckVerb(cmd.CheckDeps{Store: store})
	command.SilenceUsage = true
	command.SilenceErrors = true
	var stdout, stderr bytes.Buffer
	command.SetOut(&stdout)
	command.SetErr(&stderr)
	command.SetArgs([]string{"--json"})
	if err := command.Execute(); err != nil {
		if code := cmd.ExitCode(err); code != cmd.ExitOK && code != cmd.ExitFindings {
			t.Fatalf("check did not run: exit %d (%v); stderr=%q", code, err, stderr.String())
		}
	}
	_, fields, err := output.DecodeEnvelope(stdout.Bytes())
	if err != nil {
		t.Fatalf("decode check envelope: %v; stdout=%q", err, stdout.String())
	}
	var findings []model.Finding
	if raw, ok := fields["findings"]; ok {
		if err := json.Unmarshal(raw, &findings); err != nil {
			t.Fatalf("decode check findings: %v; raw=%s", err, raw)
		}
	}
	return findings
}

// writeStoreCard writes one card into a throwaway HOME store and returns its
// path, so a verb that resolves the store by HOME reads exactly this file.
func writeStoreCard(t *testing.T, name string, raw []byte) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".james", "machines")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create store: %v", err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write card: %v", err)
	}
	return path
}

// validateFindingsOf decodes the findings member of a `validate --json`
// envelope.
func validateFindingsOf(t *testing.T, stdout string) []model.Finding {
	t.Helper()
	_, fields, err := output.DecodeEnvelope([]byte(stdout))
	if err != nil {
		t.Fatalf("decode validate envelope: %v; stdout=%q", err, stdout)
	}
	var findings []model.Finding
	if raw, ok := fields["findings"]; ok {
		if err := json.Unmarshal(raw, &findings); err != nil {
			t.Fatalf("decode validate findings: %v; raw=%s", err, raw)
		}
	}
	return findings
}

func hasFinding(findings []model.Finding, code string) bool {
	return len(findingsWithCode(findings, code)) != 0
}

func findingsWithCode(findings []model.Finding, code string) []model.Finding {
	out := make([]model.Finding, 0, 1)
	for _, finding := range findings {
		if finding.Code == code {
			out = append(out, finding)
		}
	}
	return out
}

// TestShowCarriesTheWorkloadMembers is the consumer half of R38: `show --json`
// projects the two members when the card holds them and omits them when it does
// not, so a reader can decode the documented shape strictly and an older card's
// envelope stays byte-identical (S9 §7).
func TestShowCarriesTheWorkloadMembers(t *testing.T) {
	path := seedCard(t)
	ref := strings.TrimSuffix(filepath.Base(path), ".yaml")

	code, stdout, stderr := frontDoor(t, "show", ref, "--json")
	if code != cmd.ExitOK {
		t.Fatalf("show on a plain card: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if strings.Contains(stdout, `"workloads"`) || strings.Contains(stdout, `"desired_builds"`) {
		t.Fatalf("a card with neither member printed one: %s", stdout)
	}

	setDeclared(t, path, "desired_builds.gms=v0.2.0")
	observeWorkload(t, "workloads.gms=v0.1.2")
	code, stdout, stderr = frontDoor(t, "show", ref, "--json")
	if code != cmd.ExitOK {
		t.Fatalf("show on a workload card: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stdout, `"desired_builds":{"gms":"v0.2.0"}`) {
		t.Fatalf("declared.desired_builds missing from show: %s", stdout)
	}
	if !strings.Contains(stdout, `"workloads":[{"name":"gms","version":"v0.1.2"}]`) {
		t.Fatalf("observed.workloads missing from show: %s", stdout)
	}
}
