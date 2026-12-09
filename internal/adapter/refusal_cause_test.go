package adapter_test

// File refusal_cause_test.go: the JMS-118 / R64 acceptance suite. A provider
// failure must carry the provider's own code and message into the refusal, and
// the fix must be selected from that cause: a deterministic failure never says
// retry. No case here starts a process or reaches AWS.

import (
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/awscli"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

// providerNotFoundBody is what the AWS CLI prints for a describe of an
// instance that does not exist. The released build discarded it.
const providerNotFoundBody = "An error occurred (InvalidInstanceID.NotFound) when calling the " +
	"DescribeInstances operation: The instance ID 'i-0123abcd' does not exist"

// notFoundSentence is the one sentence R64.1 requires, rendered after the
// stable code and joined by an em dash.
const notFoundSentence = "aws_not_found: InvalidInstanceID.NotFound — The instance ID 'i-0123abcd' does not exist"

// TestRefusalCarriesProviderCause is R64.1: a classified failure carries the
// provider's own code and message, and the refusal renders them after the
// stable code, joined by an em dash.
func TestRefusalCarriesProviderCause(t *testing.T) {
	denial := awscli.Classify(providerNotFoundBody, 255, false, false)
	if denial.Code != awscli.CodeNotFound {
		t.Fatalf("Classify = %#v, want the stable not-found code", denial)
	}
	refusal, ok := adapter.RefusalForCall(denial, providerNotFoundBody)
	if !ok {
		t.Fatal("RefusalForCall reported no mapping for a classified denial")
	}
	if refusal.Code != awscli.CodeNotFound {
		t.Errorf("Code = %q, want the unchanged stable %q", refusal.Code, awscli.CodeNotFound)
	}
	if refusal.ProviderCode != "InvalidInstanceID.NotFound" {
		t.Errorf("ProviderCode = %q, want %q", refusal.ProviderCode, "InvalidInstanceID.NotFound")
	}
	if want := "The instance ID 'i-0123abcd' does not exist"; refusal.ProviderMessage != want {
		t.Errorf("ProviderMessage = %q, want %q", refusal.ProviderMessage, want)
	}
	if got := refusal.Sentence(); got != notFoundSentence {
		t.Errorf("Sentence() = %q, want %q", got, notFoundSentence)
	}
	if got := refusal.Error(); got != notFoundSentence {
		t.Errorf("Error() = %q, want the same sentence %q", got, notFoundSentence)
	}
	// The message a text or --json surface prints is that sentence, so the
	// two renderings cannot disagree (R64.3): both print Message verbatim.
	if refusal.Message != notFoundSentence {
		t.Errorf("Message = %q, want the rendered sentence %q", refusal.Message, notFoundSentence)
	}
}

// TestGenericClassificationKeepsItsCause is R64.1's literal example: the
// stable code stays what the classifier decided (aws_failed for an error the
// marker table does not recognise) and the provider's own cause is printed
// beside it instead of a generic paraphrase.
func TestGenericClassificationKeepsItsCause(t *testing.T) {
	generic := awscli.Classify(providerNotFoundBody, 255, false, false)
	// Model the released build's classification: a failure the marker table
	// did not match is reported as the stable generic code.
	generic = awscli.Denial{Code: awscli.CodeGeneric, Kind: awscli.DenialGeneric}
	refusal, ok := adapter.RefusalForCall(generic, providerNotFoundBody)
	if !ok {
		t.Fatal("RefusalForCall reported no mapping")
	}
	want := "aws_failed: InvalidInstanceID.NotFound — The instance ID 'i-0123abcd' does not exist"
	if got := refusal.Sentence(); got != want {
		t.Errorf("Sentence() = %q, want %q", got, want)
	}
	if strings.Contains(refusal.Sentence(), "the AWS CLI call failed") {
		t.Error("the refusal still paraphrases the provider instead of quoting it")
	}
}

// TestFixIsDerivedFromCause is R64.2: a deterministic failure (not found, a
// denied permission, a malformed id) never advises a retry, and only a
// genuinely transient class may.
func TestFixIsDerivedFromCause(t *testing.T) {
	tests := []struct {
		name      string
		stderr    string
		wantCode  string
		mayRetry  bool
		wantInFix []string
	}{
		{
			name:      "not found",
			stderr:    providerNotFoundBody,
			wantCode:  awscli.CodeNotFound,
			mayRetry:  false,
			wantInFix: []string{"james sync", "james adopt --existing"},
		},
		{
			name:      "denied permission",
			stderr:    "An error occurred (UnauthorizedOperation) when calling the StartInstances operation: You are not authorized",
			wantCode:  awscli.CodePermission,
			mayRetry:  false,
			wantInFix: []string{"grant"},
		},
		{
			name:      "malformed id",
			stderr:    "An error occurred (InvalidInstanceID.Malformed) when calling the StartInstances operation: Invalid id: \"web-1\"",
			wantCode:  awscli.CodeGeneric,
			mayRetry:  false,
			wantInFix: []string{"james observe"},
		},
		{
			name:      "parameter rejected",
			stderr:    "An error occurred (InvalidParameterValue) when calling the StartInstances operation: Value (x) for parameter instanceId is invalid.",
			wantCode:  awscli.CodeGeneric,
			mayRetry:  false,
			wantInFix: []string{"correct"},
		},
		{
			name:     "throttled",
			stderr:   "An error occurred (RequestLimitExceeded) when calling the DescribeInstances operation: Request limit exceeded.",
			wantCode: awscli.CodeGeneric,
			mayRetry: true,
		},
		{
			name:     "timeout",
			stderr:   "An error occurred (RequestTimeout) when calling the DescribeInstances operation: Your socket connection to the server was not read.",
			wantCode: awscli.CodeGeneric,
			mayRetry: true,
		},
		{
			name:     "unclassified failure with no provider cause",
			stderr:   "connect ECONNREFUSED 127.0.0.1:443",
			wantCode: awscli.CodeGeneric,
			mayRetry: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			denial := awscli.Classify(tc.stderr, 255, false, false)
			if denial.Code != tc.wantCode {
				t.Fatalf("Classify(%q).Code = %q, want %q", tc.stderr, denial.Code, tc.wantCode)
			}
			refusal, ok := adapter.RefusalForCall(denial, tc.stderr)
			if !ok {
				t.Fatal("RefusalForCall reported no mapping")
			}
			if strings.Contains(refusal.Fix, "retry") != tc.mayRetry {
				t.Errorf("Fix = %q; retry advice = %v, want %v for %q",
					refusal.Fix, strings.Contains(refusal.Fix, "retry"), tc.mayRetry, tc.name)
			}
			for _, want := range tc.wantInFix {
				if !strings.Contains(refusal.Fix, want) {
					t.Errorf("Fix = %q; want it to name %q", refusal.Fix, want)
				}
			}
		})
	}
}

// TestDestroyRefusalCarriesProviderCause proves the billed terminate path
// returns the provider's own cause instead of the hardcoded generic text.
func TestDestroyRefusalCarriesProviderCause(t *testing.T) {
	fake := &fakeRunner{results: []runner.Result{{RC: 255, Stderr: []byte(providerNotFoundBody)}}}
	a := adapter.NewAWSWithRunner("default", []string{"us-east-1"}, fake)

	_, err := a.Destroy(adapter.Options{
		Account: "default", Regions: []string{"us-east-1"},
		How: "aws ec2 describe-instances", PlanID: "plan-1", Yes: true,
		InstanceID: "i-0123abcd",
	})
	if err == nil {
		t.Fatal("Destroy succeeded; want a refusal")
	}
	refusal, ok := err.(adapter.Refusal)
	if !ok {
		t.Fatalf("error %T = %v; want adapter.Refusal", err, err)
	}
	if refusal.Code != awscli.CodeNotFound {
		t.Errorf("Code = %q, want %q", refusal.Code, awscli.CodeNotFound)
	}
	if refusal.ProviderCode != "InvalidInstanceID.NotFound" {
		t.Errorf("ProviderCode = %q, want the provider's own code", refusal.ProviderCode)
	}
	if refusal.Message != notFoundSentence {
		t.Errorf("Message = %q, want %q", refusal.Message, notFoundSentence)
	}
	if strings.Contains(refusal.Fix, "retry") {
		t.Errorf("Fix = %q; a missing instance cannot be retried into existence", refusal.Fix)
	}
}

// TestLifecycleRefusalCarriesProviderCause is the same contract on the billed
// start path: describe succeeds, start-instances fails with a provider code
// the marker table does not know, and the refusal quotes it.
func TestLifecycleRefusalCarriesProviderCause(t *testing.T) {
	const startBody = "An error occurred (IncorrectInstanceState) when calling the StartInstances " +
		"operation: The instance 'i-0123abcd' is not in a state from which it can be started."
	fake := &fakeRunner{results: []runner.Result{
		{RC: 0, Stdout: []byte(`{"Reservations":[{"Instances":[{"InstanceId":"i-0123abcd","State":{"Name":"stopped"}}]}]}`)},
		{RC: 255, Stderr: []byte(startBody)},
	}}
	a := adapter.NewAWSWithRunner("default", []string{"us-east-1"}, fake)

	_, err := a.Start(adapter.Options{
		Account: "default", Regions: []string{"us-east-1"},
		How: "aws ec2 describe-instances", PlanID: "plan-1", Yes: true,
		InstanceID: "i-0123abcd",
	})
	if err == nil {
		t.Fatal("Start succeeded; want a refusal")
	}
	refusal, ok := err.(adapter.Refusal)
	if !ok {
		t.Fatalf("error %T = %v; want adapter.Refusal", err, err)
	}
	if refusal.ProviderCode != "IncorrectInstanceState" {
		t.Errorf("ProviderCode = %q, want the provider's own code", refusal.ProviderCode)
	}
	if !strings.Contains(refusal.Sentence(), "is not in a state") {
		t.Errorf("Sentence() = %q, want the provider's message", refusal.Sentence())
	}
	if strings.Contains(refusal.Fix, "retry") {
		t.Errorf("Fix = %q; a rejected instance state cannot be retried", refusal.Fix)
	}
}

// TestObserveCarriesProviderCauseToCLIError proves the read path keeps the
// provider's cause on the error it returns, so a caller cannot lose it before
// it builds a refusal.
func TestObserveCarriesProviderCauseToCLIError(t *testing.T) {
	fake := &fakeRunner{results: []runner.Result{{RC: 255, Stderr: []byte(providerNotFoundBody)}}}
	a := adapter.NewAWSWithRunner("default", []string{"us-east-1"}, fake)

	_, err := a.Observe(adapter.Options{
		Account: "default", Regions: []string{"us-east-1"},
		How: "aws ec2 describe-instances", InstanceID: "i-0123abcd",
	})
	if err == nil {
		t.Fatal("Observe succeeded; want a refusal")
	}
	refusal, ok := adapter.RefusalForInstanceMiss(err)
	if !ok {
		t.Fatalf("RefusalForInstanceMiss(%v) reported no mapping", err)
	}
	if refusal.ProviderCode != "InvalidInstanceID.NotFound" {
		t.Errorf("ProviderCode = %q, want the provider's own code", refusal.ProviderCode)
	}
	if refusal.Sentence() != notFoundSentence {
		t.Errorf("Sentence() = %q, want %q", refusal.Sentence(), notFoundSentence)
	}
}

// TestRefusalDropsASecretShapedProviderMessage keeps the package's oldest
// promise: provider text is carried, but never credential-shaped text. The
// code survives; a message that looks like a secret is not printed.
func TestRefusalDropsASecretShapedProviderMessage(t *testing.T) {
	const secret = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
	stderr := "An error occurred (UnauthorizedOperation) when calling the StartInstances " +
		"operation: aws_secret_access_key=" + secret
	denial := awscli.Classify(stderr, 255, false, false)
	refusal, ok := adapter.RefusalForCall(denial, stderr)
	if !ok {
		t.Fatal("RefusalForCall reported no mapping")
	}
	if refusal.ProviderCode != "UnauthorizedOperation" {
		t.Errorf("ProviderCode = %q, want the provider's own code", refusal.ProviderCode)
	}
	for _, field := range []string{refusal.ProviderMessage, refusal.Message, refusal.Fix, refusal.Sentence()} {
		if strings.Contains(field, secret) || strings.Contains(field, "wJalr") {
			t.Errorf("refusal text %q echoed credential-shaped provider text", field)
		}
	}
}
