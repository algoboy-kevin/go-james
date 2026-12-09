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

// TestScopeAndIncarnationsRoundTrip proves the two v1.3.0 storage members
// survive strict encode/decode unchanged: the scope a creation verb wrote once
// and the append-only incarnation history stay readable from the card alone.
// Both are untagged Card members, so this is the only place the YAML spelling
// ("scope"/"incarnations", with account/region and n/provider_id inside) is
// pinned; the schema and A4 reflection tables cannot see them by design.
func TestScopeAndIncarnationsRoundTrip(t *testing.T) {
	card := model.Card{
		ID: "web-1", Name: "web", Adapter: "aws",
		Declared: model.DeclaredFields{LoginUser: "ubuntu", Port: 22},
		Observed: model.ObservedFields{State: "running", Address: "10.0.0.8", ProviderID: "i-222"},
		Scope:    &model.Scope{Account: "prod-profile", Region: "us-east-1"},
		Incarnations: []model.Incarnation{
			{N: 1, ProviderID: "i-111"},
			{N: 2, ProviderID: "i-222"},
		},
	}
	front, err := yaml.Marshal(&card)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	rendered := string(front)
	for _, want := range []string{
		"scope:\n    account: prod-profile\n    region: us-east-1\n",
		// go.yaml.in/yaml/v3 quotes the plain scalar "n" because YAML 1.1 reads
		// it as a boolean; the key is still the incarnation number.
		"incarnations:\n    - \"n\": 1\n      provider_id: i-111\n    - \"n\": 2\n      provider_id: i-222\n",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered card does not contain %q:\n%s", want, rendered)
		}
	}

	document := append(append([]byte("---\n"), front...), []byte("---\n")...)
	var decoded model.Card
	if _, findings := yamlio.Decode("web-1.yaml", document, &decoded); len(findings) != 0 {
		t.Fatalf("strict decode findings = %+v", findings)
	}
	if !reflect.DeepEqual(decoded.Scope, card.Scope) {
		t.Fatalf("round trip scope = %+v, want %+v", decoded.Scope, card.Scope)
	}
	if !reflect.DeepEqual(decoded.Incarnations, card.Incarnations) {
		t.Fatalf("round trip incarnations = %+v, want %+v", decoded.Incarnations, card.Incarnations)
	}

	// A hand-written card spells the same key without quotes; both forms must
	// decode to the same history, so the writer's quoting is cosmetic only.
	plain := []byte(strings.Replace(rendered, `"n": 1`, "n: 1", 1))
	var plainDecoded model.Card
	plainDocument := append(append([]byte("---\n"), plain...), []byte("---\n")...)
	if _, findings := yamlio.Decode("web-1.yaml", plainDocument, &plainDecoded); len(findings) != 0 {
		t.Fatalf("strict decode of a plain `n:` key found %+v", findings)
	}
	if !reflect.DeepEqual(plainDecoded.Incarnations, card.Incarnations) {
		t.Fatalf("plain `n:` round trip incarnations = %+v, want %+v", plainDecoded.Incarnations, card.Incarnations)
	}

	// The members are independent: a card with a history but no scope keeps
	// the history and stays decodable.
	card.Scope = nil
	front, err = yaml.Marshal(&card)
	if err != nil {
		t.Fatalf("marshal without scope: %v", err)
	}
	if strings.Contains(string(front), "scope:") {
		t.Fatalf("absent scope block was rendered:\n%s", front)
	}
	if !strings.Contains(string(front), "provider_id: i-222") {
		t.Fatalf("incarnation history was dropped with the scope:\n%s", front)
	}
}

// v121CardYAML is the exact byte rendering of a v1.2.1 card, captured from the
// writer at 98a376c before scope/incarnations existed. It is a literal on
// purpose: any change to the key order, indentation or an accidentally
// defaulted optional member shows up as a diff in this test.
const v121CardYAML = `id: web-1
name: web
adapter: aws
declared:
    purpose: web tier
    notes: ""
    keep: true
    key_pointer: ""
    login_user: ubuntu
    port: 22
    route: ""
    hourly_rate: "0.10"
    monthly_rate: "72.00"
    rate_source: catalog
    desired_build: ""
observed:
    state: running
    address: 10.0.0.8
    size: t3.small
    specs: 2cpu
    running_build: v1
    provider_id: i-123
change_log:
    - field: state
      verb: observe
      how: aws ec2 describe-instances
      at: "2026-12-01T00:00:00Z"
`

// v121Card is the fixture v121CardYAML was rendered from: a card written
// before v1.3.0, so it carries neither scope nor incarnations.
func v121Card() model.Card {
	return model.Card{
		ID: "web-1", Name: "web", Adapter: "aws",
		Declared: model.DeclaredFields{
			Purpose: "web tier", Keep: true, LoginUser: "ubuntu", Port: 22,
			HourlyRate: "0.10", MonthlyRate: "72.00", RateSource: "catalog",
		},
		Observed: model.ObservedFields{
			State: "running", Address: "10.0.0.8", Size: "t3.small",
			Specs: "2cpu", RunningBuild: "v1", ProviderID: "i-123",
		},
		ChangeLog: []model.Change{{
			Field: "state", Verb: "observe",
			How: "aws ec2 describe-instances", At: "2026-12-01T00:00:00Z",
		}},
	}
}

// TestScopelessCardRendersByteIdenticalToV121 is the compatibility gate: a
// card holding neither member must render exactly the bytes the v1.2.1 writer
// produced, and must strict-decode back with no findings and no members.
func TestScopelessCardRendersByteIdenticalToV121(t *testing.T) {
	card := v121Card()
	front, err := yaml.Marshal(&card)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(front) != v121CardYAML {
		t.Fatalf("v1.2.1 card rendering changed:\n--- got ---\n%s\n--- want ---\n%s", front, v121CardYAML)
	}
	for _, key := range []string{"scope:", "incarnations:"} {
		if strings.Contains(string(front), key) {
			t.Fatalf("v1.2.1 card rendered an empty optional section %q:\n%s", key, front)
		}
	}

	document := append(append([]byte("---\n"), front...), []byte("---\n")...)
	var decoded model.Card
	if _, findings := yamlio.Decode("web-1.md", document, &decoded); len(findings) != 0 {
		t.Fatalf("strict decode of a v1.2.1 card found %+v", findings)
	}
	if decoded.Scope != nil {
		t.Errorf("v1.2.1 card decoded scope = %+v, want nil", decoded.Scope)
	}
	if len(decoded.Incarnations) != 0 {
		t.Errorf("v1.2.1 card decoded incarnations = %+v, want none", decoded.Incarnations)
	}
}

// TestIncompleteScopeRendersNoBlock pins the half-written rule: a scope the
// card cannot support (no account, no region, or no pointer) is omitted
// entirely rather than rendered as `account: ""`. Absence means UNKNOWN, so a
// billed verb refuses it; a half-written block would instead claim a location.
func TestIncompleteScopeRendersNoBlock(t *testing.T) {
	cases := []struct {
		name  string
		scope *model.Scope
	}{
		{"no scope", nil},
		{"no account", &model.Scope{Region: "us-east-1"}},
		{"no region", &model.Scope{Account: "prod-profile"}},
		{"neither member", &model.Scope{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			card := v121Card()
			card.Scope = tc.scope
			front, err := yaml.Marshal(&card)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if strings.Contains(string(front), "scope:") {
				t.Fatalf("incomplete scope %+v was rendered:\n%s", tc.scope, front)
			}
			if string(front) != v121CardYAML {
				t.Fatalf("dropping an incomplete scope changed the rest of the card:\n%s", front)
			}
		})
	}
}

// TestDiskLabelIsTheOneDiskRule is R43.1's rendering rule at the model
// boundary: a declared size and type render as "10 GB gp3", a size with no type
// keeps the size and claims no type, and an absent or non-positive size is not
// a disk at all (never "0 GB").
func TestDiskLabelIsTheOneDiskRule(t *testing.T) {
	cases := []struct {
		name       string
		storageGB  int
		volumeType string
		want       string
	}{
		{"absent", 0, "", ""},
		{"negative is not a size", -10, "gp3", ""},
		{"size only", 10, "", "10 GB"},
		{"size and type", 10, "gp3", "10 GB gp3"},
		{"type is trimmed", 38, " gp3 ", "38 GB gp3"},
		{"type without size claims nothing", 0, "gp3", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := model.DiskLabel(tc.storageGB, tc.volumeType); got != tc.want {
				t.Errorf("DiskLabel(%d, %q) = %q, want %q", tc.storageGB, tc.volumeType, got, tc.want)
			}
		})
	}
}

// TestDeclaredDiskIsOptionalAndRoundTrips is R43.4 at the file boundary: a card
// that declares a disk stores the pair and decodes it back, and a card that
// declares none keeps the pre-R43 bytes (proven by
// TestScopelessCardRendersByteIdenticalToV121, which this test extends with the
// member's presence).
func TestDeclaredDiskIsOptionalAndRoundTrips(t *testing.T) {
	card := v121Card()
	card.Declared.StorageGB = 10
	card.Declared.VolumeType = "gp3"
	front, err := yaml.Marshal(&card)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	text := string(front)
	for _, want := range []string{"storage_gb: 10", "volume_type: gp3"} {
		if !strings.Contains(text, want) {
			t.Fatalf("declared disk did not render %q:\n%s", want, text)
		}
	}

	document := append(append([]byte("---\n"), front...), []byte("---\n")...)
	var decoded model.Card
	if _, findings := yamlio.Decode("web-1.md", document, &decoded); len(findings) != 0 {
		t.Fatalf("strict decode of a card with a declared disk found %+v", findings)
	}
	if decoded.Declared.StorageGB != 10 || decoded.Declared.VolumeType != "gp3" {
		t.Errorf("decoded disk = %d/%q, want 10/gp3", decoded.Declared.StorageGB, decoded.Declared.VolumeType)
	}

	// The pair is optional: the same card without it renders neither member.
	plain, err := yaml.Marshal(v121Card())
	if err != nil {
		t.Fatalf("marshal plain: %v", err)
	}
	for _, absent := range []string{"storage_gb", "volume_type"} {
		if strings.Contains(string(plain), absent) {
			t.Fatalf("a card that declares no disk rendered %q:\n%s", absent, plain)
		}
	}
}
