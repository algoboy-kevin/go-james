package cmd

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/algoboy-kevin/go-james/internal/runner"
)

// scopedDraft renders one draft card exactly as `james new` writes it: a scope
// naming where the machine lives, a size from the catalog spec, and no provider
// id, because no instance exists yet.
func scopedDraft(id, account, region string) string {
	return fmt.Sprintf(`---
id: %s
name: prod web
adapter: aws
declared:
  key_pointer: ~/.ssh/web-1.pem
  rate_source: manual
observed:
  size: t4g.small
scope:
  account: %s
  region: %s
change_log: []
---
`, id, account, region)
}

// taggedInstance renders the describe-instances payload of one instance that
// carries the card tag the printed provisioning command writes.
func taggedInstance(cardID, instanceID string) string {
	return fmt.Sprintf(`{
  "Reservations": [
    {"Instances": [
      {
        "InstanceId": %q,
        "InstanceType": "t4g.small",
        "PublicIpAddress": "203.0.113.10",
        "State": {"Name": "running"},
        "Tags": [
          {"Key": "Name", "Value": "prod web"},
          {"Key": "james:id", "Value": %q}
        ]
      }
    ]}
  ]
}`, instanceID, cardID)
}

// TestSyncProposesAdoptingTheTaggedInstance is R56.2: the instance the printed
// command tagged with the draft card's id is proposed as an adoption into that
// card, and the read that found it is a describe, never a write.
func TestSyncProposesAdoptingTheTaggedInstance(t *testing.T) {
	store := newStore(map[string]string{
		"machines/aws-web-1.yaml": scopedDraft("aws-web-1", "default", testRegion),
	})
	before := treeBytes(t, store)
	fake := &scriptedRunner{results: []runner.Result{{Stdout: []byte(taggedInstance("aws-web-1", testProviderID))}}}

	stdout, _, err := executeSync(SyncDeps{Store: store, Now: time.Unix(0, 0).UTC(), Runner: fake},
		"--adapter", "aws", "--account", "default", "--region", testRegion)
	if err != nil {
		t.Fatalf("sync on a tagged draft: %v", err)
	}
	if !strings.Contains(stdout, "adopt provider_id -> "+testProviderID) {
		t.Fatalf("sync did not propose the adoption:\n%s", stdout)
	}
	if !strings.Contains(stdout, "fix: james observe machines/aws-web-1.yaml provider_id="+testProviderID) {
		t.Fatalf("the adoption does not name the verb that records it:\n%s", stdout)
	}
	// The read is the region-wide describe: no --instance-ids, no billed call.
	if len(fake.calls) != 1 {
		t.Fatalf("runner calls = %d, want exactly one read", len(fake.calls))
	}
	got := strings.Join(fake.calls[0].Args, " ")
	want := "--profile default --region " + testRegion + " ec2 describe-instances --output json"
	if got != want {
		t.Errorf("argv = %q, want %q", got, want)
	}
	for _, mutating := range []string{"run-instances", "start-instances", "stop-instances", "terminate-instances", "create"} {
		if strings.Contains(got, mutating) {
			t.Fatalf("sync issued a mutating argv: %q", got)
		}
	}
	if !sameTree(before, treeBytes(t, store)) {
		t.Fatal("sync changed the store")
	}
}

// TestSyncAdoptionIsCarriedInTheEnvelope proves the adoption is a normal
// proposals member, so the frozen --json surface carries it without a contract
// change.
func TestSyncAdoptionIsCarriedInTheEnvelope(t *testing.T) {
	store := newStore(map[string]string{
		"machines/aws-web-1.yaml": scopedDraft("aws-web-1", "default", testRegion),
	})
	fake := &scriptedRunner{results: []runner.Result{{Stdout: []byte(taggedInstance("aws-web-1", testProviderID))}}}

	stdout, _, err := executeSync(SyncDeps{Store: store, Now: time.Unix(0, 0).UTC(), Runner: fake},
		"--adapter", "aws", "--account", "default", "--region", testRegion, "--json")
	if err != nil {
		t.Fatalf("sync --json: %v", err)
	}
	for _, want := range []string{
		`"field":"provider_id"`,
		`"to":"` + testProviderID + `"`,
		`"card":"machines/aws-web-1.yaml"`,
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("the envelope does not carry %s:\n%s", want, stdout)
		}
	}
}

// TestSyncDoesNotAdoptAnInstanceAnotherCardOwns keeps the ownership rule: an
// instance a card already names is never proposed for a second card, whatever
// its tags say.
func TestSyncDoesNotAdoptAnInstanceAnotherCardOwns(t *testing.T) {
	owned := fmt.Sprintf(`---
id: aws-other-1
name: other
adapter: aws
declared:
  rate_source: manual
observed:
  state: active
  provider_id: %s
scope:
  account: default
  region: %s
change_log: []
---
`, testProviderID, testRegion)
	store := newStore(map[string]string{
		"machines/aws-other-1.yaml": owned,
		"machines/aws-web-1.yaml":   scopedDraft("aws-web-1", "default", testRegion),
	})
	fake := &scriptedRunner{results: []runner.Result{
		{Stdout: []byte(taggedInstance("aws-web-1", testProviderID))},
		{Stdout: []byte(taggedInstance("aws-web-1", testProviderID))},
	}}

	stdout, _, err := executeSync(SyncDeps{Store: store, Now: time.Unix(0, 0).UTC(), Runner: fake},
		"--adapter", "aws", "--account", "default", "--region", testRegion)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if strings.Contains(stdout, "adopt provider_id ->") {
		t.Fatalf("sync proposed adopting an instance another card owns:\n%s", stdout)
	}
	if !strings.Contains(stdout, "already belongs to card") {
		t.Fatalf("sync did not explain the ownership refusal:\n%s", stdout)
	}
}

// TestSyncDraftWithNoMatchingTagKeepsTheSkip pins the no-match case: the draft
// still reads no instance, and the output says why instead of proposing one.
func TestSyncDraftWithNoMatchingTagKeepsTheSkip(t *testing.T) {
	store := newStore(map[string]string{
		"machines/aws-web-1.yaml": scopedDraft("aws-web-1", "default", testRegion),
	})
	fake := &scriptedRunner{results: []runner.Result{{Stdout: []byte(taggedInstance("someone-else", testProviderID))}}}

	stdout, _, err := executeSync(SyncDeps{Store: store, Now: time.Unix(0, 0).UTC(), Runner: fake},
		"--adapter", "aws", "--account", "default", "--region", testRegion)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if strings.Contains(stdout, "adopt provider_id ->") {
		t.Fatalf("sync adopted an instance whose tag names another card:\n%s", stdout)
	}
	if !strings.Contains(stdout, "no instance carries james:id=aws-web-1") {
		t.Fatalf("sync did not explain the miss:\n%s", stdout)
	}
}

// TestSyncScopelessDraftStillReadsNothing keeps the pre-R56 rule intact: a card
// that cannot say where it lives is never sent to a provider, so the tag match
// cannot turn a scopeless draft into a read.
func TestSyncScopelessDraftStillReadsNothing(t *testing.T) {
	store := newStore(map[string]string{
		"machines/aws-draft.yaml": card("aws", map[string]string{}, "2026-12-01T00:00:00Z"),
	})
	fake := &scriptedRunner{}

	stdout, _, err := executeSync(SyncDeps{Store: store, Now: time.Unix(0, 0).UTC(), Runner: fake},
		"--adapter", "aws", "--account", "default", "--region", testRegion)
	if err != nil {
		t.Fatalf("sync on a scopeless draft: %v", err)
	}
	if len(fake.calls) != 0 {
		t.Fatalf("runner calls = %d; a card with no scope must not reach a provider", len(fake.calls))
	}
	if !strings.Contains(stdout, "no provider_id") {
		t.Fatalf("the scopeless draft lost its skip line:\n%s", stdout)
	}
}
