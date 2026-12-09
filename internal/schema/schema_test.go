package schema_test

import (
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/fields"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/schema"
)

// requiredTags is the Go side of the required drift check: yaml tags without
// ,omitempty on a model struct. A field added to a struct must land in the
// shipped schema or this test fails.
func requiredTags(t *testing.T, typ reflect.Type) []string {
	t.Helper()
	if typ.Kind() != reflect.Struct {
		t.Fatalf("requiredTags: %s is not a struct", typ)
	}
	out := make([]string, 0, typ.NumField())
	for i := 0; i < typ.NumField(); i++ {
		tag := strings.Split(typ.Field(i).Tag.Get("yaml"), ",")
		name := tag[0]
		if name == "" || name == "-" {
			continue
		}
		optional := false
		for _, opt := range tag[1:] {
			if opt == "omitempty" {
				optional = true
			}
		}
		if !optional {
			out = append(out, name)
		}
	}
	return out
}

func rule(t *testing.T, file, path string) schema.Rule {
	t.Helper()
	r, ok := schema.RuleFor(file, path)
	if !ok {
		t.Fatalf("%s has no assertions at %q", file, path)
	}
	return r
}

// withoutOptional drops the members a card may omit: the embedded schema lists
// only required members, so those two live in the enum projection alone.
func withoutOptional(names []string) []string {
	optional := map[string]bool{}
	for _, name := range model.OptionalStoredFields() {
		optional[name] = true
	}
	out := make([]string, 0, len(names))
	for _, name := range names {
		if !optional[name] {
			out = append(out, name)
		}
	}
	return out
}

func equalSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := append([]string(nil), a...), append([]string(nil), b...)
	sort.Strings(x)
	sort.Strings(y)
	return reflect.DeepEqual(x, y)
}

func TestSchemaDrift(t *testing.T) {
	t.Run("dialect", func(t *testing.T) {
		for _, name := range schema.Names() {
			got, err := schema.DialectOf(name)
			if err != nil {
				t.Fatalf("%s dialect: %v", name, err)
			}
			if got != schema.Dialect {
				t.Errorf("%s $schema = %q, want %q", name, got, schema.Dialect)
			}
		}
	})

	// required: schema lists must equal the Go model tags and the A4 table.
	requiredCases := []struct {
		name, file, path string
		want             []string
	}{
		{"machine root", schema.MachineFile, "", requiredTags(t, reflect.TypeOf(model.Card{}))},
		{"declared", schema.MachineFile, "properties.declared", withoutOptional(fields.Names(fields.Declared))},
		{"observed", schema.MachineFile, "properties.observed", withoutOptional(fields.Names(fields.Observed))},
		{"change entry", schema.MachineFile, "properties.change_log.items", requiredTags(t, reflect.TypeOf(model.Change{}))},
		{"config root", schema.ConfigFile, "", requiredTags(t, reflect.TypeOf(model.Config{}))},
		{"adapter entry", schema.ConfigFile, "properties.adapters.items", requiredTags(t, reflect.TypeOf(model.AdapterConfig{}))},
		{"defaults", schema.ConfigFile, "properties.defaults", requiredTags(t, reflect.TypeOf(model.ConfigDefaults{}))},
	}
	for _, tc := range requiredCases {
		t.Run("required/"+tc.name, func(t *testing.T) {
			got := rule(t, tc.file, tc.path).Required
			if !equalSet(got, tc.want) {
				t.Errorf("%s %q required = %v, want %v", tc.file, tc.path, got, tc.want)
			}
		})
	}

	// optional: a member excluded from `required` must still be owned, so the
	// optional list can never hide a field no verb owns.
	t.Run("optional/owned", func(t *testing.T) {
		for _, name := range model.OptionalStoredFields() {
			if _, ok := fields.Of(name); !ok {
				t.Errorf("optional field %q is not in the ownership table", name)
			}
		}
	})

	// enum: ownership lives in fields; the schema repeats it only here.
	enumCases := []struct {
		name, file, path string
		want             []string
	}{
		{"declared owners", schema.MachineFile, "properties.declared.propertyNames", fields.Names(fields.Declared)},
		{"observed owners", schema.MachineFile, "properties.observed.propertyNames", fields.Names(fields.Observed)},
		{"change verbs", schema.MachineFile, "properties.change_log.items.properties.verb", []string{string(fields.Set), string(fields.Observe), model.PreflightVerb}},
		{"rate source", schema.MachineFile, "properties.declared.properties.rate_source", schema.RateSources},
		{"cost source", schema.ConfigFile, "properties.defaults.properties.cost_source", schema.RateSources},
	}
	for _, tc := range enumCases {
		t.Run("enum/"+tc.name, func(t *testing.T) {
			got := rule(t, tc.file, tc.path).Enum
			if !equalSet(got, tc.want) {
				t.Errorf("%s %q enum = %v, want %v", tc.file, tc.path, got, tc.want)
			}
		})
	}

	t.Run("enum/derived fields never allowed", func(t *testing.T) {
		derived := fields.Names(fields.Derived)
		if len(derived) == 0 {
			t.Fatal("fields.Names(Derived) is empty; the drift check would prove nothing")
		}
		for _, name := range schema.Names() {
			rules, err := schema.Rules(name)
			if err != nil {
				t.Fatalf("%s rules: %v", name, err)
			}
			for _, r := range rules {
				for _, v := range r.Enum {
					for _, d := range derived {
						if v == d {
							t.Errorf("%s %q enum admits derived field %q", name, r.Path, d)
						}
					}
				}
			}
		}
	})

	// additionalProperties: every object in both schemas must be closed.
	additionalPaths := map[string][]string{
		schema.MachineFile: {"", "properties.declared", "properties.observed", "properties.change_log.items", "properties.observed.properties.workloads.items"},
		schema.ConfigFile:  {"", "properties.adapters.items", "properties.defaults"},
	}
	for file, paths := range additionalPaths {
		t.Run("additionalProperties/"+file, func(t *testing.T) {
			rules, err := schema.Rules(file)
			if err != nil {
				t.Fatalf("%s rules: %v", file, err)
			}
			seen := make(map[string]bool)
			for _, r := range rules {
				if r.AdditionalProperties != nil {
					seen[r.Path] = true
					if *r.AdditionalProperties {
						t.Errorf("%s %q additionalProperties = true, want false", file, r.Path)
					}
				}
			}
			for _, p := range paths {
				if !seen[p] {
					t.Errorf("%s %q has no additionalProperties assertion", file, p)
				}
			}
			if len(seen) != len(paths) {
				t.Errorf("%s has additionalProperties at %v, want exactly %v", file, keys(seen), paths)
			}
		})
	}

	// pattern: the JSON text must equal the Go canonical constants.
	patternCases := []struct {
		name, file, path, want string
	}{
		{"id", schema.MachineFile, "properties.id", schema.IDPattern},
		{"adapter", schema.MachineFile, "properties.adapter", schema.AdapterPattern},
		{"max_age", schema.ConfigFile, "properties.defaults.properties.max_age", schema.DurationPattern},
	}
	for _, tc := range patternCases {
		t.Run("pattern/"+tc.name, func(t *testing.T) {
			if got := rule(t, tc.file, tc.path).Pattern; got != tc.want {
				t.Errorf("%s %q pattern = %q, want %q", tc.file, tc.path, got, tc.want)
			}
		})
	}

	t.Run("pattern/discriminates", func(t *testing.T) {
		cases := []struct {
			name, pattern, value string
			want                 bool
		}{
			{"id good", schema.IDPattern, "aws-prod-01", true},
			{"id uppercase", schema.IDPattern, "AWS-prod", false},
			{"id leading dash", schema.IDPattern, "-prod", false},
			{"id double dash", schema.IDPattern, "aws--prod", false},
			{"adapter good", schema.AdapterPattern, "digitalocean", true},
			{"adapter digit first", schema.AdapterPattern, "1aws", false},
			{"duration good", schema.DurationPattern, "24h", true},
			{"duration compound", schema.DurationPattern, "1h30m", true},
			{"duration bare number", schema.DurationPattern, "24", false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				re, err := regexp.Compile(tc.pattern)
				if err != nil {
					t.Fatalf("pattern does not compile: %v", err)
				}
				if got := re.MatchString(tc.value); got != tc.want {
					t.Errorf("MatchString(%q) = %v, want %v", tc.value, got, tc.want)
				}
			})
		}
	})
}

// TestEmbeddedBytesUnchanged proves the Go layer does not rewrite a shipped
// schema: the embedded bytes must be byte-for-byte the on-disk file and stable
// across two reads.
func TestEmbeddedBytesUnchanged(t *testing.T) {
	for _, name := range schema.Names() {
		t.Run(name, func(t *testing.T) {
			a, err := schema.Bytes(name)
			if err != nil {
				t.Fatalf("Bytes: %v", err)
			}
			b, err := schema.Bytes(name)
			if err != nil {
				t.Fatalf("Bytes (second): %v", err)
			}
			if string(a) != string(b) {
				t.Fatal("Bytes returned different bytes on two calls")
			}
			onDisk, err := os.ReadFile(name)
			if err != nil {
				t.Fatalf("read source schema: %v", err)
			}
			if string(a) != string(onDisk) {
				t.Fatal("embedded bytes differ from the on-disk schema")
			}
		})
	}
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
