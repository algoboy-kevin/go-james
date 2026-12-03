// File adopt_test.go: the R21 proofs (docs/requirements/R21.yaml; F8).
//
// Every case drives the real verb with an injected store root and an injected
// fake process seam, so no case touches ~/.james, starts a child, reads a
// credential or calls a provider. The duplicate case byte-compares the store
// directory, which is the R21.3 overwrite guard.
package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/runner"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// adoptCLIID is an EC2-shaped provider id; the EC2 argv builder refuses any
// other shape before a process exists.
const adoptCLIID = "i-0123456789abcdef0"

// adoptRunner is the in-memory process seam. It counts every invocation and
// returns one canned EC2 describe, so a case proves the read happened exactly
// once with the exact argv.
type adoptRunner struct {
	stdout []byte
	stderr string
	rc     int
	err    error
	calls  []runner.Invocation
}

func (r *adoptRunner) Run(_ context.Context, inv runner.Invocation) (runner.Result, error) {
	r.calls = append(r.calls, inv)
	return runner.Result{RC: r.rc, Stdout: r.stdout, Stderr: []byte(r.stderr)}, r.err
}

// adoptDescribe renders one `describe-instances --output json` payload for one
// instance. A blank tag omits the Tags list, which is the untagged case.
func adoptDescribe(id, tag, state, size, address string) []byte {
	tags := "[]"
	if tag != "" {
		tags = fmt.Sprintf(`[{"Key":"Name","Value":%q}]`, tag)
	}
	return []byte(fmt.Sprintf(
		`{"Reservations":[{"Instances":[{"InstanceId":%q,"InstanceType":%q,"PublicIpAddress":%q,"State":{"Name":%q},"Tags":%s}]}]}`,
		id, size, address, state, tags))
}

// adoptRoot returns a store root whose machines/ directory exists, the shape
// `james init` creates.
func adoptRoot(t *testing.T) (root, machines string) {
	t.Helper()
	root = t.TempDir()
	machines = filepath.Join(root, "machines")
	if err := os.MkdirAll(machines, 0o755); err != nil {
		t.Fatalf("create machines dir: %v", err)
	}
	return root, machines
}

// adoptRun executes the verb with the given deps and arguments.
func adoptRun(deps AdoptDeps, args ...string) (string, error) {
	return runCommand(newAdoptVerbWith(deps), args...)
}

// adoptRefusalCode unwraps a verb error to the stable refusal code.
func adoptRefusalCode(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		t.Fatal("adopt succeeded; want a refusal")
	}
	var refusal *refusalError
	if !errors.As(err, &refusal) {
		t.Fatalf("adopt error %v (%T) is not a refusal", err, err)
	}
	return refusal.Code
}

// adoptDecode reads one card back through the strict decoder the store uses.
func adoptDecode(t *testing.T, path string) model.Card {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read card %s: %v", path, err)
	}
	var card model.Card
	if _, findings := yamlio.Decode(path, data, &card); len(findings) != 0 {
		t.Fatalf("card %s does not decode: %s", path, findings[0].Message)
	}
	return card
}

// adoptSnapshot hashes every file under root, so two runs can be compared
// byte for byte.
func adoptSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	out := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		out[rel] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return out
}

// adoptFiles lists the card files in machines/.
func adoptFiles(t *testing.T, machines string) []string {
	t.Helper()
	entries, err := os.ReadDir(machines)
	if err != nil {
		t.Fatalf("list machines dir: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		names = append(names, entry.Name())
	}
	return names
}

func TestAdoptWritesOneCardFromOneRead(t *testing.T) {
	root, machines := adoptRoot(t)
	fake := &adoptRunner{stdout: adoptDescribe(adoptCLIID, "GMS Storage 1", "running", "t4g.large", "203.0.113.54")}
	deps := AdoptDeps{Store: root, Runner: fake}

	out, err := adoptRun(deps, adoptCLIID, "--account", "default", "--region", "us-east-1")
	if err != nil {
		t.Fatalf("adopt: %v", err)
	}

	// One read, of exactly one instance: describe by id, never a list.
	if len(fake.calls) != 1 {
		t.Fatalf("provider calls = %d; want exactly one", len(fake.calls))
	}
	wantArgv := "aws --profile default --region us-east-1 ec2 describe-instances --instance-ids " + adoptCLIID + " --output json"
	gotArgv := fake.calls[0].Program + " " + strings.Join(fake.calls[0].Args, " ")
	if gotArgv != wantArgv {
		t.Fatalf("read argv = %q; want %q", gotArgv, wantArgv)
	}

	// One card, nothing else in the store.
	files := adoptFiles(t, machines)
	if len(files) != 1 || files[0] != "gms-storage-1.yaml" {
		t.Fatalf("machines files = %v; want exactly [gms-storage-1.yaml]", files)
	}
	if n := len(adoptSnapshot(t, root)); n != 1 {
		t.Errorf("store holds %d files; want exactly the one card", n)
	}

	card := adoptDecode(t, filepath.Join(machines, "gms-storage-1.yaml"))
	if card.ID != "gms-storage-1" || card.Name != "GMS Storage 1" || card.Adapter != "aws" {
		t.Errorf("card identity = (%q, %q, %q); want (gms-storage-1, GMS Storage 1, aws)", card.ID, card.Name, card.Adapter)
	}
	if card.Declared.RateSource != rateSourceManual {
		t.Errorf("rate_source = %q; want %q: adopt invents no rate", card.Declared.RateSource, rateSourceManual)
	}
	observed := card.Observed
	if observed.State != "active" || observed.Address != "203.0.113.54" || observed.Size != "t4g.large" {
		t.Errorf("observed = %+v; want the instance's state, address and size", observed)
	}
	if observed.ProviderID != adoptCLIID {
		t.Errorf("observed.provider_id = %q; want %q", observed.ProviderID, adoptCLIID)
	}
	if observed.Specs != "" {
		t.Errorf("observed.specs = %q; a CLI read cannot restate it", observed.Specs)
	}

	// Every observed field carries the argv that produced it (R21.2).
	if len(card.ChangeLog) != 4 {
		t.Fatalf("change log = %+v; want one entry per observed field", card.ChangeLog)
	}
	for _, change := range card.ChangeLog {
		if change.Verb != "observe" || change.How != wantArgv {
			t.Errorf("change %+v; want verb observe and the exact argv", change)
		}
	}
	if !strings.Contains(out, "adopt: wrote") || !strings.Contains(out, wantArgv) {
		t.Errorf("stdout = %q; want the written path and the source argv", out)
	}
}

func TestAdoptSecondRunRefusedByteIdentical(t *testing.T) {
	root, _ := adoptRoot(t)
	first := &adoptRunner{stdout: adoptDescribe(adoptCLIID, "gms-storage1-fit", "running", "t4g.large", "203.0.113.54")}
	args := []string{adoptCLIID, "--account", "default", "--region", "us-east-1"}
	if _, err := adoptRun(AdoptDeps{Store: root, Runner: first}, args...); err != nil {
		t.Fatalf("first adopt: %v", err)
	}
	before := adoptSnapshot(t, root)

	second := &adoptRunner{stdout: first.stdout}
	_, err := adoptRun(AdoptDeps{Store: root, Runner: second}, args...)
	if code := adoptRefusalCode(t, err); code != adoptAdoptedCode {
		t.Fatalf("second adopt refused with %q; want %q", code, adoptAdoptedCode)
	}
	if len(second.calls) != 0 {
		t.Errorf("second adopt made %d provider call(s); a held id is refused before the read", len(second.calls))
	}
	after := adoptSnapshot(t, root)
	if len(before) != 1 || len(after) != 1 {
		t.Fatalf("store files before/after = %d/%d; want exactly one card each", len(before), len(after))
	}
	for name, sum := range before {
		if after[name] != sum {
			t.Errorf("card %s changed after the refused second adopt", name)
		}
	}
}

func TestAdoptUntaggedInstanceRefused(t *testing.T) {
	root, machines := adoptRoot(t)
	fake := &adoptRunner{stdout: adoptDescribe(adoptCLIID, "", "running", "t3.micro", "203.0.113.10")}

	_, err := adoptRun(AdoptDeps{Store: root, Runner: fake}, adoptCLIID, "--account", "default", "--region", "us-east-1")
	if code := adoptRefusalCode(t, err); code != adoptUntaggedCode {
		t.Fatalf("refusal = %q; want %q: an untagged instance is refused, never named by id", code, adoptUntaggedCode)
	}
	if len(fake.calls) != 1 {
		t.Errorf("provider calls = %d; want the one read that proved the tag absent", len(fake.calls))
	}
	if files := adoptFiles(t, machines); len(files) != 0 {
		t.Errorf("machines files = %v; a refused adopt writes nothing", files)
	}
}

func TestAdoptNameOverrideWins(t *testing.T) {
	root, machines := adoptRoot(t)
	fake := &adoptRunner{stdout: adoptDescribe(adoptCLIID, "ignored-tag", "running", "t3.micro", "203.0.113.10")}

	if _, err := adoptRun(AdoptDeps{Store: root, Runner: fake},
		adoptCLIID, "--account", "default", "--region", "us-east-1", "--name", "Prod Web 2"); err != nil {
		t.Fatalf("adopt --name: %v", err)
	}
	files := adoptFiles(t, machines)
	if len(files) != 1 || files[0] != "prod-web-2.yaml" {
		t.Fatalf("machines files = %v; want [prod-web-2.yaml] from --name", files)
	}
	card := adoptDecode(t, filepath.Join(machines, "prod-web-2.yaml"))
	if card.ID != "prod-web-2" || card.Name != "Prod Web 2" {
		t.Errorf("card = (%q, %q); want the --name override to win over the tag", card.ID, card.Name)
	}
}

func TestAdoptNameCollisionRefused(t *testing.T) {
	root, machines := adoptRoot(t)
	first := &adoptRunner{stdout: adoptDescribe(adoptCLIID, "web-1", "running", "t3.micro", "203.0.113.10")}
	if _, err := adoptRun(AdoptDeps{Store: root, Runner: first}, adoptCLIID, "--account", "default", "--region", "us-east-1"); err != nil {
		t.Fatalf("first adopt: %v", err)
	}
	before := adoptSnapshot(t, root)

	// A different instance whose Name tag slugs to the same card name.
	otherID := "i-0fedcba9876543210"
	second := &adoptRunner{stdout: adoptDescribe(otherID, "WEB 1", "running", "t3.small", "203.0.113.11")}
	_, err := adoptRun(AdoptDeps{Store: root, Runner: second}, otherID, "--account", "default", "--region", "us-east-1")
	if code := adoptRefusalCode(t, err); code != adoptNameTakenCode {
		t.Fatalf("collision refusal = %q; want %q", code, adoptNameTakenCode)
	}
	if files := adoptFiles(t, machines); len(files) != 1 {
		t.Errorf("machines files = %v; a name collision is never suffixed", files)
	}
	after := adoptSnapshot(t, root)
	if len(after) != len(before) {
		t.Fatalf("store files %d -> %d after a refused collision", len(before), len(after))
	}
	for name, sum := range before {
		if after[name] != sum {
			t.Errorf("card %s changed after the refused collision", name)
		}
	}
}

func TestAdoptTerminatedInstanceRefused(t *testing.T) {
	root, machines := adoptRoot(t)
	fake := &adoptRunner{stdout: adoptDescribe(adoptCLIID, "old-box", "terminated", "t3.micro", "")}

	_, err := adoptRun(AdoptDeps{Store: root, Runner: fake}, adoptCLIID, "--account", "default", "--region", "us-east-1")
	if code := adoptRefusalCode(t, err); code != adoptTerminatedCode {
		t.Fatalf("refusal = %q; want %q", code, adoptTerminatedCode)
	}
	if files := adoptFiles(t, machines); len(files) != 0 {
		t.Errorf("machines files = %v; a terminated instance is not adopted", files)
	}
}

func TestAdoptDeniedReadWritesNothing(t *testing.T) {
	root, machines := adoptRoot(t)
	fake := &adoptRunner{rc: 255, stderr: "An error occurred (UnauthorizedOperation) when calling DescribeInstances"}

	_, err := adoptRun(AdoptDeps{Store: root, Runner: fake}, adoptCLIID, "--account", "default", "--region", "us-east-1")
	if code := adoptRefusalCode(t, err); code != "read_denied" {
		t.Fatalf("refusal = %q; want read_denied: a denial is UNKNOWN, never a card", code)
	}
	if files := adoptFiles(t, machines); len(files) != 0 {
		t.Errorf("machines files = %v; a denied read writes nothing", files)
	}
}

// --- JMS-78: the adopted card records the scope its one read used ----------

// adoptArgvValue returns the value that follows flag in a recorded argv, so a
// case can assert the card against the read it actually ran.
func adoptArgvValue(t *testing.T, args []string, flag string) string {
	t.Helper()
	for i, arg := range args {
		if arg == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	t.Fatalf("recorded argv %v does not carry %s", args, flag)
	return ""
}

// TestAdoptWritesTheScopeTheReadUsed is JMS-78's adopt proof: the card's scope
// is the account and region the one read ran with, taken from the argv the
// process seam recorded, never from a literal in this test.
func TestAdoptWritesTheScopeTheReadUsed(t *testing.T) {
	root, machines := adoptRoot(t)
	fake := &adoptRunner{stdout: adoptDescribe(adoptCLIID, "Scope Probe", "running", "t3.micro", "203.0.113.21")}
	if _, err := adoptRun(AdoptDeps{Store: root, Runner: fake}, adoptCLIID,
		"--account", "prod-profile", "--region", "eu-west-1"); err != nil {
		t.Fatalf("adopt: %v", err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("provider calls = %d; want exactly one", len(fake.calls))
	}
	usedAccount := adoptArgvValue(t, fake.calls[0].Args, "--profile")
	usedRegion := adoptArgvValue(t, fake.calls[0].Args, "--region")

	card := adoptDecode(t, filepath.Join(machines, "scope-probe.yaml"))
	if card.Scope == nil {
		t.Fatal("adopted card has no scope; the read's account and region are written once")
	}
	if card.Scope.Account != usedAccount || card.Scope.Region != usedRegion {
		t.Fatalf("scope = %+v; want the read's (account %q, region %q)", *card.Scope, usedAccount, usedRegion)
	}
}

// TestAdoptRefusesAScopeItCannotName proves the no-guess rule: a read that
// names no single region is refused before the provider is called. A missing
// region keeps the adapter's existing refusal; several regions are this verb's
// refusal, because recording the first would be a guess.
func TestAdoptRefusesAScopeItCannotName(t *testing.T) {
	tests := []struct {
		name string
		args []string
		code string
	}{
		{"no region", []string{adoptCLIID, "--account", "default"}, adoptScopeCode},
		{"two regions", []string{adoptCLIID, "--account", "default", "--region", "us-east-1", "--region", "eu-west-1"}, adoptScopeCode},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root, machines := adoptRoot(t)
			fake := &adoptRunner{stdout: adoptDescribe(adoptCLIID, "GMS Storage 1", "running", "t3.micro", "203.0.113.22")}
			_, err := adoptRun(AdoptDeps{Store: root, Runner: fake}, tc.args...)
			if code := adoptRefusalCode(t, err); code != tc.code {
				t.Fatalf("refusal = %q; want %q", code, tc.code)
			}
			if len(fake.calls) != 0 {
				t.Errorf("provider calls = %d; an unresolvable scope is refused before the read", len(fake.calls))
			}
			if files := adoptFiles(t, machines); len(files) != 0 {
				t.Errorf("machines files = %v; a refused adopt writes nothing", files)
			}
		})
	}
}

// --- JMS-87: one-time scope initialization on a legacy scopeless card ------

// legacyScopeFront is a v1.2.1-shaped card: it carries no scope block, which
// is exactly the card D-4's provider_scope_missing refusal strands.
const legacyScopeFront = `id: legacy-box
name: Legacy Box
adapter: ec2
declared:
  purpose: legacy
  notes: ""
  keep: false
  key_pointer: ssh/legacy-box
  login_user: ubuntu
  port: 22
  route: direct
  hourly_rate: "0.00"
  monthly_rate: "0.00"
  rate_source: manual
  desired_build: ""
observed:
  state: active
  address: 203.0.113.30
  size: t3.micro
  specs: ""
  running_build: ""
  provider_id: i-0123456789abcdef0
change_log:
  - field: state
    verb: observe
    how: probe
`

// legacyScopeBody proves the write re-renders front matter only: the Markdown
// part of the card is carried through untouched.
const legacyScopeBody = "# legacy body\nhands off\n"

// adoptLegacyCard seeds one scopeless legacy card into a fresh store.
func adoptLegacyCard(t *testing.T) (root, machines, path string) {
	t.Helper()
	root, machines = adoptRoot(t)
	path = filepath.Join(machines, "legacy-box.yaml")
	if err := os.WriteFile(path, []byte("---\n"+legacyScopeFront+"---\n"+legacyScopeBody), 0o600); err != nil {
		t.Fatalf("seed legacy card: %v", err)
	}
	return root, machines, path
}

// TestAdoptExistingInitializesScopeOnce is JMS-87's proof: --existing sets the
// card's scope once, appends exactly one change entry, and leaves every other
// card field — declared, observed, identity, body — byte-for-byte as it was.
func TestAdoptExistingInitializesScopeOnce(t *testing.T) {
	root, machines, path := adoptLegacyCard(t)
	before := adoptDecode(t, path)
	if before.Scope != nil {
		t.Fatal("fixture already carries a scope; the card must be legacy-scopeless")
	}
	fake := &adoptRunner{stdout: adoptDescribe(adoptCLIID, "Legacy Box", "running", "t3.micro", "203.0.113.30")}

	out, err := adoptRun(AdoptDeps{Store: root, Runner: fake},
		adoptCLIID, "--existing", "legacy-box", "--account", "prod-profile", "--region", "eu-west-1")
	if err != nil {
		t.Fatalf("adopt --existing: %v", err)
	}

	// The provider id is still the object of exactly one read.
	if len(fake.calls) != 1 {
		t.Fatalf("provider calls = %d; want exactly one", len(fake.calls))
	}
	usedArgv := fake.calls[0].Program + " " + strings.Join(fake.calls[0].Args, " ")

	if files := adoptFiles(t, machines); len(files) != 1 || files[0] != "legacy-box.yaml" {
		t.Fatalf("machines files = %v; existing mode must write no second card", files)
	}
	after := adoptDecode(t, path)
	if after.Scope == nil {
		t.Fatal("card has no scope after --existing initialization")
	}
	if after.Scope.Account != "prod-profile" || after.Scope.Region != "eu-west-1" {
		t.Errorf("scope = %+v; want the resolved account and the one region", *after.Scope)
	}

	if after.ID != before.ID || after.Name != before.Name || after.Adapter != before.Adapter {
		t.Errorf("identity changed: (%q, %q, %q) -> (%q, %q, %q)",
			before.ID, before.Name, before.Adapter, after.ID, after.Name, after.Adapter)
	}
	if !reflect.DeepEqual(after.Declared, before.Declared) {
		t.Errorf("declared changed: %+v -> %+v", before.Declared, after.Declared)
	}
	if !reflect.DeepEqual(after.Observed, before.Observed) {
		t.Errorf("observed changed: %+v -> %+v", before.Observed, after.Observed)
	}
	if len(after.ChangeLog) != len(before.ChangeLog)+1 {
		t.Fatalf("change log has %d entries; want exactly one more than %d", len(after.ChangeLog), len(before.ChangeLog))
	}
	added := after.ChangeLog[len(after.ChangeLog)-1]
	if added.Field != "scope" || added.Verb != "adopt" || added.How != usedArgv {
		t.Errorf("added change = %+v; want field scope, verb adopt and the read's exact argv %q", added, usedArgv)
	}
	kept := after.ChangeLog[:len(after.ChangeLog)-1]
	if !reflect.DeepEqual(kept, before.ChangeLog) {
		t.Errorf("older change entries were rewritten: %+v -> %+v", before.ChangeLog, kept)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read card: %v", err)
	}
	if !strings.HasSuffix(string(data), legacyScopeBody) {
		t.Errorf("card body changed; want it carried through untouched:\n%s", data)
	}
	if !strings.Contains(out, "legacy-box") || !strings.Contains(out, "prod-profile") {
		t.Errorf("stdout = %q; want one line naming the card and the scope", out)
	}
}

// TestAdoptExistingSecondRunRefused proves the initialization is one-time:
// a card that already carries a scope is refused with zero provider calls and
// a byte-identical store.
func TestAdoptExistingSecondRunRefused(t *testing.T) {
	root, _, _ := adoptLegacyCard(t)
	args := []string{adoptCLIID, "--existing", "legacy-box", "--account", "prod-profile", "--region", "eu-west-1"}
	first := &adoptRunner{stdout: adoptDescribe(adoptCLIID, "Legacy Box", "running", "t3.micro", "203.0.113.30")}
	if _, err := adoptRun(AdoptDeps{Store: root, Runner: first}, args...); err != nil {
		t.Fatalf("first initialization: %v", err)
	}
	before := adoptSnapshot(t, root)

	second := &adoptRunner{stdout: first.stdout}
	_, err := adoptRun(AdoptDeps{Store: root, Runner: second}, args...)
	if code := adoptRefusalCode(t, err); code != adoptScopeSetCode {
		t.Fatalf("second run refused with %q; want %q", code, adoptScopeSetCode)
	}
	if len(second.calls) != 0 {
		t.Errorf("second run made %d provider call(s); scope_already_set is decided before the read", len(second.calls))
	}
	after := adoptSnapshot(t, root)
	if len(after) != len(before) {
		t.Fatalf("store files %d -> %d after a refused second run", len(before), len(after))
	}
	for name, sum := range before {
		if after[name] != sum {
			t.Errorf("card %s changed after the refused second run", name)
		}
	}
}

// TestAdoptExistingProviderIDMismatchRefused proves the identity check: the
// positional provider id must be the one the card observed, and a mismatch is
// refused before any provider call or write.
func TestAdoptExistingProviderIDMismatchRefused(t *testing.T) {
	root, _, path := adoptLegacyCard(t)
	before := adoptSnapshot(t, root)
	otherID := "i-0fedcba9876543210"
	fake := &adoptRunner{stdout: adoptDescribe(otherID, "Other Box", "running", "t3.micro", "203.0.113.31")}

	_, err := adoptRun(AdoptDeps{Store: root, Runner: fake},
		otherID, "--existing", "legacy-box", "--account", "prod-profile", "--region", "eu-west-1")
	if code := adoptRefusalCode(t, err); code != adoptProviderMismatchCode {
		t.Fatalf("refusal = %q; want %q", code, adoptProviderMismatchCode)
	}
	if len(fake.calls) != 0 {
		t.Errorf("provider calls = %d; the identity check happens before the read", len(fake.calls))
	}
	after := adoptSnapshot(t, root)
	if len(after) != len(before) {
		t.Fatalf("store files %d -> %d after a refused mismatch", len(before), len(after))
	}
	for name, sum := range before {
		if after[name] != sum {
			t.Errorf("card %s changed after the refused mismatch", name)
		}
	}
	if card := adoptDecode(t, path); card.Scope != nil {
		t.Errorf("card gained a scope %+v after a refused mismatch", *card.Scope)
	}
}

// TestAdoptExistingCardNotFoundRefused proves a missing --existing target is
// refused before any provider call or write.
func TestAdoptExistingCardNotFoundRefused(t *testing.T) {
	root, _, _ := adoptLegacyCard(t)
	before := adoptSnapshot(t, root)
	fake := &adoptRunner{stdout: adoptDescribe(adoptCLIID, "Legacy Box", "running", "t3.micro", "203.0.113.30")}

	_, err := adoptRun(AdoptDeps{Store: root, Runner: fake},
		adoptCLIID, "--existing", "no-such-card", "--account", "prod-profile", "--region", "eu-west-1")
	if code := adoptRefusalCode(t, err); code != adoptExistingMissingCode {
		t.Fatalf("refusal = %q; want %q", code, adoptExistingMissingCode)
	}
	if len(fake.calls) != 0 {
		t.Errorf("provider calls = %d; a missing card is refused before the read", len(fake.calls))
	}
	after := adoptSnapshot(t, root)
	if len(after) != len(before) {
		t.Fatalf("store files %d -> %d after a refused missing card", len(before), len(after))
	}
	for name, sum := range before {
		if after[name] != sum {
			t.Errorf("card %s changed after the refused missing card", name)
		}
	}
}

// TestAdoptExistingRefusesNameOverride is a parent review fix: an ignored
// --name flag was a silent no-op, so existing mode now refuses it before any
// provider call or write.
func TestAdoptExistingRefusesNameOverride(t *testing.T) {
	root, _, _ := adoptLegacyCard(t)
	before := adoptSnapshot(t, root)
	fake := &adoptRunner{stdout: adoptDescribe(adoptCLIID, "Legacy Box", "running", "t3.micro", "203.0.113.30")}
	_, err := adoptRun(AdoptDeps{Store: root, Runner: fake},
		adoptCLIID, "--existing", "legacy-box", "--name", "renamed",
		"--account", "prod-profile", "--region", "eu-west-1")
	if code := adoptRefusalCode(t, err); code != adoptNameWithExistingCode {
		t.Fatalf("refusal code = %q; want %q", code, adoptNameWithExistingCode)
	}
	if len(fake.calls) != 0 {
		t.Errorf("refused run made %d provider call(s); want zero", len(fake.calls))
	}
	after := adoptSnapshot(t, root)
	for name, sum := range before {
		if after[name] != sum {
			t.Errorf("card %s changed after a refused name override", name)
		}
	}
}
