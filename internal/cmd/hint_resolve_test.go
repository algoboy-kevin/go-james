// R60.1/R60.2: hints are rendered from the command registry and every hint the
// binary can emit resolves against it. A wrong verb or flag fails here rather
// than printing an instruction that exits 2.
package cmd

import (
	"bytes"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/status"
)

// emittedHint matches one `james …` invocation inside operator text: it stops
// at a closing quote, a newline or the closing parenthesis that ends a cost
// marker, so the surrounding prose is not captured as an argument.
var emittedHint = regexp.MustCompile(`(james [^'\n)]+)`)

// hintsInText returns every hint string a rendered surface printed.
func hintsInText(text string) []string {
	var out []string
	for _, match := range emittedHint.FindAllStringSubmatch(text, -1) {
		if hint := strings.TrimRight(match[1], " \t"); hint != "" {
			out = append(out, hint)
		}
	}
	return out
}

// TestEveryHintVariantResolves is R60.2 at the builder: every hint the command
// layer can render is resolved against the same cobra tree the binary
// dispatches from, so its verb path and each of its flags must exist.
func TestEveryHintVariantResolves(t *testing.T) {
	root := NewRootCmd(io.Discard, io.Discard)
	variants := hintVariants()
	if len(variants) == 0 {
		t.Fatal("the builder enumerated no hints; the walk would be vacuous")
	}
	for _, variant := range variants {
		text := variant.String()
		if _, err := resolveHint(root, text); err != nil {
			t.Errorf("hint %q does not resolve: %v", text, err)
		}
	}
}

// TestFixturePriceHintNamesSetPrice is R60.1 for the marker's hint: the text the
// surfaces print is the builder's rendering of the catalog writer that actually
// clears a fixture marker, not a literal, and it names the price form the
// component takes.
func TestFixturePriceHintNamesSetPrice(t *testing.T) {
	root := NewRootCmd(io.Discard, io.Discard)
	card := fixtureCard()
	cases := map[string]string{
		status.ComponentInstance: "james catalog set-price t4g.micro --hourly <rate> --region us-east-1",
		status.ComponentStorage:  "james catalog set-price gp3 --per-gb-month <rate> --region us-east-1",
	}
	for component, want := range cases {
		builder := priceFixHint(card, component)
		if got := priceProbeCommand(card, component); got != builder.String() {
			t.Errorf("%s hint = %q, builder renders %q", component, got, builder.String())
		}
		if got := builder.String(); got != want {
			t.Errorf("%s hint = %q, want %q", component, got, want)
		}
		if err := builder.resolve(root); err != nil {
			t.Errorf("%s hint does not resolve: %v", component, err)
		}
	}
}

// TestPriceHintSurfacesEmitResolvingHints is R60.2 end to end: the four
// surfaces that print the fixture repair hint - the list/plan text marker,
// show --why, the apply refusal and the strict-price finding - each print a
// string whose verb path and flags resolve.
func TestPriceHintSurfacesEmitResolvingHints(t *testing.T) {
	root := NewRootCmd(io.Discard, io.Discard)
	deps := watchDeps([]byte(showWhyCardYAML))
	card := watchDecodedCard(t, showWhyCardYAML)

	list := NewListVerb(deps)
	var listOut bytes.Buffer
	list.SetOut(&listOut)
	list.SilenceUsage = true
	list.SilenceErrors = true
	list.SetArgs(nil)
	if err := list.Execute(); err != nil {
		t.Fatalf("list: %v; stdout=%q", err, listOut.String())
	}

	why, err := runShowCapture(t, deps, "web-1", "--why")
	if err != nil {
		t.Fatalf("show --why: %v; stdout=%q", err, why)
	}

	refusal, ok := fixturePriceApplyRefusal(card.ID, card).(*actionRefusal)
	if !ok {
		t.Fatalf("plan refusal type = %T, want *actionRefusal", fixturePriceApplyRefusal(card.ID, card))
	}

	findings := fixturePriceFindings(priceFixtureStore{files: map[string][]byte{
		"machines/web-1.yaml": []byte(showWhyCardYAML),
	}})
	if len(findings) == 0 {
		t.Fatal("check produced no fixture finding to walk")
	}

	surfaces := map[string]string{
		"list":       listOut.String(),
		"show --why": why,
		"plan fix":   refusal.refusal.Fix,
		"check fix":  findings[0].Fix,
	}
	for name, text := range surfaces {
		hints := hintsInText(text)
		if len(hints) == 0 {
			t.Errorf("%s printed no hint; got %q", name, text)
			continue
		}
		for _, hint := range hints {
			if _, err := resolveHint(root, hint); err != nil {
				t.Errorf("%s printed %q: %v", name, hint, err)
			}
		}
	}
}

// TestResolveHintRejectsDeadVerbAndFlag is the walk's own control: the v1.7.0
// string fails on the verb, and a real verb with a flag it does not declare
// fails on the flag. Without this, a resolver that accepted everything would
// make the walk above pass vacuously.
func TestResolveHintRejectsDeadVerbAndFlag(t *testing.T) {
	root := NewRootCmd(io.Discard, io.Discard)
	if _, err := resolveHint(root, "james catalog price-probe t4g.micro --region us-east-1"); err == nil {
		t.Fatal("the v1.7.0 price-probe hint resolved; the walk cannot catch a dead verb")
	} else if !strings.Contains(err.Error(), "price-probe") {
		t.Fatalf("error = %v, want it to name the missing verb", err)
	}
	if _, err := resolveHint(root, "james catalog set-price gp3 --hour 1 --region us-east-1"); err == nil {
		t.Fatal("a hint with an undeclared --hour flag resolved; the walk cannot catch a dead flag")
	} else if !strings.Contains(err.Error(), "--hour") {
		t.Fatalf("error = %v, want it to name the undeclared flag", err)
	}
}

// TestDraftImageHintResolves is R60.1 for the other hint list.go renders: the
// status draft row's image hint names `catalog set-image` and the four flags
// that verb declares.
func TestDraftImageHintResolves(t *testing.T) {
	root := NewRootCmd(io.Discard, io.Discard)
	if _, err := resolveHint(root, draftImageHint().String()); err != nil {
		t.Fatalf("draft image hint does not resolve: %v", err)
	}
	// The row text keeps the wording an operator already reads.
	line := draftLine(draftEntry{Path: "machines/web-1.yaml", Card: fixtureCard()}, false)
	if !strings.Contains(line, "run '"+draftImageHint().String()+"'") {
		t.Fatalf("draft row = %q, want the builder's set-image hint", line)
	}
}
