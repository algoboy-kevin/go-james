package adapter_test

import (
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/propose"
)

// fake is a pure in-memory adapter: the same four methods a provider would,
// the same Validate gate first, and a write count a refusal can be proved on.
type fake struct {
	name   string
	writes *int
}

func newFake(name string) *fake {
	return &fake{name: name, writes: new(int)}
}

func (f *fake) Contract() adapter.Contract { return adapter.Shared() }

func (f *fake) Observe(opt adapter.Options) (adapter.Observation, error) {
	if err := adapter.Validate(adapter.ObserveOp, opt); err != nil {
		return adapter.Observation{}, err
	}
	return adapter.Observation{
		Facts: map[string]string{"state": "running", "running_build": f.name + "-build"},
		How:   "fake describe-instances",
	}, nil
}

func (f *fake) Propose(opt adapter.Options) ([]adapter.Proposal, error) {
	if err := adapter.Validate(adapter.ProposeOp, opt); err != nil {
		return nil, err
	}
	changes := propose.Diff(
		propose.Values{"running_build": "old-build"},
		propose.Values{"running_build": f.name + "-build"},
		"fake describe-instances",
	)
	out := make([]adapter.Proposal, 0, len(changes))
	for _, c := range changes {
		out = append(out, adapter.Proposal{Change: c})
	}
	return out, nil
}

func (f *fake) Start(opt adapter.Options) (adapter.Plan, error) {
	if err := adapter.Validate(adapter.StartOp, opt); err != nil {
		return adapter.Plan{}, err
	}
	*f.writes = *f.writes + 1
	return adapter.Plan{ID: opt.PlanID, Operation: adapter.StartOp, Summary: f.name + " start"}, nil
}

func (f *fake) Stop(opt adapter.Options) (adapter.Plan, error) {
	if err := adapter.Validate(adapter.StopOp, opt); err != nil {
		return adapter.Plan{}, err
	}
	*f.writes = *f.writes + 1
	return adapter.Plan{ID: opt.PlanID, Operation: adapter.StopOp, Summary: f.name + " stop"}, nil
}

// Destroy is the additive contract method. It is a counted, validated no-op
// plan so the shared contract suite keeps its two-write assertion.
func (f *fake) Destroy(opt adapter.Options) (adapter.Plan, error) {
	if err := adapter.Validate(adapter.DestroyOp, opt); err != nil {
		return adapter.Plan{}, err
	}
	*f.writes = *f.writes + 1
	return adapter.Plan{ID: opt.PlanID, Operation: adapter.DestroyOp, Summary: f.name + " destroy"}, nil
}

func goodOptions() adapter.Options {
	return adapter.Options{
		Account: "dev-profile",
		Regions: []string{"us-east-1"},
		How:     "fake describe-instances",
		PlanID:  "plan-1",
		Yes:     true,
	}
}

func contains(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

// TestAdaptersSameFlags proves two fake adapters expose the same operations
// and the same flag set, including the shared --account and repeatable
// --region, and that no credential-shaped flag name is exposed.
func TestAdaptersSameFlags(t *testing.T) {
	aws := newFake("aws")
	do := newFake("digitalocean")
	want := adapter.Shared()

	for _, tc := range []struct {
		name string
		got  adapter.Contract
	}{
		{"aws", aws.Contract()},
		{"digitalocean", do.Contract()},
	} {
		if !reflect.DeepEqual(tc.got, want) {
			t.Errorf("%s contract = %+v; want %+v", tc.name, tc.got, want)
		}
		for _, op := range []string{adapter.ObserveOp, adapter.ProposeOp, adapter.StartOp, adapter.StopOp} {
			if !contains(tc.got.Operations, op) {
				t.Errorf("%s is missing operation %q", tc.name, op)
			}
		}
		for _, flag := range []string{adapter.AccountFlag, adapter.RegionFlag, adapter.HowFlag, adapter.PlanFlag, adapter.YesFlag} {
			if !contains(tc.got.Flags, flag) {
				t.Errorf("%s is missing flag --%s", tc.name, flag)
			}
		}
		if !contains(tc.got.Repeatable, adapter.RegionFlag) {
			t.Errorf("%s: --region must be repeatable", tc.name)
		}
		for _, flag := range tc.got.Flags {
			if flag != adapter.RegionFlag && contains(tc.got.Repeatable, flag) {
				t.Errorf("%s: --%s must not be repeatable", tc.name, flag)
			}
		}
		for _, forbidden := range []string{"api_key", "access_token", "password", "secret_key", "key", "token"} {
			if contains(tc.got.Flags, forbidden) {
				t.Errorf("%s exposes credential-shaped flag --%s", tc.name, forbidden)
			}
		}
	}

	if !reflect.DeepEqual(aws.Contract(), do.Contract()) {
		t.Fatalf("two adapters disagree on operations or flags: %+v vs %+v", aws.Contract(), do.Contract())
	}
}

// TestSecretShapedValueRefused is the negative half of the contract: a
// credential-shaped value is refused in --account, --region and --how, and
// the refusal never echoes the refused text.
func TestSecretShapedValueRefused(t *testing.T) {
	// A deliberately synthetic opaque string: long, unbroken, mixed classes,
	// but not a credential. It exists only to trigger the shape check.
	opaque := strings.Repeat("aB3", 10)
	cases := []struct {
		name      string
		op        string
		opt       adapter.Options
		wantField string
	}{
		{"account value", adapter.ObserveOp, adapter.Options{Account: opaque, Regions: []string{"us-east-1"}}, adapter.AccountFlag},
		{"region value", adapter.ProposeOp, adapter.Options{Account: "dev-profile", Regions: []string{opaque}}, adapter.RegionFlag},
		{"how text", adapter.ObserveOp, adapter.Options{Account: "dev-profile", How: "fake read " + opaque}, adapter.HowFlag},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !adapter.SecretShaped(opaque) {
				t.Fatalf("the synthetic value was not recognised as secret-shaped")
			}
			err := adapter.Validate(tc.op, tc.opt)
			if err == nil {
				t.Fatalf("Validate(%s) accepted a secret-shaped value", tc.op)
			}
			refusal, ok := err.(adapter.Refusal)
			if !ok {
				t.Fatalf("Validate(%s) returned %T; want adapter.Refusal", tc.op, err)
			}
			if refusal.Code != adapter.SecretValueCode || refusal.Field != tc.wantField {
				t.Errorf("refusal = %+v; want code %q and field %q", refusal, adapter.SecretValueCode, tc.wantField)
			}
			if strings.Contains(err.Error(), opaque) {
				t.Errorf("refusal echoed the refused value")
			}
		})
	}
}

// TestStubThirdAdapter runs the same contract suite against two named
// providers and a stub third provider: adding a provider needs no new verb
// and no new state model (PRD §15, R10).
func TestStubThirdAdapter(t *testing.T) {
	for _, tc := range []struct {
		name string
		make func() adapter.Adapter
	}{
		{"aws", func() adapter.Adapter { return newFake("aws") }},
		{"digitalocean", func() adapter.Adapter { return newFake("digitalocean") }},
		{"stub-third", func() adapter.Adapter { return newFake("stub-third") }},
	} {
		t.Run(tc.name, func(t *testing.T) { runContractSuite(t, tc.make()) })
	}
}

func runContractSuite(t *testing.T, a adapter.Adapter) {
	t.Helper()
	opt := goodOptions()

	if !reflect.DeepEqual(a.Contract(), adapter.Shared()) {
		t.Errorf("contract = %+v; want %+v", a.Contract(), adapter.Shared())
	}

	obs, err := a.Observe(opt)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if len(obs.Facts) == 0 || obs.How == "" {
		t.Errorf("Observe returned %+v; want facts and a --how source", obs)
	}
	if err := obs.Validate(); err != nil {
		t.Errorf("Observation.Validate: %v", err)
	}

	proposals, err := a.Propose(opt)
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if len(proposals) == 0 {
		t.Fatalf("Propose returned no changes")
	}
	for _, p := range proposals {
		if p.Field == "" || p.To == "" || p.How == "" {
			t.Errorf("proposal = %+v; want field, value and source", p)
		}
	}

	start, err := a.Start(opt)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if start.ID != opt.PlanID || start.Operation != adapter.StartOp {
		t.Errorf("Start plan = %+v; want id %q and operation %q", start, opt.PlanID, adapter.StartOp)
	}
	stop, err := a.Stop(opt)
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if stop.ID != opt.PlanID || stop.Operation != adapter.StopOp {
		t.Errorf("Stop plan = %+v; want id %q and operation %q", stop, opt.PlanID, adapter.StopOp)
	}
	if f, ok := a.(*fake); ok && *f.writes != 2 {
		t.Errorf("write count = %d; want 2 confirmed actions", *f.writes)
	}
}

func TestPlanGateRequiresBothStepsAndWritesNothingWhenRefused(t *testing.T) {
	for _, op := range adapter.PlanGatedOperations() {
		t.Run(op, func(t *testing.T) {
			a := newFake(op)
			cases := []struct {
				name string
				opt  adapter.Options
				want string
			}{
				{"no plan id", adapter.Options{Account: "dev-profile", Yes: true}, adapter.PlanIDRequiredCode},
				{"no confirmation", adapter.Options{Account: "dev-profile", PlanID: "plan-1"}, adapter.ConfirmationRequiredCode},
			}
			for _, tc := range cases {
				err := adapter.Validate(op, tc.opt)
				refusal, ok := err.(adapter.Refusal)
				if !ok || refusal.Code != tc.want {
					t.Errorf("%s: Validate = %v; want refusal %q", tc.name, err, tc.want)
				}
			}

			unconfirmed := goodOptions()
			unconfirmed.Yes = false
			var err error
			if op == adapter.StartOp {
				_, err = a.Start(unconfirmed)
			} else {
				_, err = a.Stop(unconfirmed)
			}
			if err == nil {
				t.Fatalf("%s was applied without confirmation", op)
			}
			if *a.writes != 0 {
				t.Errorf("%s wrote %d time(s) after refusal; want 0", op, *a.writes)
			}
		})
	}
}

// TestObserveRequiresSource proves the A4 rule that an observation without a
// source is refused, and that propose is one of the read-only operations.
func TestObserveRequiresSource(t *testing.T) {
	opt := goodOptions()
	opt.How = ""
	if err := adapter.Validate(adapter.ObserveOp, opt); err == nil {
		t.Fatal("observe with no --how was accepted")
	} else if refusal, ok := err.(adapter.Refusal); !ok || refusal.Code != adapter.HowRequiredCode {
		t.Errorf("Validate = %v; want %q", err, adapter.HowRequiredCode)
	}
	if err := adapter.Validate(adapter.ProposeOp, opt); err != nil {
		t.Errorf("propose must not require --how: %v", err)
	}
	if !reflect.DeepEqual(adapter.ReadOnlyOperations(), []string{adapter.ObserveOp, adapter.ProposeOp}) {
		t.Errorf("read-only operations = %v", adapter.ReadOnlyOperations())
	}
}

// TestContractHasNoIOImports proves the interface file cannot call file,
// network, clock or cloud APIs itself: only a concrete provider may do I/O.
func TestContractHasNoIOImports(t *testing.T) {
	src, err := os.ReadFile("adapter.go")
	if err != nil {
		t.Fatalf("read adapter.go: %v", err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), "adapter.go", src, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse adapter.go: %v", err)
	}
	allowed := map[string]bool{
		`"strings"`: true,
		// internal/model is the stdlib-only leaf that holds the shared
		// credential predicate (JMS-85): it has no I/O, clock or cloud SDK,
		// so delegating the shape rule to it keeps this file side-effect free.
		`"github.com/algoboy-kevin/go-james/internal/model"`:   true,
		`"github.com/algoboy-kevin/go-james/internal/propose"`: true,
	}
	for _, spec := range f.Imports {
		path := spec.Path.Value
		if !allowed[path] {
			t.Errorf("adapter.go imports %s; the contract must stay free of I/O and cloud SDKs", path)
		}
	}
}

// Provision is the additive rendering method (R58). The fake renders a
// provider-neutral fixture so the contract suite proves the method is part of
// the interface every provider answers. It sits at the end of the file so the
// evidence lines other requirements cite above it do not move.
func (f *fake) Provision(card model.Card, in adapter.ProvisionInput) (adapter.Provision, error) {
	return adapter.Provision{Operation: in.Op, Command: f.name + " create " + card.ID}, nil
}
