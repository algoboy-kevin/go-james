package gates_test

import (
	"reflect"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/model"
)

// TestResolveEvidence is the table-driven A11 resolver test. Every refusal
// case is checked for a stable code and for path/field/fix on the finding;
// every acceptance case is checked for the parsed command/API reference.
func TestResolveEvidence(t *testing.T) {
	const path = "machines/web-1.yaml"
	const field = "how"
	cases := []struct {
		name, how            string
		ok                   bool
		code                 string
		wantCommand, wantAPI string
	}{
		{"empty", "", false, "evidence_missing", "", ""},
		{"whitespace", "   ", false, "evidence_missing", "", ""},
		{"i think", "I think it is running", false, "evidence_free_text", "", ""},
		{"probably", "probably stopped", false, "evidence_free_text", "", ""},
		{"guess with real command", "I think aws ec2 describe-instances", false, "evidence_free_text", "", ""},
		{"free text", "the box looks up", false, "evidence_free_text", "", ""},
		{"single word", "aws", false, "evidence_free_text", "", ""},
		{"hermes command", "hermes ops show WEB-1", true, "", "hermes ops show WEB-1", ""},
		{"aws command", "aws ec2 describe-instances --instance-ids i-1", true, "", "aws ec2 describe-instances --instance-ids i-1", ""},
		{"api read", "GET /v1/machines/WEB-1", true, "", "", "GET /v1/machines/WEB-1"},
		{"url api", "curl -s https://api.example/v1/machines", true, "", "curl -s https://api.example/v1/machines", ""},
		{"quoted", `"aws ec2 describe-instances"`, true, "", "aws ec2 describe-instances", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ref, finding, ok := gates.ResolveEvidence(path, field, tc.how)
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v (finding=%+v)", ok, tc.ok, finding)
			}
			if tc.ok {
				if finding != (model.Finding{}) {
					t.Errorf("finding on accepted evidence = %+v, want zero", finding)
				}
				if ref.Raw == "" {
					t.Error("accepted reference has empty Raw")
				}
				if ref.Command != tc.wantCommand || ref.API != tc.wantAPI {
					t.Errorf("reference = %+v, want Command=%q API=%q", ref, tc.wantCommand, tc.wantAPI)
				}
				return
			}
			if ref != (gates.Reference{}) {
				t.Errorf("refused evidence returned a reference: %+v", ref)
			}
			if finding.Code != tc.code {
				t.Errorf("code = %q, want %q", finding.Code, tc.code)
			}
			if finding.Severity != model.SeverityError {
				t.Errorf("severity = %q, want error", finding.Severity)
			}
			if finding.Card != path || finding.Field != field {
				t.Errorf("path/field = %q/%q, want %q/%q", finding.Card, finding.Field, path, field)
			}
			if finding.Message == "" || finding.Fix == "" {
				t.Errorf("message/fix must both be set: %+v", finding)
			}
		})
	}
}

// TestResolveEvidenceReportsPathFieldFix proves the resolver does not hardcode
// the locating members: a caller-supplied path and field are carried through.
func TestResolveEvidenceReportsPathFieldFix(t *testing.T) {
	_, finding, ok := gates.ResolveEvidence("cards/db-2.yaml", "observed.state", "probably up")
	if ok {
		t.Fatal("guess was accepted")
	}
	if finding.Card != "cards/db-2.yaml" || finding.Field != "observed.state" {
		t.Errorf("finding location = %q/%q, want cards/db-2.yaml/observed.state", finding.Card, finding.Field)
	}
	if finding.Fix == "" {
		t.Error("refusal has no fix")
	}
}

// TestResolveEvidenceIsPure calls the resolver twice with the same input and
// checks the two results are identical, then mutates one result and checks the
// next call is unaffected. No I/O or package state is involved.
func TestResolveEvidenceIsPure(t *testing.T) {
	first, firstFinding, firstOK := gates.ResolveEvidence("c.yaml", "how", "aws ec2 describe-instances")
	second, secondFinding, secondOK := gates.ResolveEvidence("c.yaml", "how", "aws ec2 describe-instances")
	if !firstOK || !secondOK || !reflect.DeepEqual(first, second) || firstFinding != secondFinding {
		t.Fatal("resolver is not deterministic across calls")
	}
	first.Raw = "tampered"
	firstFinding.Code = "tampered"
	third, thirdFinding, thirdOK := gates.ResolveEvidence("c.yaml", "how", "aws ec2 describe-instances")
	if !thirdOK || third.Raw == "tampered" || thirdFinding.Code == "tampered" {
		t.Fatal("editing a result changed a later call")
	}
}
