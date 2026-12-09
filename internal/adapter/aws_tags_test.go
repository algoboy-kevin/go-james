package adapter_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

// tagReadPayload lists two instances: one tagged with the card id the printed
// command writes, one carrying only a Name tag. It is the payload the tag read
// must map, not a fixture the adapter could special-case.
const tagReadPayload = `{
  "Reservations": [
    {"Instances": [
      {
        "InstanceId": "i-0123456789abcdef0",
        "InstanceType": "t4g.small",
        "State": {"Name": "running"},
        "Tags": [
          {"Key": "Name", "Value": "prod web"},
          {"Key": "james:id", "Value": "aws-web-1"}
        ]
      },
      {
        "InstanceId": "i-0fedcba9876543210",
        "InstanceType": "m6i.large",
        "State": {"Name": "stopped"},
        "Tags": [{"Key": "Name", "Value": "someone else"}]
      }
    ]}
  ]
}`

// tagReadOptions is the read the sync draft path issues.
func tagReadOptions() adapter.Options {
	return adapter.Options{
		Account: "default",
		Regions: []string{"us-east-1"},
		How:     "james sync --adapter aws",
	}
}

// TestTaggedInstancesReadsTheCardTag is R56.2's read half: one region-wide
// describe, mapped to the james:id tag each instance carries, and a read that
// never builds a mutating argv.
func TestTaggedInstancesReadsTheCardTag(t *testing.T) {
	fake := &fakeRunner{results: []runner.Result{{Stdout: []byte(tagReadPayload)}}}
	a := adapter.NewAWSWithRunner("default", []string{"us-east-1"}, fake)

	instances, how, err := a.TaggedInstances(tagReadOptions())
	if err != nil {
		t.Fatalf("TaggedInstances: %v", err)
	}
	if len(instances) != 2 {
		t.Fatalf("instances = %d, want 2", len(instances))
	}
	byID := map[string]adapter.TaggedInstance{}
	for _, instance := range instances {
		byID[instance.ID] = instance
	}
	if got := byID["i-0123456789abcdef0"]; got.CardID != "aws-web-1" || got.State != "active" {
		t.Fatalf("tagged instance = %+v, want card aws-web-1 active", got)
	}
	if got := byID["i-0fedcba9876543210"]; got.CardID != "" || got.State != "stopped" {
		t.Fatalf("untagged instance = %+v, want no card id and stopped", got)
	}
	wantHow := "aws --profile default --region us-east-1 ec2 describe-instances --output json"
	if how != wantHow {
		t.Fatalf("how = %q, want %q", how, wantHow)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("runner calls = %d, want 1", len(fake.calls))
	}
	argv := strings.Join(fake.calls[0].Args, " ")
	for _, mutating := range []string{"run-instances", "start-instances", "stop-instances", "terminate-instances"} {
		if strings.Contains(argv, mutating) {
			t.Fatalf("the tag read built a mutating argv: %q", argv)
		}
	}
	if strings.Contains(argv, "--instance-ids") {
		t.Fatalf("the tag read addressed one instance: %q", argv)
	}
}

// TestTaggedInstancesRefusesWithoutATagTable keeps the fake honest: an adapter
// with no runner holds no tags, so it says so instead of reporting an empty
// account as if it had read one.
func TestTaggedInstancesRefusesWithoutATagTable(t *testing.T) {
	a := adapter.NewAWS("default", []string{"us-east-1"})
	_, _, err := a.TaggedInstances(tagReadOptions())
	if err == nil {
		t.Fatal("the in-process fake answered a tag read")
	}
	var refusal adapter.Refusal
	if !errors.As(err, &refusal) || refusal.Code != adapter.TagReadUnsupportedCode {
		t.Fatalf("refusal = %v, want %q", err, adapter.TagReadUnsupportedCode)
	}
}

// TestTaggedInstancesDenialIsNotAbsence proves a refused read is reported as a
// denial, never as an account with no instances.
func TestTaggedInstancesDenialIsNotAbsence(t *testing.T) {
	denied := runner.Result{RC: 1, Stderr: []byte("An error occurred (UnauthorizedOperation)")}
	fake := &fakeRunner{results: []runner.Result{denied}}
	a := adapter.NewAWSWithRunner("default", []string{"us-east-1"}, fake)

	_, _, err := a.TaggedInstances(tagReadOptions())
	if !errors.Is(err, adapter.ErrDeniedRead) {
		t.Fatalf("err = %v, want ErrDeniedRead", err)
	}
}

// TestCardOwnerMatchesExactlyOneInstance pins the match rule: one instance for
// a card id is the card's machine, none is a miss, and two is an ambiguity james
// refuses to resolve.
func TestCardOwnerMatchesExactlyOneInstance(t *testing.T) {
	one := []adapter.TaggedInstance{{ID: "i-0123456789abcdef0", CardID: "aws-web-1"}}
	if got, ok, ambiguous := adapter.CardOwner(one, "aws-web-1"); !ok || ambiguous || got.ID != "i-0123456789abcdef0" {
		t.Fatalf("CardOwner(one) = %+v, %v, %v", got, ok, ambiguous)
	}
	if _, ok, ambiguous := adapter.CardOwner(one, "aws-other-1"); ok || ambiguous {
		t.Fatal("CardOwner matched another card's id")
	}
	two := append(one, adapter.TaggedInstance{ID: "i-0fedcba9876543210", CardID: "aws-web-1"})
	if _, ok, ambiguous := adapter.CardOwner(two, "aws-web-1"); ok || !ambiguous {
		t.Fatalf("CardOwner(two) = ok %v ambiguous %v, want an ambiguity", ok, ambiguous)
	}
	if _, ok, ambiguous := adapter.CardOwner(one, ""); ok || ambiguous {
		t.Fatal("CardOwner matched an empty card id")
	}
}
