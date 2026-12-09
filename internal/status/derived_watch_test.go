package status_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/status"
)

func watchedCard() model.Card {
	return model.Card{
		Observed: model.ObservedFields{State: "active", ProviderID: "i-fixture"},
		Watch: &model.WatchConfig{
			Paths:     []string{"/srv/app"},
			Processes: []string{"nginx"},
			Services:  []string{"zebra", "nginx"},
			Freshness: "30m",
		},
	}
}

// TestR22Liveness is the R22.1 evidence for the observed-facts path.
func TestR22Liveness(t *testing.T) {
	for _, tc := range []struct {
		state string
		want  string
	}{
		{"active", status.Live},
		{"running", status.Live},
		{"stopped", status.Down},
		{"destroyed", status.Down},
		{"", status.UnknownValue},
		{"draft", status.UnknownValue},
	} {
		if got := status.Liveness(tc.state); got != tc.want {
			t.Errorf("Liveness(%q) = %q, want %q", tc.state, got, tc.want)
		}
	}
}

// TestR22Freshness is the R22.2 evidence: matcher, path TTL and boundary.
func TestR22Freshness(t *testing.T) {
	now := time.Unix(1_700_003_600, 0)
	facts := status.WatchFacts{
		Processes: []string{"1 nginx -g daemon off"},
		MTimeSec:  1_700_001_800, // exactly 30m old: fresh
		MTimeOK:   true,
	}
	if got, f := status.Freshness(watchedCard(), facts, now); got != status.Fresh || f.Code != "" {
		t.Fatalf("fresh at boundary = %q,%v, want fresh with no finding", got, f)
	}

	stale := facts
	stale.MTimeSec--
	if got, f := status.Freshness(watchedCard(), stale, now); got != status.StaleValue || f.Code != "" {
		t.Fatalf("one second older = %q,%v, want stale", got, f)
	}

	absent := facts
	absent.Processes = nil
	if got, f := status.Freshness(watchedCard(), absent, now); got != status.StaleValue || f.Code != "" {
		t.Fatalf("missing process = %q,%v, want stale", got, f)
	}

	card := watchedCard()
	card.Watch.Freshness = "not-a-duration"
	if got, f := status.Freshness(card, facts, now); got != status.UnknownValue || f.Code != status.CodeWatchInvalid {
		t.Fatalf("invalid window = %q,%v, want UNKNOWN and %s", got, f, status.CodeWatchInvalid)
	}
}

// TestR22ServiceSet is the R22.3 evidence: only declared services that were
// actually seen appear, in deterministic order.
func TestR22ServiceSet(t *testing.T) {
	facts := status.WatchFacts{
		Processes: []string{"1 nginx -g daemon off", "2 php-fpm: pool www"},
		MTimeOK:   true,
	}
	got, f := status.ServiceSet(watchedCard(), facts)
	want := []string{"nginx"}
	if !reflect.DeepEqual(got, want) || f.Code != "" {
		t.Fatalf("service set = %q,%v, want %q", got, f, want)
	}
	card := watchedCard()
	card.Watch.Services = []string{"zebra", "nginx", "sshd"}
	facts.Processes = append(facts.Processes, "3 /usr/sbin/sshd -D")
	got, f = status.ServiceSet(card, facts)
	want = []string{"nginx", "sshd"}
	if !reflect.DeepEqual(got, want) || f.Code != "" {
		t.Fatalf("sorted service set = %q,%v, want %q", got, f, want)
	}
}

// TestR22DeniedProbe is the R22.4 evidence: every refusal renders UNKNOWN with
// the stable code and does not read the supplied fact values.
func TestR22DeniedProbe(t *testing.T) {
	now := time.Unix(1_700_003_600, 0)
	for _, code := range []string{
		status.CodeProbeDenied, status.CodeProbeFailed, status.CodeProbeInvalid,
	} {
		facts := status.WatchFacts{
			Processes: []string{"1 nginx"},
			MTimeSec:  now.Unix(),
			MTimeOK:   true,
			Findings:  []model.Finding{status.ProbeRefusal("derived.freshness", code, "probe denied")},
		}
		section := status.Derive(watchedCard(), facts, now)
		if section.Liveness != status.Live {
			t.Errorf("%s: liveness = %q, want the observed-state value live", code, section.Liveness)
		}
		if section.Freshness != status.UnknownValue || section.Services[0] != status.UnknownValue {
			t.Errorf("%s: section = %+v, want UNKNOWN for freshness and services", code, section)
		}
		if !hasCode(section.Findings, code) {
			t.Errorf("%s: findings = %+v, want the stable code", code, section.Findings)
		}
	}
}

// TestR22NoWatch proves the acceptance case: no watch config means liveness
// from observed state only and the other two values UNKNOWN with a code.
func TestR22NoWatch(t *testing.T) {
	card := model.Card{Observed: model.ObservedFields{State: "stopped", ProviderID: "i-fixture"}}
	section := status.Derive(card, status.WatchFacts{}, time.Unix(1_700_003_600, 0))
	if section.Liveness != status.Down || section.Freshness != status.UnknownValue ||
		!reflect.DeepEqual(section.Services, []string{status.UnknownValue}) {
		t.Fatalf("no-watch section = %+v", section)
	}
	if !hasCode(section.Findings, status.CodeNoWatch) {
		t.Fatalf("no-watch findings = %+v, want %s", section.Findings, status.CodeNoWatch)
	}
}

func hasCode(findings []model.Finding, code string) bool {
	for _, f := range findings {
		if f.Code == code {
			return true
		}
	}
	return false
}

// TestWithCardStampsStorePath is JMS-73: a derived finding built by the pure
// rules carries no card path, so the render boundary stamps one on a copy and
// never mutates the slice it was handed.
func TestWithCardStampsStorePath(t *testing.T) {
	card := model.Card{Observed: model.ObservedFields{State: "stopped", ProviderID: "i-fixture"}}
	section := status.Derive(card, status.WatchFacts{}, time.Unix(1_700_003_600, 0))
	if len(section.Findings) == 0 {
		t.Fatal("precondition: a no-watch card must derive findings")
	}
	for _, f := range section.Findings {
		if f.Card != "" {
			t.Fatalf("precondition: Derive must leave the card empty, got %+v", f)
		}
	}
	stamped := status.WithCard("machines/web-1.yaml", section.Findings)
	if len(stamped) != len(section.Findings) {
		t.Fatalf("WithCard dropped findings: %d, want %d", len(stamped), len(section.Findings))
	}
	for _, f := range stamped {
		if f.Card != "machines/web-1.yaml" {
			t.Fatalf("stamped finding card = %q, want the store path", f.Card)
		}
	}
	for _, f := range section.Findings {
		if f.Card != "" {
			t.Fatalf("WithCard mutated its input: %+v", f)
		}
	}
	if got := status.WithCard("machines/x.yaml", nil); got != nil {
		t.Fatalf("WithCard(nil) = %v, want nil", got)
	}
}
