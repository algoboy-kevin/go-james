package cmd

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/status"
)

// showWhyCardYAML is one priced card with both components: an hourly rate the
// card declares (manual) and a declared gp3 disk the shipped seed prices
// (fixture). Every breakdown line is non-empty, so a missing part is visible.
const showWhyCardYAML = `---
id: web-1
name: web-1
adapter: aws
declared:
  purpose: test
  notes: ""
  keep: true
  key_pointer: keys/web-1.pem
  login_user: ubuntu
  port: 22
  route: ""
  hourly_rate: "0.0108"
  monthly_rate: ""
  rate_source: manual
  desired_build: ""
  storage_gb: 10
  volume_type: gp3
observed:
  state: active
  address: 10.0.0.8
  size: t4g.micro
  specs: ""
  running_build: ""
  provider_id: i-fixture
scope:
  account: dev-profile
  region: us-east-1
change_log:
  - field: state
    verb: observe
    how: aws ec2 describe-instances
    at: 2023-11-14T22:00:00Z
---
# web-1
`

// showWhyUnpricedCardYAML is R55.4's card: a draft `new` writes. It names a
// valid rate source and carries no rate and no disk, so its cost is unknown for
// want of inputs, not because anything is refused.
const showWhyUnpricedCardYAML = `---
id: web-1
name: web-1
adapter: aws
declared:
  purpose: test
  notes: ""
  keep: false
  key_pointer: ""
  login_user: ubuntu
  port: 22
  route: ""
  hourly_rate: ""
  monthly_rate: ""
  rate_source: manual
  desired_build: ""
observed:
  state: draft
  address: ""
  size: ""
  specs: ""
  running_build: ""
  provider_id: ""
scope:
  account: dev-profile
  region: us-east-1
change_log: []
---
# web-1
`

// showWhyPartAmount matches one part line's amount: the figure printed between
// the arithmetic and the source.
var showWhyPartAmount = regexp.MustCompile(` = ([0-9]+\.[0-9]{2})   source: `)

// showWhyHeader matches the breakdown's cost/day line and captures its figure.
var showWhyHeader = regexp.MustCompile(`(?m)^cost/day ([?0-9.]+)`)

// showWhySum parses a printed breakdown and returns its header figure and the
// sum of its part amounts, in cents. It is the machine form of R55.1: the lines
// the operator reads must add up to the number above them.
func showWhySum(t *testing.T, text string) (header int64, sum int64, parts int) {
	t.Helper()
	head := showWhyHeader.FindStringSubmatch(text)
	if head == nil {
		t.Fatalf("no cost/day header in %q", text)
	}
	if head[1] == status.Unknown {
		t.Fatalf("cost/day is ? in %q", text)
	}
	header = showWhyCents(t, head[1])
	for _, match := range showWhyPartAmount.FindAllStringSubmatch(text, -1) {
		sum += showWhyCents(t, match[1])
		parts++
	}
	return header, sum, parts
}

func showWhyCents(t *testing.T, figure string) int64 {
	t.Helper()
	whole, frac, ok := strings.Cut(figure, ".")
	if !ok || len(frac) != 2 {
		t.Fatalf("figure %q is not a two-place dollar amount", figure)
	}
	dollars, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		t.Fatalf("figure %q: %v", figure, err)
	}
	part, err := strconv.ParseInt(frac, 10, 64)
	if err != nil {
		t.Fatalf("figure %q: %v", figure, err)
	}
	return dollars*100 + part
}

// TestShowWhyPrintsPartsThatSumToTheDay is R55.1 end to end through the real
// verb: `show --why` prints one line per cost input with its rate, arithmetic
// and source, and those lines sum to the cost/day figure above them.
func TestShowWhyPrintsPartsThatSumToTheDay(t *testing.T) {
	text, err := runShowCapture(t, watchDeps([]byte(showWhyCardYAML)), "web-1", "--why")
	if err != nil {
		t.Fatalf("show --why: %v; stdout=%q", err, text)
	}
	for _, want := range []string{
		"cost/day 0.29   (~8.58/month)\n",
		"instance",
		"t4g.micro",
		"0.0108/h x 24 = 0.26",
		"source: manual",
		"storage",
		"10 GB gp3",
		"0.08/GB-month x 10 / 30 = 0.03",
		"source: catalog (fixture)",
		"james catalog set-price gp3 --per-gb-month <rate> --region us-east-1",
		"unaccounted: none",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("show --why missing %q; got %q", want, text)
		}
	}
	// The figure the operator audits is printed once: --why replaces the
	// one-line cost rather than printing it beside the breakdown.
	if strings.Contains(text, "cost/day: ") {
		t.Errorf("show --why printed the one-line cost as well: %q", text)
	}
	header, sum, parts := showWhySum(t, text)
	if parts != 2 {
		t.Fatalf("breakdown printed %d part lines, want 2: %q", parts, text)
	}
	if sum != header {
		t.Fatalf("parts sum to %d cents, header says %d cents: %q", sum, header, text)
	}
}

// TestShowWhyNamesMissingInputs is R55.2: a `?` total names the input the card
// does not carry, for each shape the derivation can be missing one.
func TestShowWhyNamesMissingInputs(t *testing.T) {
	t.Run("no price for the region", func(t *testing.T) {
		card := strings.Replace(showWhyCardYAML, "region: us-east-1", "region: eu-west-9", 1)
		text, err := runShowCapture(t, watchDeps([]byte(card)), "web-1", "--why")
		if err != nil {
			t.Fatalf("show --why: %v; stdout=%q", err, text)
		}
		if !strings.Contains(text, "cost/day ?\n") {
			t.Fatalf("cost/day is not ? without a regional price: %q", text)
		}
		if !strings.Contains(text, "  missing: volume_price_per_gb_month\n") {
			t.Fatalf("missing input not named: %q", text)
		}
	})

	t.Run("declared disk with no size", func(t *testing.T) {
		card := strings.Replace(showWhyCardYAML, "  storage_gb: 10\n", "", 1)
		text, err := runShowCapture(t, watchDeps([]byte(card)), "web-1", "--why")
		if err != nil {
			t.Fatalf("show --why: %v; stdout=%q", err, text)
		}
		if !strings.Contains(text, "  missing: storage_gb\n") {
			t.Fatalf("undeclared storage_gb not named: %q", text)
		}
	})
}

// TestShowWhyUnpricedCardExitsZero is R55.4: a card with no cost inputs prints
// the missing inputs and exits 0, rather than an empty table or a failure.
func TestShowWhyUnpricedCardExitsZero(t *testing.T) {
	text, err := runShowCapture(t, watchDeps([]byte(showWhyUnpricedCardYAML)), "web-1", "--why")
	if err == nil {
		// exit 0: the verb returns no error at all.
	} else {
		if exit, ok := err.(*readExit); ok {
			t.Fatalf("show --why on an unpriced card exited %d, want 0: %v; stdout=%q", exit.Code, err, text)
		}
		t.Fatalf("show --why: %v; stdout=%q", err, text)
	}
	for _, want := range []string{
		"cost/day ?\n",
		"  missing: hourly_rate\n",
		"  missing: monthly_rate\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("show --why missing %q; got %q", want, text)
		}
	}
}

// showWhyCostWire is the `cost` member's documented shape, decoded strictly so
// a renamed or dropped key fails the test rather than passing silently.
type showWhyCostWire struct {
	Total       string `json:"total"`
	CurrencyDay string `json:"currency_day"`
	Parts       []struct {
		Kind   string `json:"kind"`
		Rate   string `json:"rate"`
		Unit   string `json:"unit"`
		Amount string `json:"amount"`
		Source string `json:"source"`
	} `json:"parts"`
	Missing []string `json:"missing"`
}

// TestShowJSONCarriesTheCostBreakdown is R55.3: `show --json` carries the same
// breakdown as fields - total, unit, parts and missing - while cost_per_day
// keeps its key and its value.
func TestShowJSONCarriesTheCostBreakdown(t *testing.T) {
	stdout, err := runShowCapture(t, watchDeps([]byte(showWhyCardYAML)), "web-1", "--json")
	if err != nil {
		t.Fatalf("show --json: %v; stdout=%q", err, stdout)
	}
	_, fields, err := output.DecodeEnvelope([]byte(stdout))
	if err != nil {
		t.Fatalf("decode show envelope: %v; stdout=%q", err, stdout)
	}
	raw, ok := fields["cost"]
	if !ok {
		t.Fatalf("show envelope carries no cost member: %s", stdout)
	}
	var wire showWhyCostWire
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&wire); err != nil {
		t.Fatalf("cost member does not decode strictly: %v; raw=%s", err, raw)
	}

	var costPerDay string
	if err := json.Unmarshal(fields["cost_per_day"], &costPerDay); err != nil {
		t.Fatalf("decode cost_per_day: %v", err)
	}
	if wire.Total != costPerDay {
		t.Errorf("cost.total = %q, cost_per_day = %q: one envelope cannot carry two answers", wire.Total, costPerDay)
	}
	if wire.CurrencyDay != "USD" {
		t.Errorf("currency_day = %q, want USD", wire.CurrencyDay)
	}
	if wire.Total != "0.29" {
		t.Errorf("cost.total = %q, want 0.29", wire.Total)
	}
	if len(wire.Parts) != 2 {
		t.Fatalf("parts = %d, want instance and storage: %s", len(wire.Parts), raw)
	}
	var sum int64
	for _, part := range wire.Parts {
		if !status.IsClosedPriceSource(status.PriceSource(part.Source)) {
			t.Errorf("part %s source %q is outside R50's enum", part.Kind, part.Source)
		}
		if part.Rate == "" || part.Unit == "" || part.Amount == "" {
			t.Errorf("part %s is incomplete: %+v", part.Kind, part)
		}
		sum += showWhyCents(t, part.Amount)
	}
	if want := showWhyCents(t, wire.Total); sum != want {
		t.Errorf("sum(parts) = %d cents, total = %d cents: %s", sum, want, raw)
	}
	if len(wire.Missing) != 0 {
		t.Errorf("missing = %v, want empty for a fully priced card", wire.Missing)
	}
	// An empty list is a fact; null is not. The member must stay an array.
	if !bytes.Contains(raw, []byte(`"missing":[]`)) || !bytes.Contains(raw, []byte(`"parts":[`)) {
		t.Errorf("cost member does not carry arrays: %s", raw)
	}
}

// TestShowBreakdownAgreesWithList is S18 §6: the breakdown's total equals the
// same card's `list --json` cost_per_day, so the explanation and the fleet row
// cannot drift.
func TestShowBreakdownAgreesWithList(t *testing.T) {
	deps := watchDeps([]byte(showWhyCardYAML))
	text, err := runShowCapture(t, deps, "web-1", "--why")
	if err != nil {
		t.Fatalf("show --why: %v; stdout=%q", err, text)
	}
	showHeader := showWhyHeader.FindStringSubmatch(text)
	if showHeader == nil {
		t.Fatalf("no cost/day header in %q", text)
	}

	list := NewListVerb(deps)
	var out bytes.Buffer
	list.SetOut(&out)
	list.SilenceUsage = true
	list.SilenceErrors = true
	list.SetArgs([]string{"--json"})
	if err := list.Execute(); err != nil {
		t.Fatalf("list --json: %v; stdout=%q", err, out.String())
	}
	_, fields, err := output.DecodeEnvelope(out.Bytes())
	if err != nil {
		t.Fatalf("decode list envelope: %v; stdout=%q", err, out.String())
	}
	var rows []struct {
		CostPerDay string `json:"cost_per_day"`
	}
	if err := json.Unmarshal(fields["cards"], &rows); err != nil {
		t.Fatalf("decode list cards: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("list rows = %d, want 1", len(rows))
	}
	if rows[0].CostPerDay != showHeader[1] {
		t.Fatalf("list cost_per_day = %q, show --why header = %q", rows[0].CostPerDay, showHeader[1])
	}
}

// TestShowCostWhyRendersOverlaySource pins the source wording for the three
// catalog layers without touching the shared catalog: an overlay part says so
// and carries no repair command, a fixture part carries the S14 fix.
func TestShowCostWhyRendersOverlaySource(t *testing.T) {
	card := watchDecodedCard(t, showWhyCardYAML)
	breakdown := status.CostBreakdown("machines/web-1.yaml", costInput(card))
	breakdown.Parts[1].Source = status.PriceSourceOverlay

	var out bytes.Buffer
	showCostWhy(&out, card, breakdown, breakdown.Total)
	got := out.String()
	if !strings.Contains(got, "source: catalog (overlay)") {
		t.Fatalf("overlay part does not name its layer: %q", got)
	}
	if strings.Contains(got, "set-price") {
		t.Fatalf("an overlay part must not carry a fixture repair command: %q", got)
	}
}

// watchDecodedCard decodes one fixture card through the strict store reader,
// so a test card that drifts from the schema fails here rather than in show.
func watchDecodedCard(t *testing.T, data string) model.Card {
	t.Helper()
	cards, findings, err := readStore(watchDeps([]byte(data)))
	if err != nil || len(findings) != 0 || len(cards) != 1 {
		t.Fatalf("decode fixture card: cards=%d findings=%v err=%v", len(cards), findings, err)
	}
	return cards[0].card
}
