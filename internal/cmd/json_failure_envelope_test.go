// File json_failure_envelope_test.go: R46/S12 — one JSON envelope on stdout
// for every --json invocation that fails.
//
// The contract has five parts and each has a test here:
//
//	R46.1 a billed verb's adapter failure exits non-zero and prints exactly
//	       one parseable envelope on stdout (v1.5.0 printed nothing);
//	R46.2 that envelope carries the verb's stable code and a fix naming an
//	       action, never the generic `run 'james --help'` line;
//	R46.3 the --json verbs are enumerated from the command tree, so a verb
//	       added later cannot skip the contract;
//	R46.4 the non---json surface is byte-identical to v1.5.0;
//	R46.5 under --json the james:/fix: text stays on stderr, byte-identical.
package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/awscli"
	"github.com/algoboy-kevin/go-james/internal/output"
)

// genericHelpFix is the v1.5.0 stderr fix line. R46.2 forbids it in the
// envelope; R46.4/R46.5 require it on stderr unchanged.
const genericHelpFix = "run 'james --help' for the list of commands"

// jsonFailureArgs names one failing invocation per --json verb. It is the
// enumeration R46.3 demands: the walk test below fails when a command carries
// --json and this table has no entry, so a new verb cannot skip the contract.
// Every entry fails before any provider call, so the table needs no cloud.
func jsonFailureArgs() map[string][]string {
	unknownFlag := []string{"--json", "--no-such-flag"}
	return map[string][]string{
		"adapters":        unknownFlag,
		"catalog list":    unknownFlag,
		"catalog refresh": {"--json"},
		"catalog show":    {"--json"},
		"check":           {"--json"},
		"destroy":         {"--json"},
		"doctor":          {"--json"},
		"list":            {"--json"},
		"next":            {"--json"},
		"observe":         {"--json"},
		"plan":            {"--json"},
		"preflight":       {"--json"},
		"set":             {"--json"},
		"show":            {"--json"},
		"ssh":             {"--json"},
		"status":          {"--json"},
		"sync":            {"--json"},
		"tunnel":          {"--json"},
		"validate":        {"--json"},
		"version":         unknownFlag,
	}
}

// jsonVerbPaths walks the tree and returns the command path (without the
// program name) of every command that declares its own --json flag.
func jsonVerbPaths(t *testing.T, root *cobra.Command) []string {
	t.Helper()
	var paths []string
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Parent() != nil && c.Flags().Lookup(jsonFlagName) != nil {
			paths = append(paths, failureCommandName(c))
		}
		for _, child := range c.Commands() {
			walk(child)
		}
	}
	walk(root)
	return paths
}

// standAlone mounts one verb the way production does — under a root with
// SilenceErrors/SilenceUsage — so the test drives the same execution path
// NewRootCmd gives it, including the shared failure renderer.
func standAlone(t *testing.T, verb *cobra.Command) *cobra.Command {
	t.Helper()
	root := &cobra.Command{Use: "james", SilenceErrors: true, SilenceUsage: true}
	root.AddCommand(verb)
	root.InitDefaultHelpFlag()
	root.InitDefaultHelpCmd()
	return root
}

// runExecute drives one invocation through the production entry point and
// returns its exit code and both streams.
func runExecute(t *testing.T, root *cobra.Command, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetIn(strings.NewReader(""))
	code := execute(root, args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// decodeOneEnvelope asserts stdout is exactly one schema:1 envelope with
// ok:false and a complete error member, and returns it.
func decodeOneEnvelope(t *testing.T, label, stdout string) output.Finding {
	t.Helper()
	if strings.TrimSpace(stdout) == "" {
		t.Fatalf("%s: stdout is empty; a failing --json run owes one envelope", label)
	}
	if lines := strings.Count(strings.TrimSpace(stdout), "\n"); lines != 0 {
		t.Fatalf("%s: stdout holds %d lines, want exactly one envelope: %q", label, lines+1, stdout)
	}
	header, fields, err := output.DecodeEnvelope([]byte(stdout))
	if err != nil {
		t.Fatalf("%s: stdout is not one envelope: %v; stdout=%q", label, err, stdout)
	}
	if header.OK {
		t.Fatalf("%s: ok = true, want ok:false on a failing invocation", label)
	}
	raw, ok := fields["error"]
	if !ok {
		t.Fatalf("%s: envelope carries no error member: %q", label, stdout)
	}
	if err := output.ValidateFinding(raw); err != nil {
		t.Fatalf("%s: %v", label, err)
	}
	var finding output.Finding
	if err := json.Unmarshal(raw, &finding); err != nil {
		t.Fatalf("%s: error member does not decode: %v", label, err)
	}
	if strings.Contains(finding.Fix, genericHelpFix) {
		t.Errorf("%s: fix is the generic %q, want an action for this failure", label, genericHelpFix)
	}
	return finding
}

// TestEveryJSONVerbEmitsOneFailureEnvelope is R46.3: it enumerates the --json
// verbs from the command tree, invokes each on a failing path, and asserts
// stdout is exactly one parseable envelope with ok:false, a stable code and a
// non-empty fix. A verb that declares --json but is missing from the table
// fails here until it complies.
func TestEveryJSONVerbEmitsOneFailureEnvelope(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // no store: every listed invocation fails early
	want := jsonFailureArgs()
	verbs := jsonVerbPaths(t, NewRootCmd(&bytes.Buffer{}, &bytes.Buffer{}))
	if len(verbs) == 0 {
		t.Fatal("walked the command tree and found no command declaring --json")
	}
	registry := output.Registry()
	for _, verb := range verbs {
		args, ok := want[verb]
		if !ok {
			t.Errorf("`james %s` declares --json but has no failing invocation in jsonFailureArgs; "+
				"register one so the envelope contract is proven for it", verb)
			continue
		}
		if !registry.HasVerb(verb) {
			t.Errorf("`james %s` declares --json but has no output.Registry entry", verb)
		}
		argv := append(strings.Fields(verb), args...)
		code, stdout, stderr := runExecute(t, NewRootCmd(&bytes.Buffer{}, &bytes.Buffer{}), argv...)
		if code == 0 {
			t.Fatalf("`james %s %s`: exit 0, want a failing invocation", verb, strings.Join(args, " "))
		}
		finding := decodeOneEnvelope(t, "james "+verb, stdout)
		var env struct {
			Schema  int    `json:"schema"`
			Command string `json:"command"`
			OK      bool   `json:"ok"`
		}
		if err := json.Unmarshal([]byte(stdout), &env); err != nil {
			t.Fatalf("`james %s`: %v", verb, err)
		}
		if env.Schema != 1 || env.Command != verb {
			t.Errorf("`james %s`: envelope = {schema:%d command:%q}, want {schema:1 command:%q}",
				verb, env.Schema, env.Command, verb)
		}
		if finding.Code == "" {
			t.Errorf("`james %s`: envelope carries no stable code", verb)
		}
		if strings.TrimSpace(stderr) == "" {
			// Not every verb prints an exitStatus-only stderr; this is a
			// routing guard, not a requirement, so only record it.
			t.Logf("`james %s %s`: stderr is empty (verb reports through its own exitStatus)",
				verb, strings.Join(args, " "))
		}
	}
	// The table must not keep dead entries: one per walked verb, no extras.
	for name := range want {
		found := false
		for _, verb := range verbs {
			if verb == name {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("jsonFailureArgs names %q, which no command in the tree carries", name)
		}
	}
}

// failingAdapter is the armed provider: every operation reports the same
// classified AWS failure the operator saw in the R46 measurement, so no test
// here spawns a process or touches a socket.
type failingAdapter struct{ code string }

var _ adapter.Adapter = failingAdapter{}

func (a failingAdapter) Contract() adapter.Contract { return adapter.Shared() }

func (a failingAdapter) Observe(adapter.Options) (adapter.Observation, error) {
	return adapter.Observation{}, adapter.CLIError{Code: a.code}
}

func (a failingAdapter) Propose(adapter.Options) ([]adapter.Proposal, error) {
	return nil, adapter.CLIError{Code: a.code}
}

func (a failingAdapter) Start(adapter.Options) (adapter.Plan, error) {
	return adapter.Plan{}, adapter.CLIError{Code: a.code}
}

func (a failingAdapter) Stop(adapter.Options) (adapter.Plan, error) {
	return adapter.Plan{}, adapter.CLIError{Code: a.code}
}

func (a failingAdapter) Destroy(adapter.Options) (adapter.Plan, error) {
	return adapter.Plan{}, adapter.CLIError{Code: a.code}
}

// failingDeps wires the fixture store to the armed adapter. The sink refuses
// to be reached: an adapter failure must write nothing.
func failingDeps(t *testing.T, fx fixture, code string) ActionDeps {
	t.Helper()
	return ActionDeps{
		Store: fx.store,
		Sink:  &recordingSink{},
		NewAdapter: func(name, account string, regions []string) (adapter.Adapter, error) {
			return failingAdapter{code: code}, nil
		},
		At: "2026-12-01T12:00:00Z",
	}
}

// wantAdapterStderr is the text surface for a classified provider failure on a
// billed verb. v1.5.0 printed "james: aws: aws_failed" and the generic help fix;
// R64 (JMS-118) supersedes that text: the message is the refusal's own
// sentence and the fix is selected from the cause. The code and the exit status
// are unchanged, which is what R46.1/R46.2 pin.
const wantAdapterStderr = "james: the AWS CLI call failed\nfix: " +
	"read the provider's message and correct the request; if it named nothing, " +
	"check the profile, region and provider id with 'james preflight <card>'; no card was changed\n"

// TestPlanJSONAdapterFailureEmitsEnvelope is R46.1 and R46.2 for the plan
// verb: start, stop and destroy each exit non-zero and print exactly one
// envelope whose code is the verb's stable provider code and whose fix names
// an action.
func TestPlanJSONAdapterFailureEmitsEnvelope(t *testing.T) {
	for _, op := range []string{adapter.StartOp, adapter.StopOp, adapter.DestroyOp} {
		op := op
		t.Run(op, func(t *testing.T) {
			fx := newActionFixture(t, "active")
			code, stdout, stderr := runExecute(t, standAlone(t, newPlanVerbWith(failingDeps(t, fx, awscli.CodeGeneric))),
				"plan", op, "jms-1", "--json")
			if code != ExitUsage {
				t.Errorf("exit = %d, want %d (unchanged by the envelope)", code, ExitUsage)
			}
			finding := decodeOneEnvelope(t, "plan "+op, stdout)
			if finding.Code != awscli.CodeGeneric {
				t.Errorf("envelope code = %q, want %q", finding.Code, awscli.CodeGeneric)
			}
			if finding.Fix == "" || finding.Message == "" {
				t.Errorf("envelope error = %+v, want a message and a fix", finding)
			}
			if finding.Fix == genericHelpFix {
				t.Errorf("envelope fix is the generic help line, want the action that resolves aws_failed")
			}
			// R46.5: stderr is byte-identical to v1.5.0.
			if stderr != wantAdapterStderr {
				t.Errorf("stderr = %q, want %q", stderr, wantAdapterStderr)
			}
		})
	}
}

// TestDestroyJSONAdapterFailureEmitsEnvelope is R46.1 for the destroy verb.
func TestDestroyJSONAdapterFailureEmitsEnvelope(t *testing.T) {
	fx := newActionFixture(t, "active")
	code, stdout, stderr := runExecute(t, standAlone(t, newDestroyVerbWith(failingDeps(t, fx, awscli.CodeGeneric))),
		"destroy", "jms-1", "--json")
	if code != ExitUsage {
		t.Errorf("exit = %d, want %d", code, ExitUsage)
	}
	finding := decodeOneEnvelope(t, "destroy", stdout)
	if finding.Code != awscli.CodeGeneric {
		t.Errorf("envelope code = %q, want %q", finding.Code, awscli.CodeGeneric)
	}
	if stderr != wantAdapterStderr {
		t.Errorf("stderr = %q, want %q", stderr, wantAdapterStderr)
	}
}

// TestJSONFailureKeepsProviderCodeForEveryDenial proves the envelope reuses
// the adapter's stable code table instead of inventing a code: each
// classified denial reaches stdout as the code the provider layer reports.
func TestJSONFailureKeepsProviderCodeForEveryDenial(t *testing.T) {
	for _, code := range []string{awscli.CodePermission, awscli.CodeTimeout, awscli.CodeSpawnFailed, awscli.CodeBadJSON, awscli.CodeNotFound, awscli.CodeGeneric} {
		code := code
		t.Run(code, func(t *testing.T) {
			fx := newActionFixture(t, "active")
			_, stdout, _ := runExecute(t, standAlone(t, newPlanVerbWith(failingDeps(t, fx, code))), "plan", "start", "jms-1", "--json")
			finding := decodeOneEnvelope(t, "plan start", stdout)
			if finding.Code != code {
				t.Errorf("envelope code = %q, want %q", finding.Code, code)
			}
			mapped, ok := adapter.RefusalForDenial(awscli.Denial{Code: code})
			if !ok {
				t.Fatalf("no RefusalForDenial mapping for %q", code)
			}
			if finding.Fix != mapped.Fix {
				t.Errorf("envelope fix = %q, want the adapter's existing fix %q", finding.Fix, mapped.Fix)
			}
		})
	}
}

// TestPlanProviderFailureTextCarriesTheCause is R46.4 as amended by R64: without
// --json the invocation still prints nothing on stdout and still prints the
// v1.5.0 message line, but the fix line is now selected from the provider's
// cause instead of the generic help text (amended 2026-12-09, JMS-118).
func TestPlanProviderFailureTextCarriesTheCause(t *testing.T) {
	fx := newActionFixture(t, "active")
	code, stdout, stderr := runExecute(t, standAlone(t, newPlanVerbWith(failingDeps(t, fx, awscli.CodeGeneric))), "plan", "start", "jms-1")
	if code != ExitUsage {
		t.Errorf("exit = %d, want %d", code, ExitUsage)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty without --json", stdout)
	}
	if stderr != wantAdapterStderr {
		t.Errorf("stderr = %q, want %q", stderr, wantAdapterStderr)
	}
}

// TestJSONFailureNeverDoubleEmits guards the one-envelope rule for a verb that
// prints its own failure envelope before returning: show's argument refusal was
// already on stdout in v1.5.0 and must not gain a second document.
func TestJSONFailureNeverDoubleEmits(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	code, stdout, stderr := runExecute(t, NewRootCmd(&bytes.Buffer{}, &bytes.Buffer{}), "show", "--json")
	if code != ExitUsage {
		t.Fatalf("exit = %d, want %d", code, ExitUsage)
	}
	finding := decodeOneEnvelope(t, "show", stdout)
	if finding.Code != "show_argument_missing" {
		t.Errorf("envelope code = %q, want show_argument_missing", finding.Code)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty (v1.5.0 wrote nothing there for this refusal)", stderr)
	}
}

// TestNonJSONFailureStillPrintsNoEnvelope proves the renderer is keyed on the
// flag, not on the error: the same failing path without --json leaves stdout
// empty.
func TestNonJSONFailureStillPrintsNoEnvelope(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	code, stdout, _ := runExecute(t, NewRootCmd(&bytes.Buffer{}, &bytes.Buffer{}), "list")
	if code != ExitUsage {
		t.Fatalf("exit = %d, want %d", code, ExitUsage)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty on the text surface", stdout)
	}
}

// TestFailureEnvelopeIgnoresAlreadyReportedStatus pins the annotation guard:
// a verb that wrote its envelope through emitEnvelope returns exitStatus, and
// the renderer must leave it alone even if the annotation were the only proof.
func TestFailureEnvelopeIgnoresAlreadyReportedStatus(t *testing.T) {
	c := &cobra.Command{Use: "probe"}
	c.Flags().Bool("json", false, "")
	if err := c.Flags().Set("json", "true"); err != nil {
		t.Fatal(err)
	}
	if !jsonRequested(c) {
		t.Fatal("jsonRequested = false, want true")
	}
	if failureEnvelopeNeeded(c, &exitStatus{code: ExitFindings}) {
		t.Error("failureEnvelopeNeeded = true for exitStatus, want false (already reported)")
	}
	markEnvelopeEmitted(c)
	if !envelopeEmitted(c) {
		t.Error("envelopeEmitted = false after mark")
	}
	if failureEnvelopeNeeded(c, errors.New("boom")) {
		t.Error("failureEnvelopeNeeded = true after the command already emitted its envelope")
	}
}
