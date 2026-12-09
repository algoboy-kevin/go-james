package adapter_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/propose"
)

// stubProvider is the third provider R20 asks for: a two-line implementation of
// the same four operations and the same one flag set, with no real backend. It
// exists to prove that adding a provider needs no new verb and no new state
// model (PRD §13 requirement 20, ARCHITECTURE A8): the contract suite and the
// shared Validate gate must run against it unchanged.
//
// Unlike the DigitalOcean fake it holds two values, so its propose path has a
// current value to compare against rather than reporting everything as new.
type stubProvider struct {
	writes *int
}

func newStubProvider() *stubProvider { return &stubProvider{writes: new(int)} }

var _ adapter.Adapter = newStubProvider()

// Contract returns the shared four-operation contract.
func (s *stubProvider) Contract() adapter.Contract { return adapter.Shared() }

// Observe validates the call and returns canned Droplet-shaped facts with the
// source that saw them.
func (s *stubProvider) Observe(opt adapter.Options) (adapter.Observation, error) {
	if err := adapter.Validate(adapter.ObserveOp, opt); err != nil {
		return adapter.Observation{}, err
	}
	return adapter.Observation{
		Facts: map[string]string{
			"state":          "active",
			"size":           "s-1vcpu-1gb",
			"region":         "test-stub",
			"running_build":  "stub-1.0.0",
			"cost_per_month": "0.00 USD",
		},
		How: "stub droplets list",
	}, nil
}

// Propose validates the call and diffs the observed state against a fixed
// previous value, so the change is real rather than an artifact of an empty
// card.
func (s *stubProvider) Propose(opt adapter.Options) ([]adapter.Proposal, error) {
	if err := adapter.Validate(adapter.ProposeOp, opt); err != nil {
		return nil, err
	}
	if strings.TrimSpace(opt.How) == "" {
		return nil, adapter.Refusal{
			Code:    adapter.HowRequiredCode,
			Field:   adapter.HowFlag,
			Message: "a proposal without a source is not an observation",
			Fix:     "pass --how <command or API>",
		}
	}
	obs, err := s.Observe(opt)
	if err != nil {
		return nil, err
	}
	changes := propose.Diff(propose.Values{"state": "stopped"}, propose.Values(obs.Facts), obs.How)
	out := make([]adapter.Proposal, 0, len(changes))
	for _, change := range changes {
		out = append(out, adapter.Proposal{Change: change})
	}
	return out, nil
}

// Start validates the two-step plan gate and returns the printed plan.
func (s *stubProvider) Start(opt adapter.Options) (adapter.Plan, error) {
	return s.plan(adapter.StartOp, opt)
}

// Stop validates the two-step plan gate and returns the printed plan.
func (s *stubProvider) Stop(opt adapter.Options) (adapter.Plan, error) {
	return s.plan(adapter.StopOp, opt)
}

// Destroy is the additive contract method for the third-provider proof.
func (s *stubProvider) Destroy(opt adapter.Options) (adapter.Plan, error) {
	return s.plan(adapter.DestroyOp, opt)
}

// Provision is the additive rendering method (R58). The stub renders a
// two-line provider-neutral fixture, which proves adding a provider needs no
// change to the CLI's printing path.
func (s *stubProvider) Provision(card model.Card, in adapter.ProvisionInput) (adapter.Provision, error) {
	return adapter.Provision{Operation: in.Op, Command: "stub create " + card.ID}, nil
}

// plan applies the shared plan gate and counts the write only after the owner
// has confirmed the exact plan.
func (s *stubProvider) plan(op string, opt adapter.Options) (adapter.Plan, error) {
	if err := adapter.Validate(op, opt); err != nil {
		return adapter.Plan{}, err
	}
	*s.writes = *s.writes + 1
	return adapter.Plan{ID: opt.PlanID, Operation: op, Summary: "stub " + op + " for " + opt.Account}, nil
}

// call runs one operation of an adapter and returns its error, so the stub and
// the DigitalOcean adapter can be driven through the same method names.
func call(t *testing.T, a adapter.Adapter, method string, opt adapter.Options) error {
	t.Helper()
	switch method {
	case adapter.ObserveOp:
		_, err := a.Observe(opt)
		return err
	case adapter.ProposeOp:
		_, err := a.Propose(opt)
		return err
	case adapter.StartOp:
		_, err := a.Start(opt)
		return err
	case adapter.StopOp:
		_, err := a.Stop(opt)
		return err
	default:
		t.Fatalf("unknown operation %q", method)
		return nil
	}
}

// refusalCode returns the refusal code of an error and whether it is one. A
// nil error is not a refusal; any other error is a wiring failure in the
// provider under test.
func refusalCode(t *testing.T, label string, err error) (code string, refused bool) {
	t.Helper()
	if err == nil {
		return "", false
	}
	refusal, ok := err.(adapter.Refusal)
	if !ok {
		t.Fatalf("%s returned %T, not adapter.Refusal: %v", label, err, err)
	}
	return refusal.Code, true
}

// TestThirdProviderStubProof proves the DigitalOcean adapter and a stub third
// provider are interchangeable: same contract and flag set, same refusal class
// for the same inputs, same two-step write gate, and no verb or state-model
// change between them (R10.2, R10.3, R20.1).
func TestThirdProviderStubProof(t *testing.T) {
	prov := newStubProvider()
	do := adapter.NewDigitalOcean("dev-context", []string{"ams3"})

	// Both providers expose the shared four-operation contract and the same
	// flag names, including repeatable --region and no credential-shaped flag.
	if !reflect.DeepEqual(prov.Contract(), do.Contract()) {
		t.Fatalf("contracts differ: stub %+v vs digitalocean %+v", prov.Contract(), do.Contract())
	}
	if !reflect.DeepEqual(prov.Contract(), adapter.Shared()) {
		t.Fatalf("stub contract = %+v; want the shared contract %+v", prov.Contract(), adapter.Shared())
	}
	for _, forbidden := range []string{"api_key", "access_token", "password", "secret_key", "key", "token"} {
		if contains(do.Contract().Flags, forbidden) || contains(prov.Contract().Flags, forbidden) {
			t.Fatalf("a provider exposes credential-shaped flag %q", forbidden)
		}
	}

	// The shared Validate gate must refuse the same options the same way for
	// both: a provider that skips a check would change the verb surface.
	cases := []struct {
		name   string
		method string
		opt    adapter.Options
	}{
		{"observe", adapter.ObserveOp, goodOptions()},
		{"propose", adapter.ProposeOp, goodOptions()},
		{"start", adapter.StartOp, goodOptions()},
		{"stop", adapter.StopOp, goodOptions()},
		{"no account", adapter.ObserveOp, adapter.Options{Regions: []string{"ams3"}, How: "stub droplets list"}},
		{"secret context", adapter.ObserveOp, adapter.Options{Account: strings.Repeat("aB3", 10), Regions: []string{"ams3"}, How: "stub droplets list"}},
		{"no source", adapter.ObserveOp, adapter.Options{Account: "dev-context", Regions: []string{"ams3"}}},
		{"no plan id", adapter.StartOp, adapter.Options{Account: "dev-context", Regions: []string{"ams3"}, Yes: true}},
		{"no confirmation", adapter.StartOp, adapter.Options{Account: "dev-context", Regions: []string{"ams3"}, PlanID: "plan-1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doCode, doRefused := refusalCode(t, tc.name+" digitalocean", call(t, do, tc.method, tc.opt))
			provCode, provRefused := refusalCode(t, tc.name+" stub", call(t, prov, tc.method, tc.opt))
			if doRefused != provRefused {
				t.Fatalf("refusal differs: digitalocean refused=%v, stub refused=%v", doRefused, provRefused)
			}
			if !doRefused && doCode != "" {
				t.Fatalf("a succeeded operation returned a refusal code %q", doCode)
			}
			if doRefused && doCode != provCode {
				t.Fatalf("refusal code differs: digitalocean %q, stub %q", doCode, provCode)
			}
		})
	}

	// Both return the same payload shape: facts, proposals and a plan id that
	// names the confirmed plan.
	doObs, err := do.Observe(goodOptions())
	if err != nil {
		t.Fatalf("digitalocean Observe: %v", err)
	}
	provObs, err := prov.Observe(goodOptions())
	if err != nil {
		t.Fatalf("stub Observe: %v", err)
	}
	if len(doObs.Facts) == 0 || len(provObs.Facts) == 0 {
		t.Fatalf("facts differ in emptiness: digitalocean %v, stub %v", doObs.Facts, provObs.Facts)
	}
	if strings.TrimSpace(doObs.How) == "" || strings.TrimSpace(provObs.How) == "" {
		t.Fatalf("a provider returned no source: digitalocean %q, stub %q", doObs.How, provObs.How)
	}

	// A fresh stub counts its own writes: the equivalence table above already
	// called Start and Stop on prov, so this instance is the only one whose
	// counter is read.
	counting := newStubProvider()
	doStart, err := do.Start(goodOptions())
	if err != nil {
		t.Fatalf("digitalocean Start: %v", err)
	}
	provStart, err := counting.Start(goodOptions())
	if err != nil {
		t.Fatalf("stub Start: %v", err)
	}
	if doStart.ID != provStart.ID || doStart.Operation != provStart.Operation {
		t.Fatalf("plans differ: digitalocean %+v, stub %+v", doStart, provStart)
	}
	if *counting.writes != 1 {
		t.Fatalf("stub writes = %d after one confirmed start; want 1", *counting.writes)
	}

	// A refused plan writes nothing, for either provider.
	refused := adapter.Options{Account: "dev-context", Regions: []string{"ams3"}, Yes: true}
	if _, err := do.Start(refused); err == nil {
		t.Fatal("digitalocean accepted a start with no plan id")
	}
	if _, err := counting.Start(refused); err == nil {
		t.Fatal("stub accepted a start with no plan id")
	}
	if *counting.writes != 1 {
		t.Fatalf("stub writes = %d after a refused start; want 1 (no write)", *counting.writes)
	}
}
