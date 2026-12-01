package adapter_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/adapter"
)

// digitalOceanGoodOptions is the option set a DigitalOcean provider must
// accept: a named context, a repeatable region and a truthful --how.
func digitalOceanGoodOptions() adapter.Options {
	return adapter.Options{
		Account: "dev-context",
		Regions: []string{"ams3", "lon1"},
		How:     "james doctl droplet list --context dev-context",
	}
}

func TestDigitalOceanContract(t *testing.T) {
	var _ adapter.Adapter = adapter.NewDigitalOcean("dev-context", []string{"ams3"})

	got := adapter.NewDigitalOcean("dev-context", []string{"ams3", "lon1"})
	if !reflect.DeepEqual(got.Contract(), adapter.Shared()) {
		t.Fatalf("Contract() = %+v; want the shared four-operation contract %+v", got.Contract(), adapter.Shared())
	}

	obs, err := got.Observe(digitalOceanGoodOptions())
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	wantFacts := adapter.DigitalOceanFacts()
	if !reflect.DeepEqual(obs.Facts, wantFacts) {
		t.Errorf("Observe facts = %v; want the canned Droplet facts %v", obs.Facts, wantFacts)
	}
	if err := obs.Validate(); err != nil {
		t.Errorf("Observation.Validate: %v", err)
	}
	if obs.How != digitalOceanGoodOptions().How {
		t.Errorf("Observe How = %q; want the caller's --how %q", obs.How, digitalOceanGoodOptions().How)
	}

	proposals, err := got.Propose(digitalOceanGoodOptions())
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
		if p.How != digitalOceanGoodOptions().How {
			t.Errorf("proposal %s How = %q; want %q", p.Field, p.How, digitalOceanGoodOptions().How)
		}
		if p.From != "" {
			t.Errorf("proposal %s From = %q; a provider with no card has no current value", p.Field, p.From)
		}
	}
}

func TestDigitalOceanNameIsRegistered(t *testing.T) {
	if adapter.DigitalOceanName != "digitalocean" {
		t.Errorf("DigitalOceanName = %q; want %q", adapter.DigitalOceanName, "digitalocean")
	}
	if got, want := adapter.KnownDigitalOcean(), []string{"digitalocean"}; !reflect.DeepEqual(got, want) {
		t.Errorf("KnownDigitalOcean() = %v; want %v", got, want)
	}

	regions := []string{"ams3", "lon1"}
	got := adapter.NewDigitalOcean("  dev-context  ", regions)
	if got.Account != "dev-context" {
		t.Errorf("Account = %q; want the trimmed context name %q", got.Account, "dev-context")
	}
	if !reflect.DeepEqual(got.Regions, regions) {
		t.Errorf("Regions = %v; want %v", got.Regions, regions)
	}
	regions[0] = "nyc3"
	if !reflect.DeepEqual(got.Regions, []string{"ams3", "lon1"}) {
		t.Errorf("Regions = %v; want the constructor to copy the slice", got.Regions)
	}

	// The constructor is a value constructor, not a validator: an empty account
	// or region set is accepted here and refused later by Validate.
	if adapter.NewDigitalOcean("", nil) == nil {
		t.Error("NewDigitalOcean rejected an empty account instead of accepting the value")
	}
}

func TestDigitalOceanCountsReadsAndSkipsOnRefusal(t *testing.T) {
	a := adapter.NewDigitalOcean("dev-context", []string{"ams3"})

	// A refused account is a validation refusal, not a read.
	if _, err := a.Observe(adapter.Options{Account: strings.Repeat("aB3", 10), Regions: []string{"ams3"}, How: "james doctl droplet list"}); err == nil {
		t.Fatal("secret-shaped context was accepted")
	}
	if n := a.ReadCalls.Load(); n != 0 {
		t.Fatalf("ReadCalls = %d after a refusal; want 0", n)
	}

	if _, err := a.Observe(adapter.Options{Account: "dev-context", Regions: []string{"ams3"}}); err == nil {
		t.Fatal("observe without --how was accepted")
	}
	if n := a.ReadCalls.Load(); n != 0 {
		t.Fatalf("ReadCalls = %d after a missing --how; want 0", n)
	}

	if _, err := a.Observe(digitalOceanGoodOptions()); err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if n := a.ReadCalls.Load(); n != 1 {
		t.Fatalf("ReadCalls = %d after one read; want 1", n)
	}
	if !reflect.DeepEqual(a.ReadRegions, []string{"ams3", "lon1"}) {
		t.Errorf("ReadRegions = %v; want the repeatable region slugs %v", a.ReadRegions, []string{"ams3", "lon1"})
	}

	a.DenyAllReads = true
	if _, err := a.Observe(digitalOceanGoodOptions()); !errors.Is(err, adapter.ErrDeniedRead) {
		t.Fatalf("Observe on a denying provider = %v; want ErrDeniedRead", err)
	}
	if n := a.ReadCalls.Load(); n != 2 {
		t.Fatalf("ReadCalls = %d after a denied read; want 2", n)
	}
}

func TestDigitalOceanRefusesSecretValues(t *testing.T) {
	// A deliberately synthetic opaque string: long, unbroken, mixed classes,
	// but not a credential. It exists only to trigger the shape check.
	opaque := strings.Repeat("aB3", 10)
	if !adapter.SecretShaped(opaque) {
		t.Fatal("the synthetic value was not recognised as secret-shaped")
	}

	cases := []struct {
		name      string
		opt       adapter.Options
		wantField string
	}{
		{"account", adapter.Options{Account: opaque, Regions: []string{"ams3"}}, adapter.AccountFlag},
		{"region", adapter.Options{Account: "dev-context", Regions: []string{opaque}, How: "james doctl droplet list"}, adapter.RegionFlag},
		{"how", adapter.Options{Account: "dev-context", Regions: []string{"ams3"}, How: "james doctl droplet " + opaque}, adapter.HowFlag},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := adapter.NewDigitalOcean("dev-context", []string{"ams3"})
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

func TestDigitalOceanPlanIsTwoStep(t *testing.T) {
	a := adapter.NewDigitalOcean("dev-context", []string{"ams3"})
	if _, err := a.Start(adapter.Options{Account: "dev-context", Regions: []string{"ams3"}}); err == nil {
		t.Fatal("Start without a plan id was accepted")
	}
	if _, err := a.Stop(adapter.Options{Account: "dev-context", PlanID: "plan-1"}); err == nil {
		t.Fatal("Stop without confirmation was accepted")
	}

	start, err := a.Start(adapter.Options{Account: "dev-context", Regions: []string{"ams3"}, PlanID: "plan-1", Yes: true})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if start.ID != "plan-1" || start.Operation != adapter.StartOp {
		t.Errorf("Start plan = %+v; want id plan-1 and operation %q", start, adapter.StartOp)
	}
	stop, err := a.Stop(adapter.Options{Account: "dev-context", Regions: []string{"ams3"}, PlanID: "plan-1", Yes: true})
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

func TestDigitalOceanFactsAreCopies(t *testing.T) {
	a := adapter.NewDigitalOcean("dev-context", []string{"ams3"})
	obs, err := a.Observe(digitalOceanGoodOptions())
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	for field := range obs.Facts {
		delete(obs.Facts, field)
	}
	if len(obs.Facts) != 0 {
		t.Fatalf("deleting from one result changed the next read: %v", obs.Facts)
	}
	again, err := a.Observe(digitalOceanGoodOptions())
	if err != nil {
		t.Fatalf("second Observe: %v", err)
	}
	if !reflect.DeepEqual(again.Facts, adapter.DigitalOceanFacts()) {
		t.Errorf("second Observe facts = %v; want the canned table %v", again.Facts, adapter.DigitalOceanFacts())
	}

	a.Facts = map[string]string{"state": "stopped"}
	got, err := a.Observe(digitalOceanGoodOptions())
	if err != nil {
		t.Fatalf("Observe with a test table: %v", err)
	}
	if got.Facts["state"] != "stopped" {
		t.Errorf("state = %q; want the test table's stopped", got.Facts["state"])
	}
	if _, leaked := got.Facts["address"]; leaked {
		t.Error("a partial test table still reported a default address")
	}
}

func TestDigitalOceanFactsAreFresh(t *testing.T) {
	first := adapter.DigitalOceanFacts()
	first["state"] = "destroyed"
	second := adapter.DigitalOceanFacts()
	if second["state"] != "active" {
		t.Fatalf("DigitalOceanFacts returned a shared map: second state = %q", second["state"])
	}
}

// TestNoSecretInFlagOrHow proves the public surface carries no credential
// anywhere: no flag name, operation name or provider name is credential-shaped,
// no canned fact looks like one, and a truthful --how naming the CLI context
// passes the shared gate.
func TestNoSecretInFlagOrHow(t *testing.T) {
	forbidden := []string{"key", "token", "secret", "password", "credential", "auth"}
	check := func(label string, names []string) {
		t.Helper()
		for _, name := range names {
			lower := strings.ToLower(name)
			for _, word := range forbidden {
				if strings.Contains(lower, word) {
					t.Errorf("%s name %q is credential-shaped", label, name)
				}
			}
		}
	}
	check("flag", adapter.Flags())
	check("operation", adapter.Operations())
	check("provider name", adapter.KnownDigitalOcean())

	for field, value := range adapter.DigitalOceanFacts() {
		if adapter.SecretShaped(value) {
			t.Errorf("canned fact %q = %q looks like a credential", field, value)
		}
		for _, word := range forbidden {
			if strings.Contains(strings.ToLower(value), word) {
				t.Errorf("canned fact %q = %q contains the credential word %q", field, value, word)
			}
		}
	}

	how := "james doctl droplet list --context dev-context"
	if adapter.SecretShaped(how) {
		t.Errorf("a truthful --how naming a context is refused: %q", how)
	}
	if err := adapter.Validate(adapter.ObserveOp, adapter.Options{
		Account: "dev-context", Regions: []string{"ams3"}, How: how,
	}); err != nil {
		t.Errorf("Validate refused the truthful --how %q: %v", how, err)
	}
}
