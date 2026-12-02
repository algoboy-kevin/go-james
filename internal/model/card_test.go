package model_test

import (
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// TestWatchSchemaRoundTrip proves the declared watch block survives strict
// encode/decode unchanged, while a card with no watch block stays clean.
func TestWatchSchemaRoundTrip(t *testing.T) {
	card := model.Card{
		ID: "web-1", Name: "web", Adapter: "aws",
		Declared: model.DeclaredFields{LoginUser: "ubuntu", Port: 2222},
		Observed: model.ObservedFields{State: "active", Address: "10.0.0.8"},
		Watch: &model.WatchConfig{
			Paths:     []string{"/srv/app", "/var/log/app"},
			Processes: []string{"nginx", "/usr/sbin/sshd"},
			Services:  []string{"nginx", "sshd"},
			Freshness: "30m",
		},
	}
	front, err := yaml.Marshal(&card)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	document := append(append([]byte("---\n"), front...), []byte("---\n")...)
	var decoded model.Card
	if _, findings := yamlio.Decode("web-1.yaml", document, &decoded); len(findings) != 0 {
		t.Fatalf("strict decode findings = %+v", findings)
	}
	if !reflect.DeepEqual(decoded.Watch, card.Watch) {
		t.Fatalf("round trip watch = %+v, want %+v", decoded.Watch, card.Watch)
	}
	if decoded.ID != card.ID || decoded.Declared.LoginUser != card.Declared.LoginUser ||
		decoded.Observed.Address != card.Observed.Address {
		t.Fatalf("identity or connection fields changed: %+v", decoded)
	}
	if decoded.Watch == nil || decoded.Watch.Freshness != "30m" ||
		len(decoded.Watch.Paths) != 2 || len(decoded.Watch.Processes) != 2 || len(decoded.Watch.Services) != 2 {
		t.Fatalf("watch block lost: %+v", decoded.Watch)
	}

	card.Watch = nil
	front, err = yaml.Marshal(&card)
	if err != nil {
		t.Fatalf("marshal without watch: %v", err)
	}
	if strings.Contains(string(front), "watch:") {
		t.Fatalf("absent watch block was rendered:\n%s", front)
	}
}

// TestR22DerivedNamesAreNotStored pins the spellings set refuses and validate
// reports; no Card or DeclaredFields member may carry one of these values.
func TestR22DerivedNamesAreNotStored(t *testing.T) {
	names := model.R22DerivedFields()
	if len(names) != 3 {
		t.Fatalf("derived names = %q, want three", names)
	}
	for _, name := range names {
		if !model.IsR22Derived(name) || model.R22DerivedFinding("c.yaml", name, name).Code != model.DerivedTypedCode {
			t.Errorf("%q is not recognised as a refused derived value", name)
		}
	}
	typ := reflect.TypeOf(model.DeclaredFields{})
	for i := 0; i < typ.NumField(); i++ {
		for _, name := range names {
			if strings.Split(typ.Field(i).Tag.Get("yaml"), ",")[0] == name {
				t.Errorf("declared field %q stores a derived value", name)
			}
		}
	}
}
