package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/status"
)

// cardPathCardYAML is a priced card with no watch block: its derived section
// yields refusal findings that carry no store path of their own, and its cost
// row is priced. One card therefore proves both JMS-73 defects.
const cardPathCardYAML = `---
id: web-1
name: web-1
adapter: aws
declared:
  purpose: test
  notes: ""
  keep: true
  key_pointer: ""
  login_user: ubuntu
  port: 22
  route: ""
  hourly_rate: "0.10"
  monthly_rate: ""
  rate_source: manual
  desired_build: v1
observed:
  state: active
  address: 10.0.0.8
  size: ""
  specs: ""
  running_build: v1
  provider_id: ""
change_log: []
---
`

const cardPathName = "machines/web-1.yaml"

func cardPathDeps() ReadDeps {
	return watchDeps([]byte(cardPathCardYAML))
}

// TestStatusDerivedFindingsCarryCard is JMS-73: every derived finding rendered
// by status names its card, and a priced cost row marshals with no finding.
func TestStatusDerivedFindingsCarryCard(t *testing.T) {
	stdout, err := runWatchStatus(t, cardPathDeps(), &watchFakeRunner{})
	if err != nil {
		t.Fatalf("status: %v; stdout=%q", err, stdout)
	}
	_, fields, err := output.DecodeEnvelope([]byte(stdout))
	if err != nil {
		t.Fatalf("decode status envelope: %v; stdout=%q", err, stdout)
	}
	var derived []model.Finding
	if err := json.Unmarshal(fields["derived_findings"], &derived); err != nil {
		t.Fatalf("decode derived findings: %v; raw=%s", err, fields["derived_findings"])
	}
	if len(derived) == 0 {
		t.Fatalf("derived_findings is empty, want the no-watch refusals")
	}
	for _, f := range derived {
		if f.Card != cardPathName {
			t.Fatalf("derived finding %+v does not name %s", f, cardPathName)
		}
	}
	codes := make([]string, 0, len(derived))
	for _, f := range derived {
		codes = append(codes, f.Code)
	}
	if !hasCode(codes, status.CodeNoWatch) {
		t.Fatalf("derived_findings = %q, want %s", codes, status.CodeNoWatch)
	}

	costs := string(fields["costs"])
	if strings.Contains(costs, `"finding"`) {
		t.Fatalf("priced costs carry a finding member: %s", costs)
	}
	if !strings.Contains(costs, `"per_day":"2.40"`) {
		t.Fatalf("costs = %s, want the priced 2.40 row", costs)
	}

	text := runWatchStatusText(t, cardPathDeps(), &watchFakeRunner{})
	if !strings.Contains(text, cardPathName+": derived.freshness ["+status.CodeNoWatch+"]") {
		t.Fatalf("status text does not prefix the finding with its card: %q", text)
	}
}
