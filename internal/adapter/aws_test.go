package adapter_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/adapter"
)

// awsGoodOptions is the option set a provider must accept: a named account, a
// repeatable region and a truthful --how.
func awsGoodOptions() adapter.Options {
	return adapter.Options{
		Account: "dev-profile",
		Regions: []string{"us-east-1"},
		How:     "aws ec2 describe-instances --profile dev-profile",
	}
}

func TestAWSAdapterContract(t *testing.T) {
	var _ adapter.Adapter = adapter.NewAWS("dev-profile", []string{"us-east-1"})

	got := adapter.NewAWS("dev-profile", []string{"us-east-1"})
	if !reflect.DeepEqual(got.Contract(), adapter.Shared()) {
		t.Fatalf("Contract() = %+v; want the shared four-operation contract %+v", got.Contract(), adapter.Shared())
	}

	obs, err := got.Observe(awsGoodOptions())
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	wantFacts := adapter.DefaultFacts()
	if !reflect.DeepEqual(obs.Facts, wantFacts) {
		t.Errorf("Observe facts = %v; want the canned EC2 facts %v", obs.Facts, wantFacts)
	}
	if err := obs.Validate(); err != nil {
		t.Errorf("Observation.Validate: %v", err)
	}
	if obs.How != awsGoodOptions().How {
		t.Errorf("Observe How = %q; want the caller's --how %q", obs.How, awsGoodOptions().How)
	}

	proposals, err := got.Propose(awsGoodOptions())
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if len(proposals) != len(wantFacts) {
		t.Fatalf("Propose returned %d changes; want %d", len(proposals), len(wantFacts))
	}
	for _, p := range proposals {
		if p.Field == "" || p.To == "" {
			t.Errorf("proposal = %+v; want a field and a value", p)
		}
		if p.How != awsGoodOptions().How {
			t.Errorf("proposal %s How = %q; want %q", p.Field, p.How, awsGoodOptions().How)
		}
		if p.From != "" {
			t.Errorf("proposal %s From = %q; a provider with no card has no current value", p.Field, p.From)
		}
	}
}

func TestAWSCountsReadsAndSkipsOnRefusal(t *testing.T) {
	a := adapter.NewAWS("dev-profile", []string{"us-east-1"})

	// A refused account is a validation refusal, not a read.
	if _, err := a.Observe(adapter.Options{Account: strings.Repeat("aB3", 10), Regions: []string{"us-east-1"}, How: "aws ec2 describe-instances"}); err == nil {
		t.Fatal("secret-shaped account was accepted")
	}
	if n := a.ReadCalls.Load(); n != 0 {
		t.Fatalf("ReadCalls = %d after a refusal; want 0", n)
	}

	if _, err := a.Observe(adapter.Options{Account: "dev-profile", Regions: []string{"us-east-1"}}); err == nil {
		t.Fatal("observe without --how was accepted")
	}
	if n := a.ReadCalls.Load(); n != 0 {
		t.Fatalf("ReadCalls = %d after a missing --how; want 0", n)
	}

	if _, err := a.Observe(awsGoodOptions()); err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if n := a.ReadCalls.Load(); n != 1 {
		t.Fatalf("ReadCalls = %d after one read; want 1", n)
	}

	a.DenyAllReads = true
	if _, err := a.Observe(awsGoodOptions()); !errors.Is(err, adapter.ErrDeniedRead) {
		t.Fatalf("Observe on a denying provider = %v; want ErrDeniedRead", err)
	}
	if n := a.ReadCalls.Load(); n != 2 {
		t.Fatalf("ReadCalls = %d after a denied read; want 2", n)
	}
}

func TestAWSRefusesSecretValues(t *testing.T) {
	// A deliberately synthetic opaque string: long, unbroken, mixed classes,
	// but not a credential. It exists only to trigger the shape check.
	opaque := strings.Repeat("aB3", 10)
	if !adapter.SecretShaped(opaque) {
		t.Fatal("the synthetic value was not recognised as secret-shaped")
	}

	cases := []struct {
		name      string
		op        string
		opt       adapter.Options
		wantField string
	}{
		{"account", adapter.ObserveOp, adapter.Options{Account: opaque, Regions: []string{"us-east-1"}}, adapter.AccountFlag},
		{"region", adapter.ObserveOp, adapter.Options{Account: "dev-profile", Regions: []string{opaque}, How: "aws ec2 describe-instances"}, adapter.RegionFlag},
		{"how", adapter.ObserveOp, adapter.Options{Account: "dev-profile", Regions: []string{"us-east-1"}, How: "aws describe " + opaque}, adapter.HowFlag},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := adapter.NewAWS("dev-profile", []string{"us-east-1"})
			_, err := a.Observe(tc.opt)
			refusal, ok := err.(adapter.Refusal)
			if !ok {
				t.Fatalf("Observe = %v; want adapter.Refusal", err)
			}
			if refusal.Code != adapter.SecretValueCode || refusal.Field != tc.wantField {
				t.Errorf("refusal = %+v; want code %q and field %q", refusal, adapter.SecretValueCode, tc.wantField)
			}
			if strings.Contains(err.Error(), opaque) {
				t.Error("the refusal echoed the refused value")
			}
			if n := a.ReadCalls.Load(); n != 0 {
				t.Errorf("ReadCalls = %d after a refusal; want 0", n)
			}
		})
	}
}

func TestAWSUnknownAdapter(t *testing.T) {
	got, err := adapter.NewAdapter("not-a-provider", "dev", []string{"ams3"})
	if err == nil {
		t.Fatalf("NewAdapter(not-a-provider) = %+v; want a refusal", got)
	}
	if !strings.Contains(err.Error(), "not-a-provider") {
		t.Errorf("refusal %q does not name the refused adapter", err)
	}
	want := []string{"aws", adapter.DigitalOceanName}
	if !reflect.DeepEqual(adapter.KnownAdapters(), want) {
		t.Errorf("KnownAdapters() = %v; want %v", adapter.KnownAdapters(), want)
	}
	if _, err := adapter.NewAdapter(adapter.DigitalOceanName, "dev", []string{"ams3"}); err != nil {
		t.Errorf("NewAdapter(digitalocean) refused after registry wiring: %v", err)
	}
}

func TestAWSPlanIsTwoStep(t *testing.T) {
	a := adapter.NewAWS("dev-profile", []string{"us-east-1"})
	if _, err := a.Start(adapter.Options{Account: "dev-profile", Regions: []string{"us-east-1"}}); err == nil {
		t.Fatal("Start without a plan id was accepted")
	}
	if _, err := a.Stop(adapter.Options{Account: "dev-profile", PlanID: "plan-1"}); err == nil {
		t.Fatal("Stop without confirmation was accepted")
	}

	start, err := a.Start(adapter.Options{Account: "dev-profile", Regions: []string{"us-east-1"}, PlanID: "plan-1", Yes: true})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if start.ID != "plan-1" || start.Operation != adapter.StartOp {
		t.Errorf("Start plan = %+v; want id plan-1 and operation %q", start, adapter.StartOp)
	}
	stop, err := a.Stop(adapter.Options{Account: "dev-profile", Regions: []string{"us-east-1"}, PlanID: "plan-1", Yes: true})
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if stop.ID != "plan-1" || stop.Operation != adapter.StopOp {
		t.Errorf("Stop plan = %+v; want id plan-1 and operation %q", stop, adapter.StopOp)
	}
	if start.Summary == "" || stop.Summary == "" {
		t.Errorf("plan summaries must be printable: %q %q", start.Summary, stop.Summary)
	}
}

func TestAWSCannedFactsAreCopies(t *testing.T) {
	a := adapter.NewAWS("dev-profile", []string{"us-east-1"})
	obs, err := a.Observe(awsGoodOptions())
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	for field := range obs.Facts {
		delete(obs.Facts, field)
	}
	if len(obs.Facts) != 0 {
		t.Fatalf("deleting from one result changed the next read: %v", obs.Facts)
	}
	again, err := a.Observe(awsGoodOptions())
	if err != nil {
		t.Fatalf("second Observe: %v", err)
	}
	if !reflect.DeepEqual(again.Facts, adapter.DefaultFacts()) {
		t.Errorf("second Observe facts = %v; want the canned table %v", again.Facts, adapter.DefaultFacts())
	}

	a.Facts = map[string]string{"state": "stopped"}
	if _, err := a.Observe(awsGoodOptions()); err != nil {
		t.Fatalf("Observe with a test table: %v", err)
	}
	got, err := a.Observe(awsGoodOptions())
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if got.Facts["state"] != "stopped" {
		t.Errorf("state = %q; want the test table's stopped", got.Facts["state"])
	}
	if _, leaked := got.Facts["address"]; leaked {
		t.Error("a partial test table still reported a default address")
	}
}

func TestDefaultFactsIsFresh(t *testing.T) {
	first := adapter.DefaultFacts()
	first["state"] = "destroyed"
	second := adapter.DefaultFacts()
	if second["state"] != "active" {
		t.Fatalf("DefaultFacts returned a shared map: second state = %q", second["state"])
	}
}
