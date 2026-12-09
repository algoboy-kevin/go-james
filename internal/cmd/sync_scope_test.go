package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

// scopeCard renders one bound card that declares the scope its read must use.
// An empty region omits the whole scope block, which is the v1.2.1 card that
// cannot say where it lives. The observed block matches a describe payload
// except for size, so every read card yields exactly one proposal.
func scopeCard(id, account, region, providerID, address string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "---\nid: %s\nname: %s\nadapter: aws\n", id, id)
	b.WriteString("declared:\n  purpose: scope fixture\n  rate_source: manual\n  hourly_rate: \"0.10\"\n")
	if region != "" {
		fmt.Fprintf(&b, "scope:\n  account: %s\n  region: %s\n", account, region)
	}
	b.WriteString("observed:\n")
	observed := map[string]string{
		"state":         "active",
		"address":       address,
		"size":          "t3.small",
		"specs":         "2 vCPU / 1 GiB",
		"running_build": "james-1.0.0",
		"provider_id":   providerID,
	}
	for _, field := range observedFields {
		value, ok := observed[field]
		if !ok {
			continue
		}
		fmt.Fprintf(&b, "  %s: %q\n", field, value)
	}
	b.WriteString("change_log:\n  - field: state\n    verb: observe\n    how: james sync\n    at: 2026-12-01T00:00:00Z\n---\n")
	return b.String()
}

// describeOne is one describe-instances body for the instance the card names.
// Its state is running (the store spells that active) and its type is t3.micro,
// so it differs from the fixture card on size only.
func describeOne(providerID, address string) string {
	return fmt.Sprintf(`{"Reservations":[{"Instances":[{"InstanceId":%q,"InstanceType":"t3.micro",`+
		`"PublicIpAddress":%q,"State":{"Name":"running"},"Tags":[]}]}]}`, providerID, address)
}

// scopingRunner answers each describe-instances call from the instance id in
// its argv, so a run over several cards never depends on call order and a read
// in the wrong region is visible in the recorded call instead of silently
// answered. It is the process seam: no process is started.
type scopingRunner struct {
	calls     []runner.Invocation
	addresses map[string]string
}

func (s *scopingRunner) Run(_ context.Context, inv runner.Invocation) (runner.Result, error) {
	s.calls = append(s.calls, inv)
	id := argValue(inv.Args, "--instance-ids")
	address, ok := s.addresses[id]
	if !ok {
		return runner.Result{RC: 1, Stderr: []byte("no fixture instance " + id)}, nil
	}
	return runner.Result{Stdout: []byte(describeOne(id, address))}, nil
}

// newScopeSeam answers the given instance ids with one describe body each.
func newScopeSeam(instances map[string]string) *scopingRunner {
	return &scopingRunner{addresses: instances}
}

// argValue returns the value following flag in one argv, or "".
func argValue(args []string, flag string) string {
	for i, arg := range args {
		if arg == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// callFor returns the one recorded aws invocation that addressed providerID.
func callFor(t *testing.T, calls []runner.Invocation, providerID string) runner.Invocation {
	t.Helper()
	for _, call := range calls {
		if strings.Contains(strings.Join(call.Args, " "), providerID) {
			return call
		}
	}
	t.Fatalf("no aws call addressed %s; calls: %v", providerID, calls)
	return runner.Invocation{}
}

// buildingAdapters wires the real adapter over the seam and records every
// (adapter, account, regions) triple the verb built one for.
func buildingAdapters(seam runner.Runner, built *[]string) func(name, account string, regions []string) (adapter.Adapter, error) {
	return func(name, account string, regions []string) (adapter.Adapter, error) {
		*built = append(*built, name+"|"+account+"|"+strings.Join(regions, ","))
		return adapter.NewAdapterWithRunner(name, account, regions, seam)
	}
}

// TestSyncReadsEachCardInItsOwnScope is R67.1: with no --region and no
// --account, every bound card is read in the region and account its own scope
// declares, and two cards in one region share one adapter build because the
// cache key is adapter|account|region.
func TestSyncReadsEachCardInItsOwnScope(t *testing.T) {
	store := newStore(map[string]string{
		"machines/aws-ashburn.yaml":     scopeCard("aws-ashburn", "kevin", "us-east-1", "i-0aaa1111aaa", "203.0.113.10"),
		"machines/aws-ashburn-two.yaml": scopeCard("aws-ashburn-two", "kevin", "us-east-1", "i-0bbb2222bbb", "203.0.113.11"),
		"machines/aws-dublin.yaml":      scopeCard("aws-dublin", "kevin", "eu-west-1", "i-0ccc3333ccc", "203.0.113.12"),
	})
	before := treeBytes(t, store)
	seam := newScopeSeam(map[string]string{
		"i-0aaa1111aaa": "203.0.113.10",
		"i-0bbb2222bbb": "203.0.113.11",
		"i-0ccc3333ccc": "203.0.113.12",
	})
	var built []string
	deps := SyncDeps{Store: store, Now: time.Unix(0, 0).UTC(), Runner: seam}
	deps.NewAdapter = buildingAdapters(seam, &built)

	stdout, _, err := executeSync(deps, "--adapter", "aws")
	if err != nil {
		t.Fatalf("sync with no --region over scoped cards: %v", err)
	}

	for providerID, region := range map[string]string{
		"i-0aaa1111aaa": "us-east-1",
		"i-0bbb2222bbb": "us-east-1",
		"i-0ccc3333ccc": "eu-west-1",
	} {
		call := callFor(t, seam.calls, providerID)
		if got := argValue(call.Args, "--region"); got != region {
			t.Errorf("%s read --region %q; want its scope region %q (args %v)", providerID, got, region, call.Args)
		}
		if got := argValue(call.Args, "--profile"); got != "kevin" {
			t.Errorf("%s read --profile %q; want its scope account %q", providerID, got, "kevin")
		}
	}
	if len(seam.calls) != 3 {
		t.Errorf("runner calls = %d; want one read per card (3)", len(seam.calls))
	}
	want := []string{"aws|kevin|us-east-1", "aws|kevin|eu-west-1"}
	if !sameStrings(built, want) {
		t.Errorf("adapter builds = %v; want %v (one per adapter|account|region, shared inside a region)", built, want)
	}
	if !strings.Contains(stdout, "3 proposal(s), 0 read(s) skipped, 0 files written") {
		t.Errorf("stdout lacks the summary line for three reads:\n%s", stdout)
	}
	if !sameTree(before, treeBytes(t, store)) {
		t.Fatal("sync changed the store")
	}
}

// TestGlobalRegionNeverRedirectsAScopedCard is the second half of R67.1: a
// global --region and --account are the fallback for a card that declares
// none, so neither one redirects the region or the profile a scoped card's
// read runs in.
func TestGlobalRegionNeverRedirectsAScopedCard(t *testing.T) {
	store := newStore(map[string]string{
		"machines/aws-ashburn.yaml": scopeCard("aws-ashburn", "kevin", "us-east-1", "i-0aaa1111aaa", "203.0.113.10"),
		"machines/aws-dublin.yaml":  scopeCard("aws-dublin", "kevin", "eu-west-1", "i-0ccc3333ccc", "203.0.113.12"),
	})
	before := treeBytes(t, store)
	seam := newScopeSeam(map[string]string{
		"i-0aaa1111aaa": "203.0.113.10",
		"i-0ccc3333ccc": "203.0.113.12",
	})
	var built []string
	deps := SyncDeps{Store: store, Now: time.Unix(0, 0).UTC(), Runner: seam}
	deps.NewAdapter = buildingAdapters(seam, &built)

	stdout, _, err := executeSync(deps, "--adapter", "aws",
		"--account", "someone-else", "--region", "ap-southeast-2")
	if err != nil {
		t.Fatalf("sync with a global --region over scoped cards: %v", err)
	}
	for providerID, region := range map[string]string{
		"i-0aaa1111aaa": "us-east-1",
		"i-0ccc3333ccc": "eu-west-1",
	} {
		call := callFor(t, seam.calls, providerID)
		if got := argValue(call.Args, "--region"); got != region {
			t.Errorf("%s read --region %q; a global --region must not redirect it (want %q)", providerID, got, region)
		}
		if got := argValue(call.Args, "--profile"); got != "kevin" {
			t.Errorf("%s read --profile %q; a global --account must not redirect a card that declares one (want %q)",
				providerID, got, "kevin")
		}
		if strings.Contains(strings.Join(call.Args, " "), "ap-southeast-2") {
			t.Errorf("%s was read in the flag's region: %v", providerID, call.Args)
		}
	}
	if !strings.Contains(stdout, "2 proposal(s)") {
		t.Errorf("stdout lacks both proposals:\n%s", stdout)
	}
	if !sameTree(before, treeBytes(t, store)) {
		t.Fatal("sync changed the store")
	}
}

// TestSyncScopelessBoundCardIsOneFinding is R67.2: a bound card that declares
// no scope and gets no --region produces exactly one finding naming it, the
// run reads the other cards and prints its summary line, and a scopeless draft
// keeps the skip line R56 always gave it.
func TestSyncScopelessBoundCardIsOneFinding(t *testing.T) {
	store := newStore(map[string]string{
		"machines/aws-legacy.yaml":  scopeCard("aws-legacy", "", "", "i-0ddd4444ddd", "203.0.113.20"),
		"machines/aws-ashburn.yaml": scopeCard("aws-ashburn", "kevin", "us-east-1", "i-0aaa1111aaa", "203.0.113.10"),
		"machines/aws-draft.yaml":   card("aws", map[string]string{}, "2026-12-01T00:00:00Z"),
	})
	before := treeBytes(t, store)

	seam := newScopeSeam(map[string]string{"i-0aaa1111aaa": "203.0.113.10"})
	stdout, _, err := executeSync(SyncDeps{Store: store, Now: time.Unix(0, 0).UTC(), Runner: seam},
		"--adapter", "aws")
	if err != nil {
		t.Fatalf("a scopeless card aborted the run: %v", err)
	}
	if got := strings.Count(stdout, "[no_scope]"); got != 1 {
		t.Errorf("no_scope findings = %d; want exactly one:\n%s", got, stdout)
	}
	if !strings.Contains(stdout, "machines/aws-legacy.yaml: scope [no_scope]") {
		t.Errorf("the finding does not name the scopeless card:\n%s", stdout)
	}
	if len(seam.calls) != 1 {
		t.Errorf("runner calls = %d; want the one scoped card's read", len(seam.calls))
	}
	if !strings.Contains(stdout, "machines/aws-ashburn.yaml: size t3.small -> t3.micro") {
		t.Errorf("the run did not continue to the scoped card:\n%s", stdout)
	}
	if !strings.Contains(stdout, "no provider_id") {
		t.Errorf("a scopeless draft lost its R56 skip line:\n%s", stdout)
	}
	if !strings.Contains(stdout, "sync: 1 proposal(s), 1 read(s) skipped, 0 files written") {
		t.Errorf("stdout lacks the unchanged summary line shape:\n%s", stdout)
	}
	if !sameTree(before, treeBytes(t, store)) {
		t.Fatal("sync changed the store")
	}

	jsonSeam := newScopeSeam(map[string]string{"i-0aaa1111aaa": "203.0.113.10"})
	stdoutJSON, _, err := executeSync(SyncDeps{Store: store, Now: time.Unix(0, 0).UTC(), Runner: jsonSeam},
		"--json", "--adapter", "aws")
	if err != nil {
		t.Fatalf("sync --json with a scopeless card: %v", err)
	}
	var payload struct {
		OK       bool `json:"ok"`
		Findings []struct {
			Code string `json:"code"`
			Card string `json:"card"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(stdoutJSON), &payload); err != nil {
		t.Fatalf("decode envelope: %v\n%s", err, stdoutJSON)
	}
	if len(payload.Findings) != 1 {
		t.Fatalf("--json findings = %d; want exactly one: %s", len(payload.Findings), stdoutJSON)
	}
	if payload.Findings[0].Code != "no_scope" || payload.Findings[0].Card != "machines/aws-legacy.yaml" {
		t.Errorf("--json finding = %+v; want no_scope on machines/aws-legacy.yaml", payload.Findings[0])
	}
	if !payload.OK {
		t.Errorf("a scopeless card must not fail the envelope: %s", stdoutJSON)
	}
}
