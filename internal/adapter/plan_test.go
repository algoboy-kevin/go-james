package adapter_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/propose"
)

// goldenPlanID is the id of planInputs() computed by this exact algorithm.
// A fixed value makes a process-dependent hash fail on every run.
const goldenPlanID = "a90d899f23c51b02333bd6f9742723b883b9ed6b2141094f48912ae2e35e910e"

// planInputs returns a fresh, fully populated input set. All values are
// documentation names and a TEST-NET-3 address; none is a credential.
func planInputs() adapter.PlanInputs {
	return adapter.PlanInputs{
		Operation: adapter.StopOp,
		CardID:    "jms-0007",
		Adapter:   "aws",
		Account:   "dev-profile",
		Regions:   []string{"us-east-1", "eu-west-1"},
		Proposals: []adapter.Proposal{
			{Change: propose.Change{Field: "state", From: "active", To: "stopped", How: "ec2:DescribeInstances"}},
			{Change: propose.Change{Field: "running_build", From: "james-1.0.0", To: "james-1.1.0", How: "ec2:DescribeInstances"}},
		},
		Observation: adapter.Observation{
			Facts: map[string]string{
				"state":   "active",
				"address": "203.0.113.10",
				"size":    "t3.micro",
			},
			How: "ec2:DescribeInstances",
		},
	}
}

// TestPlanIDStableAcrossCallsAndInputOrder is property 1: the same plan has
// one id. Fresh values on every call, with region order, proposal order and
// map insertion order varied, must all hash identically.
func TestPlanIDStableAcrossCallsAndInputOrder(t *testing.T) {
	want, err := adapter.PlanID(planInputs())
	if err != nil {
		t.Fatalf("PlanID(base): %v", err)
	}
	if len(want) != 64 {
		t.Fatalf("id length = %d; want 64 hex characters", len(want))
	}
	if strings.Trim(want, "0123456789abcdef") != "" {
		t.Fatalf("id %q is not lowercase hex", want)
	}
	for i := 0; i < 20; i++ {
		in := planInputs()
		in.Regions = []string{"eu-west-1", "us-east-1"}
		in.Proposals = []adapter.Proposal{in.Proposals[1], in.Proposals[0]}
		in.Observation.Facts = map[string]string{
			"size":    "t3.micro",
			"address": "203.0.113.10",
			"state":   "active",
		}
		got, err := adapter.PlanID(in)
		if err != nil {
			t.Fatalf("call %d: PlanID: %v", i, err)
		}
		if got != want {
			t.Fatalf("call %d: id = %s; want %s", i, got, want)
		}
		plan, err := adapter.BuildPlan(in)
		if err != nil {
			t.Fatalf("call %d: BuildPlan: %v", i, err)
		}
		if plan.ID != want || plan.Operation != adapter.StopOp {
			t.Errorf("call %d: plan = %+v; want id %s and operation %s", i, plan, want, adapter.StopOp)
		}
	}
}

// TestPlanIDProcessIndependent pins the algorithm to a literal id, so a clock,
// a random seed, a map seed or process-local state cannot enter it unnoticed.
func TestPlanIDProcessIndependent(t *testing.T) {
	got, err := adapter.PlanID(planInputs())
	if err != nil {
		t.Fatalf("PlanID: %v", err)
	}
	if got != goldenPlanID {
		t.Errorf("PlanID = %s; want process-independent golden %s", got, goldenPlanID)
	}
}

// TestPlanIDChangesWhenCloudInputsChange is property 2: any changed input
// invalidates the plan. Observed facts and proposal values are covered first;
// the identity fields are covered as well, since they also name the plan.
func TestPlanIDChangesWhenCloudInputsChange(t *testing.T) {
	base, err := adapter.PlanID(planInputs())
	if err != nil {
		t.Fatalf("PlanID(base): %v", err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*adapter.PlanInputs)
	}{
		{"observed fact value", func(in *adapter.PlanInputs) { in.Observation.Facts["state"] = "stopped" }},
		{"observed fact added", func(in *adapter.PlanInputs) { in.Observation.Facts["specs"] = "2 vCPU" }},
		{"observed fact removed", func(in *adapter.PlanInputs) { delete(in.Observation.Facts, "size") }},
		{"observed source", func(in *adapter.PlanInputs) { in.Observation.How = "ec2:DescribeInstances v2" }},
		{"proposed new value", func(in *adapter.PlanInputs) { in.Proposals[0].To = "stopping" }},
		{"proposed current value", func(in *adapter.PlanInputs) { in.Proposals[0].From = "stopped" }},
		{"proposed field", func(in *adapter.PlanInputs) { in.Proposals[0].Field = "specs" }},
		{"proposed source", func(in *adapter.PlanInputs) { in.Proposals[0].How = "ec2:DescribeInstances v2" }},
		{"proposal added", func(in *adapter.PlanInputs) {
			in.Proposals = append(in.Proposals, adapter.Proposal{Change: propose.Change{Field: "size", From: "t3.micro", To: "t3.small", How: "ec2:DescribeInstances"}})
		}},
		{"operation", func(in *adapter.PlanInputs) { in.Operation = adapter.StartOp }},
		{"card id", func(in *adapter.PlanInputs) { in.CardID = "jms-0008" }},
		{"adapter", func(in *adapter.PlanInputs) { in.Adapter = "digitalocean" }},
		{"account", func(in *adapter.PlanInputs) { in.Account = "prod-profile" }},
		{"region", func(in *adapter.PlanInputs) { in.Regions = []string{"us-east-2", "eu-west-1"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := planInputs()
			tc.mutate(&in)
			got, err := adapter.PlanID(in)
			if err != nil {
				t.Fatalf("PlanID: %v", err)
			}
			if got == base {
				t.Errorf("id stayed %s after %s; a stale plan could not be refused", base, tc.name)
			}
		})
	}
}

// TestPlanWritesNothing is property 3: generating a plan performs no write.
// A populated temp store is snapshotted byte-for-byte (path, mode and content)
// before and after many id and plan generations.
func TestPlanWritesNothing(t *testing.T) {
	store := t.TempDir()
	for rel, content := range map[string]string{
		"config.yaml":            "schema_version: 1\n",
		"cards/jms-0007.yaml":    "id: jms-0007\nstate: active\n",
		"cards/jms-0007.md":      "# jms-0007\n",
		"cards/nested/keep.yaml": "id: keep\n",
	} {
		path := filepath.Join(store, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("MkdirAll(%s): %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("WriteFile(%s): %v", path, err)
		}
	}
	before := snapshotStore(t, store)
	for i := 0; i < 10; i++ {
		in := planInputs()
		if _, err := adapter.PlanID(in); err != nil {
			t.Fatalf("call %d: PlanID: %v", i, err)
		}
		if _, err := adapter.BuildPlan(in); err != nil {
			t.Fatalf("call %d: BuildPlan: %v", i, err)
		}
	}
	after := snapshotStore(t, store)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("the temp store changed during plan generation:\nbefore = %v\nafter  = %v", before, after)
	}
}

// snapshotStore records every file under root as mode plus exact bytes.
func snapshotStore(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		out[rel] = strconv.FormatUint(uint64(info.Mode()), 8) + ":" + string(data)
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return out
}

// TestPlanIDifferentCardsSameFactsHaveDifferentIDs proves a plan names one
// card: two cards with byte-identical observed facts and proposals must not
// share an id.
func TestPlanIDifferentCardsSameFactsHaveDifferentIDs(t *testing.T) {
	a, b := planInputs(), planInputs()
	b.CardID = "jms-0008"
	if !reflect.DeepEqual(a.Observation, b.Observation) || !reflect.DeepEqual(a.Proposals, b.Proposals) {
		t.Fatal("test setup: the two plans do not have identical facts and proposals")
	}
	ida, err := adapter.PlanID(a)
	if err != nil {
		t.Fatalf("PlanID(a): %v", err)
	}
	idb, err := adapter.PlanID(b)
	if err != nil {
		t.Fatalf("PlanID(b): %v", err)
	}
	if ida == idb {
		t.Errorf("two different cards with identical facts share id %s", ida)
	}
}

// TestPlanRefusesSecretShapedNames proves the existing Validate gate was not
// weakened: the opaque string is a synthetic shape probe, not a credential.
func TestPlanRefusesSecretShapedNames(t *testing.T) {
	opaque := strings.Repeat("aB3", 10)
	for _, tc := range []struct {
		name      string
		mutate    func(*adapter.PlanInputs)
		wantField string
	}{
		{"account", func(in *adapter.PlanInputs) { in.Account = opaque }, adapter.AccountFlag},
		{"region", func(in *adapter.PlanInputs) { in.Regions = []string{opaque} }, adapter.RegionFlag},
		{"observation source", func(in *adapter.PlanInputs) { in.Observation.How = "read " + opaque }, adapter.HowFlag},
		{"proposal source", func(in *adapter.PlanInputs) { in.Proposals[0].How = "read " + opaque }, adapter.HowFlag},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := planInputs()
			tc.mutate(&in)
			id, err := adapter.PlanID(in)
			if err == nil {
				t.Fatalf("PlanID accepted a secret-shaped %s", tc.name)
			}
			refusal, ok := err.(adapter.Refusal)
			if !ok || refusal.Code != adapter.SecretValueCode || refusal.Field != tc.wantField {
				t.Errorf("refusal = %v; want code %s and field %s", err, adapter.SecretValueCode, tc.wantField)
			}
			if strings.Contains(err.Error(), opaque) || strings.Contains(id, opaque) {
				t.Error("the refused value leaked into the error or the id")
			}
			plan, err := adapter.BuildPlan(in)
			if err == nil || !reflect.DeepEqual(plan, adapter.Plan{}) {
				t.Errorf("BuildPlan = (%+v, %v); want a zero plan and a refusal", plan, err)
			}
		})
	}
}

// TestPlanSourceHasNoClockRandomOrIO is a structural check: plan.go imports
// only pure packages and declares no package-level mutable state.
func TestPlanSourceHasNoClockRandomOrIO(t *testing.T) {
	src, err := os.ReadFile("plan.go")
	if err != nil {
		t.Fatalf("read plan.go: %v", err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), "plan.go", src, 0)
	if err != nil {
		t.Fatalf("parse plan.go: %v", err)
	}
	allowed := map[string]bool{
		`"crypto/sha256"`:   true,
		`"encoding/binary"`: true,
		`"encoding/hex"`:    true,
		`"hash"`:            true,
		`"sort"`:            true,
		`"strings"`:         true,
	}
	for _, spec := range f.Imports {
		if !allowed[spec.Path.Value] {
			t.Errorf("plan.go imports %s; only pure packages are allowed", spec.Path.Value)
		}
	}
	for _, decl := range f.Decls {
		if gd, ok := decl.(*ast.GenDecl); ok && gd.Tok == token.VAR {
			t.Error("plan.go declares package-level mutable state")
		}
	}
}

// TestPlanInstanceIDIsSummaryOnly proves JMS-75's display-only field names
// the billed instance in the printed plan without entering PlanID's hash.
// The golden id must stay byte-identical for every PlanInputs, with or without
// the new field set.
func TestPlanInstanceIDIsSummaryOnly(t *testing.T) {
	base, err := adapter.PlanID(planInputs())
	if err != nil {
		t.Fatalf("PlanID(base): %v", err)
	}
	if base != goldenPlanID {
		t.Fatalf("base id = %s; want golden %s", base, goldenPlanID)
	}

	in := planInputs()
	in.InstanceID = "i-aaaabbbbccccdddd"
	got, err := adapter.PlanID(in)
	if err != nil {
		t.Fatalf("PlanID(with instance): %v", err)
	}
	if got != goldenPlanID {
		t.Fatalf("the summary-only id entered the hash: %s; want %s", got, goldenPlanID)
	}
	plan, err := adapter.BuildPlan(in)
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	if plan.ID != goldenPlanID {
		t.Fatalf("BuildPlan id = %s; want golden %s", plan.ID, goldenPlanID)
	}
	if !strings.Contains(plan.Summary, in.InstanceID) {
		t.Errorf("summary = %q; want it to name %q", plan.Summary, in.InstanceID)
	}

	other := planInputs()
	other.InstanceID = "i-1111222233334444"
	plan2, err := adapter.BuildPlan(other)
	if err != nil {
		t.Fatalf("BuildPlan(other): %v", err)
	}
	if plan2.ID != plan.ID {
		t.Error("two display-only ids produced different plan ids")
	}
	if plan2.Summary == plan.Summary {
		t.Error("two different instance ids printed the same summary")
	}
	if !strings.Contains(plan2.Summary, other.InstanceID) {
		t.Errorf("summary = %q; want it to name %q", plan2.Summary, other.InstanceID)
	}
}
