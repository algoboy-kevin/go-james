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

// TestR23KeyPointerShape pins the storable pointer shape (R23, PRD §6 rule 5):
// a relative path, including a home-relative `~/…`, passes; an absolute path,
// `~user`, a traversal, an inline login and key contents do not. The tilde
// form is the owner's real inventory value (JMS-57) and is stored verbatim.
func TestR23KeyPointerShape(t *testing.T) {
	accept := []string{
		"keys/tokyo.pem",
		"ssh/jms-1",
		"./keys/tokyo.pem",
		"~/.ssh/kevin-tailscale-tokyo.pem",
		"~/keys/tokyo.pem",
	}
	for _, value := range accept {
		if !model.IsKeyPointerPath(value) {
			t.Errorf("IsKeyPointerPath(%q) = false; want true", value)
		}
	}
	refuse := []string{
		"",
		"/etc/ssh/id_rsa",
		"/abs/x.pem",
		"~/../x.pem",
		"~root/x.pem",
		"~",
		"ssh/../../key",
		"../outside/key",
		"ops@203.0.113.10",
		"keys/my key.pem",
		`keys\windows.pem`,
		"-----BEGIN OPENSSH PRIVATE KEY-----",
		"ssh-rsa AAAAB3NzaC1yc2EAAAA",
	}
	for _, value := range refuse {
		if model.IsKeyPointerPath(value) {
			t.Errorf("IsKeyPointerPath(%q) = true; want a refusal", value)
		}
	}
}

// TestKeyPointerArgvIsTheOneRule pins the single rule that replaced the two
// disagreeing predicates (JMS-65): every pointer a card may store resolves to
// one `-i` element, and every value the shape rule refuses resolves to "".
// A relative pointer resolves under the store root (~/.james), never the
// process working directory; a `~/…` pointer expands to home; nothing is left
// relative for exec (which runs no shell) to misinterpret.
func TestKeyPointerArgvIsTheOneRule(t *testing.T) {
	const home = "/home/owner"
	cases := map[string]string{
		"keys/tokyo.pem":         "/home/owner/.james/keys/tokyo.pem",
		"./keys/tokyo.pem":       "/home/owner/.james/keys/tokyo.pem",
		"ssh/jms-1":              "/home/owner/.james/ssh/jms-1",
		"~/.ssh/kevin-tokyo.pem": "/home/owner/.ssh/kevin-tokyo.pem",
		"~/keys/tokyo.pem":       "/home/owner/keys/tokyo.pem",
		// Refused shapes never become an argument, so no -i is built from
		// a value the validator would reject.
		"":                            "",
		"/home/owner/.ssh/id_ed25519": "",
		"~root/x.pem":                 "",
		"~":                           "",
		"../outside/key":              "",
		"ops@203.0.113.10":            "",
	}
	for value, want := range cases {
		if got := model.KeyPointerArgv(value, home); got != want {
			t.Errorf("KeyPointerArgv(%q) = %q; want %q", value, got, want)
		}
	}
	// No home: no resolution and no working-directory fallback. "keys/x.pem"
	// must not come back as a relative path another process could resolve
	// somewhere else.
	for _, value := range []string{"keys/tokyo.pem", "~/.ssh/x.pem"} {
		if got := model.KeyPointerArgv(value, ""); got != "" {
			t.Errorf("KeyPointerArgv(%q, no home) = %q; want \"\"", value, got)
		}
	}
}

// TestKeyPointerShapesAreAcceptedAndResolve guards the table every argv proof
// iterates: each sample must be accepted by the validator the config uses and
// must resolve to its table entry. A shape added to IsKeyPointerPath but not to
// the table is caught here, and a table entry the validator refuses is caught
// too, so the two cannot drift apart silently.
func TestKeyPointerShapesAreAcceptedAndResolve(t *testing.T) {
	const home = "/home/owner"
	shapes := model.KeyPointerShapes()
	if len(shapes) == 0 {
		t.Fatal("KeyPointerShapes is empty: the argv proofs would test nothing")
	}
	seen := map[string]bool{}
	for _, shape := range shapes {
		if shape.Name == "" || shape.Pointer == "" || shape.Argv == nil {
			t.Fatalf("shape %#v is incomplete", shape)
		}
		if seen[shape.Name] {
			t.Fatalf("shape name %q appears twice", shape.Name)
		}
		seen[shape.Name] = true
		if !model.IsKeyPointerPath(shape.Pointer) {
			t.Errorf("shape %q sample %q is not accepted by IsKeyPointerPath", shape.Name, shape.Pointer)
		}
		if got, want := model.KeyPointerArgv(shape.Pointer, home), shape.Argv(home); got != want {
			t.Errorf("shape %q: KeyPointerArgv = %q, table says %q", shape.Name, got, want)
		}
	}
}
