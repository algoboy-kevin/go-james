package adapter_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/awscli"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

// fakeRunner is the test double for the one process seam. It records every
// invocation and returns the scripted results in order, so a test can prove
// the exact argv a read issued and that no real process was started.
type fakeRunner struct {
	calls   []runner.Invocation
	results []runner.Result
	errs    []error
}

func (f *fakeRunner) Run(_ context.Context, inv runner.Invocation) (runner.Result, error) {
	f.calls = append(f.calls, inv)
	i := len(f.calls) - 1
	var res runner.Result
	if i < len(f.results) {
		res = f.results[i]
	}
	if i < len(f.errs) {
		return res, f.errs[i]
	}
	return res, nil
}

// cliInstanceID is the instance id the scripts below describe.
const cliInstanceID = "i-0123456789abcdef0"

// describePayload is one running EC2 instance in the shape the AWS CLI prints
// with --output json, reduced to the fields the adapter reads.
const describePayload = `{
  "Reservations": [
    {
      "Instances": [
        {
          "InstanceId": "i-0123456789abcdef0",
          "InstanceType": "t3.micro",
          "PublicIpAddress": "203.0.113.10",
          "LaunchTime": "2026-12-01T00:00:00+00:00",
          "State": {"Name": "running"},
          "Tags": [{"Key": "Name", "Value": "prod web"}],
          "CpuOptions": {"CoreCount": 1, "ThreadsPerCore": 2}
        }
      ]
    }
  ]
}`

// cliOptions is a real-read option set: the fixed profile, one region and a
// truthful --how that the adapter replaces with the argv it actually ran.
func cliOptions() adapter.Options {
	return adapter.Options{
		Account: awscli.Profile,
		Regions: []string{"us-east-1"},
		How:     "james sync --adapter aws",
	}
}

// TestAWSRunnerReadsThroughCLI is the T3 acceptance for the adapter: with a
// runner the read is the exact AWS CLI describe argv, and its JSON becomes the
// same card facts the canned path returns.
func TestAWSRunnerReadsThroughCLI(t *testing.T) {
	fake := &fakeRunner{results: []runner.Result{{Stdout: []byte(describePayload)}}}
	a := adapter.NewAWSWithRunner(awscli.Profile, []string{"us-east-1"}, fake)

	obs, err := a.ObserveInstance(cliOptions(), cliInstanceID)
	if err != nil {
		t.Fatalf("ObserveInstance: %v", err)
	}

	wantFacts := map[string]string{
		"provider_id": cliInstanceID,
		"state":       "active",
		"address":     "203.0.113.10",
		"size":        "t3.micro",
	}
	if !reflect.DeepEqual(obs.Facts, wantFacts) {
		t.Errorf("facts = %v; want %v", obs.Facts, wantFacts)
	}
	wantHow := "aws --profile default --region us-east-1 ec2 describe-instances --instance-ids " +
		cliInstanceID + " --output json"
	if obs.How != wantHow {
		t.Errorf("How = %q; want the argv the read ran %q", obs.How, wantHow)
	}
	if err := obs.Validate(); err != nil {
		t.Errorf("Observation.Validate: %v", err)
	}

	if len(fake.calls) != 1 {
		t.Fatalf("runner calls = %d; want 1", len(fake.calls))
	}
	if fake.calls[0].Program != "aws" {
		t.Errorf("program = %q; want the fixed literal aws", fake.calls[0].Program)
	}
	wantArgs := []string{"--profile", "default", "--region", "us-east-1",
		"ec2", "describe-instances", "--instance-ids", cliInstanceID, "--output", "json"}
	if !reflect.DeepEqual(fake.calls[0].Args, wantArgs) {
		t.Errorf("args = %v; want %v", fake.calls[0].Args, wantArgs)
	}
	if n := a.ReadCalls.Load(); n != 1 {
		t.Errorf("ReadCalls = %d; want 1", n)
	}
	if !reflect.DeepEqual(a.ReadRegions, []string{"us-east-1"}) {
		t.Errorf("ReadRegions = %v; want the region the read was asked for", a.ReadRegions)
	}
}

// TestAWSRunnerDeniedReadStaysUnknown proves a policy refusal is a denial, not
// absence and not a stopped machine, and carries the stable code.
func TestAWSRunnerDeniedReadStaysUnknown(t *testing.T) {
	fake := &fakeRunner{results: []runner.Result{{
		RC:     255,
		Stderr: []byte("An error occurred (UnauthorizedOperation) when calling the DescribeInstances operation"),
	}}}
	a := adapter.NewAWSWithRunner(awscli.Profile, []string{"us-east-1"}, fake)

	_, err := a.ObserveInstance(cliOptions(), cliInstanceID)
	if !errors.Is(err, adapter.ErrDeniedRead) {
		t.Fatalf("ObserveInstance = %v; want ErrDeniedRead", err)
	}
	var cli adapter.CLIError
	if !errors.As(err, &cli) || cli.Code != awscli.CodePermission {
		t.Errorf("error %v does not carry the stable code %q", err, awscli.CodePermission)
	}
	if strings.Contains(err.Error(), "203.0.113") {
		t.Error("the denial echoed provider output")
	}
}

// TestAWSRunnerOneDeniedRegionDoesNotStopTheOthers mirrors the authoritative
// plugin: a refused region is remembered, the next region is still read.
func TestAWSRunnerOneDeniedRegionDoesNotStopTheOthers(t *testing.T) {
	fake := &fakeRunner{results: []runner.Result{
		{RC: 255, Stderr: []byte("AccessDenied")},
		{Stdout: []byte(describePayload)},
	}}
	a := adapter.NewAWSWithRunner(awscli.Profile, []string{"us-east-1", "eu-west-1"}, fake)

	obs, err := a.ObserveInstance(cliOptions(), cliInstanceID)
	if err != nil {
		t.Fatalf("ObserveInstance: %v", err)
	}
	if obs.Facts["state"] != "active" {
		t.Errorf("state = %q; want the second region's active", obs.Facts["state"])
	}
	if !strings.Contains(obs.How, "--region eu-west-1") {
		t.Errorf("How = %q; want the region that answered", obs.How)
	}
	if len(fake.calls) != 2 {
		t.Fatalf("runner calls = %d; want both regions tried", len(fake.calls))
	}
}

// TestAWSRunnerAllRegionsDenied proves the read reports a denial only when
// every region refused.
func TestAWSRunnerAllRegionsDenied(t *testing.T) {
	denied := runner.Result{RC: 255, Stderr: []byte("AuthFailure")}
	fake := &fakeRunner{results: []runner.Result{denied, denied}}
	a := adapter.NewAWSWithRunner(awscli.Profile, []string{"us-east-1", "eu-west-1"}, fake)

	_, err := a.ObserveInstance(cliOptions(), cliInstanceID)
	if !errors.Is(err, adapter.ErrDeniedRead) {
		t.Fatalf("ObserveInstance = %v; want ErrDeniedRead", err)
	}
	if len(fake.calls) != 2 {
		t.Errorf("runner calls = %d; want 2", len(fake.calls))
	}
}

// TestAWSRunnerUnlistedInstanceIsNotFound: a describe miss is its own outcome,
// never a destroyed or absent state written onto a card.
func TestAWSRunnerUnlistedInstanceIsNotFound(t *testing.T) {
	fake := &fakeRunner{results: []runner.Result{{Stdout: []byte(`{"Reservations":[]}`)}}}
	a := adapter.NewAWSWithRunner(awscli.Profile, []string{"us-east-1"}, fake)

	_, err := a.ObserveInstance(cliOptions(), cliInstanceID)
	if !errors.Is(err, adapter.ErrInstanceNotFound) {
		t.Fatalf("ObserveInstance = %v; want ErrInstanceNotFound", err)
	}
}

// TestAWSRunnerBadJSONIsAClassifiedFailure proves an unreadable payload is a
// stable failure, not an empty observation that could clear a card.
func TestAWSRunnerBadJSONIsAClassifiedFailure(t *testing.T) {
	fake := &fakeRunner{results: []runner.Result{{Stdout: []byte("not json")}}}
	a := adapter.NewAWSWithRunner(awscli.Profile, []string{"us-east-1"}, fake)

	_, err := a.ObserveInstance(cliOptions(), cliInstanceID)
	// R47 gives the read the same shared refusal the billed legs return, so
	// one helper and one code cover describe, start, stop and terminate.
	var refusal adapter.Refusal
	if !errors.As(err, &refusal) || refusal.Code != awscli.CodeBadJSON {
		t.Fatalf("ObserveInstance = %v; want code %q", err, awscli.CodeBadJSON)
	}
}

// TestAWSRunnerSpawnFailureIsClassified proves a missing AWS CLI is reported
// by its code and never retried.
func TestAWSRunnerSpawnFailureIsClassified(t *testing.T) {
	fake := &fakeRunner{errs: []error{errors.New("exec: \"aws\": executable file not found in $PATH")}}
	a := adapter.NewAWSWithRunner(awscli.Profile, []string{"us-east-1"}, fake)

	_, err := a.ObserveInstance(cliOptions(), cliInstanceID)
	var cli adapter.CLIError
	if !errors.As(err, &cli) || cli.Code != awscli.CodeSpawnFailed {
		t.Fatalf("ObserveInstance = %v; want code %q", err, awscli.CodeSpawnFailed)
	}
	if len(fake.calls) != 1 {
		t.Errorf("runner calls = %d; want one attempt and no retry", len(fake.calls))
	}
}

// TestAWSRunnerRefusesUnsafeReads covers the reads that must be refused
// before any argv exists: no region, a profile name that is not shaped like
// one, and a provider id that is not an EC2 id.
func TestAWSRunnerRefusesUnsafeReads(t *testing.T) {
	cases := []struct {
		name       string
		account    string
		regions    []string
		providerID string
		wantCode   string
	}{
		{"no region", awscli.Profile, nil, cliInstanceID, adapter.RegionRequiredCode},
		{"invalid profile name", "bad/profile", []string{"us-east-1"}, cliInstanceID, adapter.ProfileNameInvalidCode},
		{"bad provider id", awscli.Profile, []string{"us-east-1"}, "web-1", adapter.InvalidInstanceIDCode},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeRunner{results: []runner.Result{{Stdout: []byte(describePayload)}}}
			a := adapter.NewAWSWithRunner(tc.account, tc.regions, fake)
			_, err := a.ObserveInstance(adapter.Options{
				Account: tc.account, Regions: tc.regions, How: "james sync --adapter aws",
			}, tc.providerID)
			refusal, ok := err.(adapter.Refusal)
			if !ok {
				t.Fatalf("ObserveInstance = %v; want adapter.Refusal", err)
			}
			if refusal.Code != tc.wantCode {
				t.Errorf("code = %q; want %q", refusal.Code, tc.wantCode)
			}
			if len(fake.calls) != 0 {
				t.Errorf("runner calls = %d; a refused read must not start a process", len(fake.calls))
			}
		})
	}
}

// TestAWSRunnerTransitioningNeverWritesState proves an in-flight provider
// state is omitted from the facts, so sync cannot write a state the store
// does not have.
func TestAWSRunnerTransitioningNeverWritesState(t *testing.T) {
	payload := strings.Replace(describePayload, `{"Name": "running"}`, `{"Name": "pending"}`, 1)
	fake := &fakeRunner{results: []runner.Result{{Stdout: []byte(payload)}}}
	a := adapter.NewAWSWithRunner(awscli.Profile, []string{"us-east-1"}, fake)

	obs, err := a.ObserveInstance(cliOptions(), cliInstanceID)
	if err != nil {
		t.Fatalf("ObserveInstance: %v", err)
	}
	if _, present := obs.Facts["state"]; present {
		t.Errorf("facts carry state %q for an in-flight instance", obs.Facts["state"])
	}
	if obs.Facts["provider_id"] != cliInstanceID {
		t.Errorf("provider_id = %q; want the instance id", obs.Facts["provider_id"])
	}
}

// TestAWSRunnerIgnoresCardlessAmbiguity proves a read with no id and two
// instances is refused rather than picking one at random.
func TestAWSRunnerIgnoresCardlessAmbiguity(t *testing.T) {
	two := strings.Replace(describePayload, `"Instances": [`, `"Instances": [
        {"InstanceId": "i-0fedcba9876543210", "InstanceType": "t3.small", "State": {"Name": "stopped"}},`, 1)
	fake := &fakeRunner{results: []runner.Result{{Stdout: []byte(two)}}}
	a := adapter.NewAWSWithRunner(awscli.Profile, []string{"us-east-1"}, fake)

	_, err := a.Observe(cliOptions())
	if !errors.Is(err, adapter.ErrInstanceAmbiguous) {
		t.Fatalf("Observe = %v; want ErrInstanceAmbiguous", err)
	}
}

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

// TestAWSRunnerUsesConfiguredProfile is the JMS-68 acceptance for the read
// path: the adapter reads the profile it was built with, not the old fixed
// "default". A store that configures `kevin` issues `--profile kevin` and
// records that exact argv as the observation's --how.
func TestAWSRunnerUsesConfiguredProfile(t *testing.T) {
	fake := &fakeRunner{results: []runner.Result{{Stdout: []byte(describePayload)}}}
	a := adapter.NewAWSWithRunner("kevin", []string{"us-east-1"}, fake)

	obs, err := a.ObserveInstance(cliOptions(), cliInstanceID)
	if err != nil {
		t.Fatalf("ObserveInstance: %v", err)
	}
	wantArgs := []string{"--profile", "kevin", "--region", "us-east-1",
		"ec2", "describe-instances", "--instance-ids", cliInstanceID, "--output", "json"}
	if len(fake.calls) != 1 {
		t.Fatalf("runner calls = %d; want 1", len(fake.calls))
	}
	if !reflect.DeepEqual(fake.calls[0].Args, wantArgs) {
		t.Errorf("args = %v; want the configured profile %v", fake.calls[0].Args, wantArgs)
	}
	wantHow := "aws --profile kevin --region us-east-1 ec2 describe-instances --instance-ids " +
		cliInstanceID + " --output json"
	if obs.How != wantHow {
		t.Errorf("How = %q; want %q", obs.How, wantHow)
	}
}
