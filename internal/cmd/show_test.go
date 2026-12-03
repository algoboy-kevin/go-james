package cmd

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/status"
)

// TestShowDerivedFindingsCarryCard is JMS-73: show renders each derived finding
// under the store path, in both the text detail and the JSON envelope.
func TestShowDerivedFindingsCarryCard(t *testing.T) {
	detail := NewShowVerbWithRunner(cardPathDeps(), &watchFakeRunner{})
	var text bytes.Buffer
	detail.SetOut(&text)
	detail.SetArgs([]string{"web-1"})
	if err := detail.Execute(); err != nil {
		if _, ok := err.(*readExit); !ok {
			t.Fatalf("show detail: %v; stdout=%q", err, text.String())
		}
	}
	if got := text.String(); !bytes.Contains([]byte(got), []byte(cardPathName+": derived.freshness ["+status.CodeNoWatch+"]")) {
		t.Fatalf("show text does not prefix the finding with its card: %q", got)
	}

	envelope := NewShowVerbWithRunner(cardPathDeps(), &watchFakeRunner{})
	var out bytes.Buffer
	envelope.SetOut(&out)
	envelope.SetArgs([]string{"web-1", "--json"})
	if err := envelope.Execute(); err != nil {
		if _, ok := err.(*readExit); !ok {
			t.Fatalf("show --json: %v; stdout=%q", err, out.String())
		}
	}
	_, fields, err := output.DecodeEnvelope(out.Bytes())
	if err != nil {
		t.Fatalf("decode show envelope: %v; stdout=%q", err, out.String())
	}
	var findings []model.Finding
	if err := json.Unmarshal(fields["findings"], &findings); err != nil {
		t.Fatalf("decode show findings: %v; raw=%s", err, fields["findings"])
	}
	if len(findings) == 0 {
		t.Fatal("show findings is empty, want the no-watch refusals")
	}
	for _, f := range findings {
		if f.Card != cardPathName {
			t.Fatalf("show finding %+v does not name %s", f, cardPathName)
		}
	}
}
