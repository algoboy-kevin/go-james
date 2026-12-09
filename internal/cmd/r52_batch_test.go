package cmd

// R52 / S16: every verb addresses a card the same way, and `set`/`observe`
// take a whole batch of assignments all-or-nothing. These tests drive the real
// verbs against a real store in a throwaway HOME, so the resolver, the atomic
// write and the one change-log stamp are proven end to end.

import (
	"bytes"
	"crypto/md5"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// r52Front is one card whose id, name, file name and stem are four different
// strings, so each accepted spelling can be addressed on its own.
const r52Front = `id: aws-web-1
name: web-primary
adapter: ec2
declared:
  purpose: web
  notes: ""
  keep: false
  key_pointer: ssh/aws-web-1
  login_user: ubuntu
  port: 22
  route: ""
  hourly_rate: "0.10"
  monthly_rate: ""
  rate_source: manual
  desired_build: ""
observed:
  state: active
  address: 10.0.0.5
  size: ""
  specs: ""
  running_build: ""
  provider_id: i-1
change_log: []
`

const r52Body = "# r52 body marker\n"

// newR52Store writes one card under a throwaway HOME and returns its path.
func newR52Store(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".james", "machines")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create store: %v", err)
	}
	path := filepath.Join(dir, "web-one.yaml")
	if err := os.WriteFile(path, []byte("---\n"+r52Front+"---\n"+r52Body), 0o600); err != nil {
		t.Fatalf("write card: %v", err)
	}
	return path
}

// newAmbiguousStore writes two cards that answer to the same name but have
// distinct ids, and returns both paths.
func newAmbiguousStore(t *testing.T) (first, second string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".james", "machines")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create store: %v", err)
	}
	write := func(file, id string) string {
		path := filepath.Join(dir, file)
		front := strings.ReplaceAll(r52Front, "id: aws-web-1", "id: "+id)
		front = strings.ReplaceAll(front, "name: web-primary", "name: web")
		if err := os.WriteFile(path, []byte("---\n"+front+"---\n"+r52Body), 0o600); err != nil {
			t.Fatalf("write %s: %v", file, err)
		}
		return path
	}
	return write("a.yaml", "aws-a-1"), write("b.yaml", "aws-b-2")
}

func fileMD5(t *testing.T, path string) [16]byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return md5.Sum(data)
}

// TestR52SetBatchWritesBothFieldsByID is R52.1: one invocation, addressed by
// the immutable id, writes both declared fields.
func TestR52SetBatchWritesBothFieldsByID(t *testing.T) {
	path := newR52Store(t)
	_, beforeBody := decodeCard(t, path)

	stdout, stderr, code := runSet(t, "aws-web-1", "storage_gb=10", "volume_type=gp3")
	if code != ExitOK || stderr != "" {
		t.Fatalf("exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if want := "set: aws-web-1 storage_gb=10 volume_type=gp3\n"; stdout != want {
		t.Errorf("stdout=%q, want %q", stdout, want)
	}
	card, body := decodeCard(t, path)
	if card.Declared.StorageGB != 10 || card.Declared.VolumeType != "gp3" {
		t.Fatalf("storage_gb=%d volume_type=%q, want 10/gp3 in one call",
			card.Declared.StorageGB, card.Declared.VolumeType)
	}
	if body != beforeBody || body != r52Body {
		t.Errorf("batch changed the Markdown body: %q", body)
	}
}

// TestR52SetBatchIsOneWriteOneStamp is S16 §4: the batch is one card write
// with one change-log entry naming every field, never N entries.
func TestR52SetBatchIsOneWriteOneStamp(t *testing.T) {
	path := newR52Store(t)
	_, _, code := runSet(t, "aws-web-1", "storage_gb=10", "volume_type=gp3", "purpose=recorder")
	if code != ExitOK {
		t.Fatalf("exit=%d, want %d", code, ExitOK)
	}
	card, _ := decodeCard(t, path)
	if len(card.ChangeLog) != 1 {
		t.Fatalf("change_log has %d entries, want exactly 1 for the batch", len(card.ChangeLog))
	}
	entry := card.ChangeLog[0]
	if entry.Field != "storage_gb,volume_type,purpose" || entry.Verb != "set" {
		t.Fatalf("change entry = %+v, want one set entry listing every field in order", entry)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		t.Errorf("store has %d entries after the batch (err=%v), want 1: a batch is one write", len(entries), err)
	}
}

// TestR52SetBatchRefusesUnknownFieldAndWritesNothing is R52.2: one unknown
// assignment refuses the whole batch, exits non-zero, names the field, and
// leaves the card byte-identical.
func TestR52SetBatchRefusesUnknownFieldAndWritesNothing(t *testing.T) {
	path := newR52Store(t)
	before := fileMD5(t, path)

	stdout, stderr, code := runSet(t, "aws-web-1", "purpose=recorder", "bogus_field=2")
	if code != ExitFindings {
		t.Fatalf("exit=%d, want %d; stdout=%q stderr=%q", code, ExitFindings, stdout, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout=%q, want empty: the text refusal goes to stderr", stdout)
	}
	message := stdout + stderr
	if !strings.Contains(message, "bogus_field") || !strings.Contains(message, "unknown field") {
		t.Errorf("refusal %q does not name bogus_field as the unknown field", message)
	}
	if after := fileMD5(t, path); after != before {
		t.Fatalf("refused batch changed the card: %x -> %x", before, after)
	}
}

// TestR52SetBatchReportsEveryBadAssignment proves the batch does not stop
// silently at the first bad value: every refused assignment is named and the
// card is untouched.
func TestR52SetBatchReportsEveryBadAssignment(t *testing.T) {
	path := newR52Store(t)
	before := fileMD5(t, path)

	stdout, stderr, code := runSet(t, "aws-web-1", "port=abc", "storage_gb=-5")
	if code != ExitFindings {
		t.Fatalf("exit=%d, want %d; stdout=%q stderr=%q", code, ExitFindings, stdout, stderr)
	}
	message := stdout + stderr
	for _, field := range []string{"port", "storage_gb"} {
		if !strings.Contains(message, field) {
			t.Errorf("refusal %q does not name the offending %s assignment", message, field)
		}
	}
	if !strings.Contains(message, "2 assignments") {
		t.Errorf("refusal %q does not report both refusals", message)
	}
	if after := fileMD5(t, path); after != before {
		t.Fatalf("refused batch changed the card: %x -> %x", before, after)
	}
}

// TestR52ObserveResolvesIDLikeSet is R52.3: `observe <id>` resolves the id
// through the same resolver `set` uses.
func TestR52ObserveResolvesIDLikeSet(t *testing.T) {
	path := newR52Store(t)
	stdout, stderr, code := runObserveStore(t, "aws-web-1", "size=t4g.micro",
		"--how", "aws ec2 describe-instances --instance-ids i-1")
	if code != ExitOK || stderr != "" {
		t.Fatalf("exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if want := "observe: aws-web-1 size=t4g.micro\n"; stdout != want {
		t.Errorf("stdout=%q, want %q", stdout, want)
	}
	card, _ := decodeCard(t, path)
	if card.Observed.Size != "t4g.micro" {
		t.Fatalf("observed.size=%q, want t4g.micro", card.Observed.Size)
	}
	if len(card.ChangeLog) != 1 || card.ChangeLog[0].Field != "size" ||
		card.ChangeLog[0].Verb != "observe" {
		t.Fatalf("change_log = %+v, want one observe entry for size", card.ChangeLog)
	}
}

// TestR52ObserveBatchSharesOneHowAndOneStamp is S16 §5: several observations
// under one --how are one write with one change-log entry.
func TestR52ObserveBatchSharesOneHowAndOneStamp(t *testing.T) {
	path := newR52Store(t)
	const how = "aws ec2 describe-instances --instance-ids i-1"
	stdout, stderr, code := runObserveStore(t, "aws-web-1", "size=t4g.micro", "address=203.0.113.9",
		"--how", how)
	if code != ExitOK || stderr != "" {
		t.Fatalf("exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	card, _ := decodeCard(t, path)
	if card.Observed.Size != "t4g.micro" || card.Observed.Address != "203.0.113.9" {
		t.Fatalf("observed = %+v, want both fields from one batch", card.Observed)
	}
	if len(card.ChangeLog) != 1 {
		t.Fatalf("change_log has %d entries, want exactly 1", len(card.ChangeLog))
	}
	entry := card.ChangeLog[0]
	if entry.Field != "size,address" || entry.How != how || entry.Verb != "observe" {
		t.Fatalf("change entry = %+v, want size,address observed under the shared --how", entry)
	}
}

// TestR52ObserveBatchRefusesWholeBatch keeps the observe batch atomic: one
// unknown field refuses both observations and writes nothing.
func TestR52ObserveBatchRefusesWholeBatch(t *testing.T) {
	path := newR52Store(t)
	before := fileMD5(t, path)
	stdout, _, code := runObserveStore(t, "aws-web-1", "size=t4g.micro", "bogus=1",
		"--how", "aws ec2 describe-instances")
	if code != ExitFindings {
		t.Fatalf("exit=%d, want %d; stdout=%q", code, ExitFindings, stdout)
	}
	if !strings.Contains(stdout, "bogus") || !strings.Contains(stdout, "unknown_field") {
		t.Errorf("refusal %q does not name bogus and unknown_field", stdout)
	}
	if after := fileMD5(t, path); after != before {
		t.Fatalf("refused observe batch changed the card: %x -> %x", before, after)
	}
}

// TestR52AmbiguousNameRefusesAndListsCandidates is S16 §1's ambiguity ruling:
// two cards that share a name are refused, never chosen between silently.
func TestR52AmbiguousNameRefusesAndListsCandidates(t *testing.T) {
	first, second := newAmbiguousStore(t)
	beforeFirst, beforeSecond := fileMD5(t, first), fileMD5(t, second)

	stdout, stderr, code := runSet(t, "web", "storage_gb=10")
	if code != ExitFindings {
		t.Fatalf("exit=%d, want %d; stdout=%q stderr=%q", code, ExitFindings, stdout, stderr)
	}
	message := stdout + stderr
	for _, want := range []string{"ambiguous", "machines/a.yaml", "machines/b.yaml", "immutable id"} {
		if !strings.Contains(message, want) {
			t.Errorf("refusal %q does not mention %q", message, want)
		}
	}
	if fileMD5(t, first) != beforeFirst || fileMD5(t, second) != beforeSecond {
		t.Fatal("an ambiguous reference wrote to one of the candidate cards")
	}
}

// TestR52ResolverMatchesFindCard proves the write verbs and the read verbs use
// one order: for every accepted spelling the shared resolver and findCard name
// the same card.
func TestR52ResolverMatchesFindCard(t *testing.T) {
	path := newR52Store(t)
	root := filepath.Dir(filepath.Dir(path))
	cards, _, err := readStore(ReadDeps{Store: dirReadStore{root: root}})
	if err != nil {
		t.Fatalf("read store: %v", err)
	}
	refs := []string{
		"aws-web-1",             // id
		"web-one",               // card name
		"web-one.yaml",          // file name
		"web-one",               // stem
		"machines/web-one.yaml", // store-relative path
	}
	for _, ref := range refs {
		item, found := findCard(cards, ref)
		if !found {
			t.Fatalf("read verbs cannot resolve %q", ref)
		}
		resolved, problem := resolveWriteCard(root, ref)
		if problem != nil {
			t.Fatalf("write resolver refused %q: %+v", ref, problem)
		}
		if resolved.Name != item.name {
			t.Errorf("%q resolves to %q for a write and %q for a read", ref, resolved.Name, item.name)
		}
	}
}

// TestR52ReadVerbsAddressEveryFormWithoutDrift is R52.4: show accepts every
// form and prints one identical card, and list output is unchanged by a write
// addressed by id.
func TestR52ReadVerbsAddressEveryFormWithoutDrift(t *testing.T) {
	newR52Store(t)
	baseline, err := runShowCapture(t, ReadDeps{}, "machines/web-one.yaml")
	if err != nil && ExitCode(err) != ExitFindings {
		t.Fatalf("show by path: %v; stdout=%q", err, baseline)
	}
	for _, ref := range []string{"aws-web-1", "web-one.yaml", "web-one"} {
		out, showErr := runShowCapture(t, ReadDeps{}, ref)
		if (showErr == nil) != (err == nil) || (showErr != nil && ExitCode(showErr) != ExitCode(err)) {
			t.Fatalf("show %q exit differs from show machines/web-one.yaml: %v vs %v", ref, showErr, err)
		}
		if out != baseline {
			t.Errorf("show %q output drifted from show machines/web-one.yaml:\n--- got ---\n%s--- want ---\n%s", ref, out, baseline)
		}
	}

	before, _ := runListVerb(t, ReadDeps{})
	if stdout, stderr, code := runSet(t, "aws-web-1", "purpose=recorder"); code != ExitOK || stderr != "" {
		t.Fatalf("set by id: exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	after, _ := runListVerb(t, ReadDeps{})
	if before != after || !bytes.Contains([]byte(after), []byte("aws-web-1")) {
		t.Errorf("list output changed across an id-addressed write:\n--- before ---\n%s--- after ---\n%s", before, after)
	}
}

// TestR52BatchJSONIsRefused keeps the frozen v1 envelope untouched: a batch is
// a text surface in v1.7.0, and a --json batch refuses before any write.
func TestR52BatchJSONIsRefused(t *testing.T) {
	path := newR52Store(t)
	before := fileMD5(t, path)
	stdout, stderr, code := runSet(t, "aws-web-1", "storage_gb=10", "volume_type=gp3", "--json")
	if code != ExitFindings {
		t.Fatalf("exit=%d, want %d; stdout=%q stderr=%q", code, ExitFindings, stdout, stderr)
	}
	if !strings.Contains(stdout+stderr, "--json") {
		t.Errorf("refusal %q does not explain the --json limitation", stdout+stderr)
	}
	if after := fileMD5(t, path); after != before {
		t.Fatal("a refused --json batch wrote the card")
	}

	// The one-assignment envelope is still exactly the frozen shape.
	stdout, stderr, code = runSet(t, "aws-web-1", "purpose=recorder", "--json")
	if code != ExitOK || stderr != "" {
		t.Fatalf("single --json set: exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	_, payload := envelope(t, stdout)
	if string(payload["field"]) != `"purpose"` || string(payload["value"]) != `"recorder"` {
		t.Errorf("single --json payload = %v, want the frozen field/value members", payload)
	}
	if _, extra := payload["fields"]; extra {
		t.Error("--json grew a fields member; the v1 envelope must not change")
	}
}

// TestR52ChangeEntryListRule pins the one-stamp spelling that both verbs use.
func TestR52ChangeEntryListRule(t *testing.T) {
	batch := []assignment{{Name: "storage_gb", Value: "10"}, {Name: "volume_type", Value: "gp3"},
		{Name: "storage_gb", Value: "20"}}
	if got := assignmentFieldList(batch); got != "storage_gb,volume_type" {
		t.Errorf("assignmentFieldList = %q, want each field once in order", got)
	}
	obs := []Observation{{Field: "size"}, {Field: "address"}}
	if got := observationFieldList(obs); got != "size,address" {
		t.Errorf("observationFieldList = %q, want the fields in order", got)
	}
	if !reflect.DeepEqual([]string{assignmentList(batch)}, []string{"storage_gb=10 volume_type=gp3 storage_gb=20"}) {
		t.Errorf("assignmentList = %q", assignmentList(batch))
	}
}
