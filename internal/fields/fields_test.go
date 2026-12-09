package fields_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/fields"
	"github.com/algoboy-kevin/go-james/internal/model"
)

// collectTags walks a struct type and counts every yaml spelling it can
// decode. It is used to prove that the stored card has no typed derived value
// and that each declared/observed spelling appears in exactly one section.
func collectTags(t reflect.Type, out map[string]int) {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return
	}
	for i := 0; i < t.NumField(); i++ {
		tag := strings.Split(t.Field(i).Tag.Get("yaml"), ",")[0]
		if tag == "" || tag == "-" {
			continue
		}
		out[tag]++
		collectTags(t.Field(i).Type, out)
	}
}

func TestSetRejectsObservedField(t *testing.T) {
	names := fields.Names(fields.Observed)
	if len(names) != 7 {
		t.Fatalf("observed field count = %d, want 7: %v", len(names), names)
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			f, refused := fields.CheckWrite(fields.Set, name)
			if !refused {
				t.Fatalf("CheckWrite(set, %q) allowed an observed write", name)
			}
			if f.Code != "field_owner_violation" {
				t.Errorf("code = %q, want field_owner_violation", f.Code)
			}
			if f.Severity != model.SeverityError {
				t.Errorf("severity = %q, want error", f.Severity)
			}
			if f.Field != name {
				t.Errorf("field = %q, want %q", f.Field, name)
			}
			if !strings.Contains(f.Message, `"`+name+`"`) || !strings.Contains(f.Message, "observe") {
				t.Errorf("message = %q, want the field and the owning verb", f.Message)
			}
			wantFix := `james observe <card> ` + name + `=<value> --how "<command you ran or API you read>"`
			if f.Fix != wantFix {
				t.Errorf("fix = %q, want %q", f.Fix, wantFix)
			}
			if f.Fix != fields.RetryCommand(fields.Observe, name) {
				t.Errorf("fix does not match RetryCommand(observe, %q): %q", name, f.Fix)
			}
			if got := fields.Writer(name); got != fields.Observe {
				t.Errorf("Writer(%q) = %q, want observe", name, got)
			}
		})
	}
}

func TestObserveRejectsDeclaredField(t *testing.T) {
	names := fields.Names(fields.Declared)
	if len(names) != 17 {
		t.Fatalf("declared field count = %d, want 17: %v", len(names), names)
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			f, refused := fields.CheckWrite(fields.Observe, name)
			if !refused {
				t.Fatalf("CheckWrite(observe, %q) allowed a declared write", name)
			}
			if f.Code != "field_owner_violation" {
				t.Errorf("code = %q, want field_owner_violation", f.Code)
			}
			if f.Severity != model.SeverityError {
				t.Errorf("severity = %q, want error", f.Severity)
			}
			if f.Field != name {
				t.Errorf("field = %q, want %q", f.Field, name)
			}
			if !strings.Contains(f.Message, `"`+name+`"`) || !strings.Contains(f.Message, "set") {
				t.Errorf("message = %q, want the field and the owning verb", f.Message)
			}
			wantFix := "james set <card> " + name + "=<value>"
			if f.Fix != wantFix {
				t.Errorf("fix = %q, want %q", f.Fix, wantFix)
			}
			if f.Fix != fields.RetryCommand(fields.Set, name) {
				t.Errorf("fix does not match RetryCommand(set, %q): %q", name, f.Fix)
			}
			if got := fields.Writer(name); got != fields.Set {
				t.Errorf("Writer(%q) = %q, want set", name, got)
			}
		})
	}
}

func TestDerivedNeverTyped(t *testing.T) {
	derived := fields.Names(fields.Derived)
	if len(derived) != 4 {
		t.Fatalf("derived field count = %d, want 4: %v", len(derived), derived)
	}

	// No verb may write a derived field, and there is no retry command to
	// suggest: a derived value is computed, never typed.
	for _, name := range derived {
		t.Run(name, func(t *testing.T) {
			for _, verb := range []fields.Verb{fields.Set, fields.Observe} {
				f, refused := fields.CheckWrite(verb, name)
				if !refused {
					t.Errorf("CheckWrite(%s, %q) allowed a derived write", verb, name)
					continue
				}
				if f.Code != "derived_field_typed" {
					t.Errorf("code = %q, want derived_field_typed", f.Code)
				}
				if !strings.Contains(f.Message, name) || !strings.Contains(f.Message, "no writer") {
					t.Errorf("message = %q, want the field and no writer", f.Message)
				}
				if !strings.Contains(f.Fix, `remove "`+name+`"`) {
					t.Errorf("fix = %q, want the field removed", f.Fix)
				}
			}
			if got := fields.Writer(name); got != "" {
				t.Errorf("Writer(%q) = %q, want no writer", name, got)
			}
			for _, verb := range []fields.Verb{fields.Set, fields.Observe} {
				if got := fields.RetryCommand(verb, name); got != "" {
					t.Errorf("RetryCommand(%s, %q) = %q, want no retry command", verb, name, got)
				}
			}
		})
	}

	// The card type itself must have no derived spelling anywhere, and the
	// declared/observed spellings must live in exactly their own sections.
	all := make(map[string]int)
	collectTags(reflect.TypeOf(model.Card{}), all)
	declaredTags := make(map[string]int)
	collectTags(reflect.TypeOf(model.DeclaredFields{}), declaredTags)
	observedTags := make(map[string]int)
	collectTags(reflect.TypeOf(model.ObservedFields{}), observedTags)

	for _, name := range derived {
		if all[name] != 0 {
			t.Errorf("model.Card types a derived field %q (%d occurrence(s))", name, all[name])
		}
	}
	for _, name := range fields.Names(fields.Declared) {
		if declaredTags[name] != 1 || observedTags[name] != 0 || all[name] != 1 {
			t.Errorf("declared %q occurrences: card=%d declared=%d observed=%d, want 1/1/0",
				name, all[name], declaredTags[name], observedTags[name])
		}
	}
	for _, name := range fields.Names(fields.Observed) {
		if observedTags[name] != 1 || declaredTags[name] != 0 || all[name] != 1 {
			t.Errorf("observed %q occurrences: card=%d observed=%d declared=%d, want 1/1/0",
				name, all[name], observedTags[name], declaredTags[name])
		}
	}

	// Identity and log keys are outside the writable field table: `new`
	// creates identity and the writing verb appends a log entry. Any other
	// stored spelling is an unowned field and must fail this test.
	identityAndLog := map[string]bool{
		"id": true, "name": true, "adapter": true,
		"declared": true, "observed": true, "change_log": true,
		"field": true, "verb": true, "how": true, "at": true,
		// version is the member of one workload element (model.Workload),
		// reached by the recursive walk below; the element's own required set
		// is pinned by the schema drift test, not by the ownership table.
		"version": true,
	}
	for tag := range all {
		if identityAndLog[tag] {
			continue
		}
		if _, ok := fields.Of(tag); !ok {
			t.Errorf("stored field %q is in neither the ownership table nor the identity/log allowlist", tag)
		}
	}
}

func TestOwnerTableHasExactlyOneWriterPerField(t *testing.T) {
	seen := make(map[string]bool)
	for _, f := range fields.Table() {
		if seen[f.Name] {
			t.Errorf("field %q appears twice in the ownership table", f.Name)
		}
		seen[f.Name] = true
		want := fields.Verb("")
		switch f.Owner {
		case fields.Declared:
			want = fields.Set
		case fields.Watch:
			want = fields.Set
		case fields.Observed:
			want = fields.Observe
		case fields.Derived:
			want = ""
		default:
			t.Errorf("field %q has unknown owner %q", f.Name, f.Owner)
			continue
		}
		if got := fields.Writer(f.Name); got != want {
			t.Errorf("Writer(%q) = %q, want %q", f.Name, got, want)
		}
	}
	if len(seen) != 32 {
		t.Errorf("table has %d fields, want 32", len(seen))
	}

	// Table() is a copy: a caller editing it cannot change enforcement.
	copied := fields.Table()
	copied[0].Name = "tampered"
	if _, ok := fields.Of("tampered"); ok {
		t.Error("editing Table() changed the canonical ownership table")
	}
}

func TestCheckWritesCollectsEveryRefusal(t *testing.T) {
	got := fields.CheckWrites(fields.Set, "state", "purpose", "address", "cost_per_day", "bogus")
	if len(got) != 4 {
		t.Fatalf("CheckWrites returned %d findings, want 4: %+v", len(got), got)
	}
	wantFields := []string{"state", "address", "cost_per_day", "bogus"}
	for i, name := range wantFields {
		if got[i].Field != name {
			t.Errorf("finding %d field = %q, want %q", i, got[i].Field, name)
		}
	}
	if got[3].Code != "unknown_field" {
		t.Errorf("unknown field code = %q, want unknown_field", got[3].Code)
	}
	if all := fields.CheckWrites(fields.Set, "purpose"); len(all) != 0 {
		t.Errorf("CheckWrites(set, purpose) = %+v, want no refusal", all)
	}
}

// TestWatchMembersAreSetOwned is the R35.1 ownership half: the four watch
// block members are in the A4 table with `set` as their only writer, while the
// three R22 derived values stay outside it and keep the derived refusal.
func TestWatchMembersAreSetOwned(t *testing.T) {
	want := []string{"watch.paths", "watch.processes", "watch.services", "watch.freshness"}
	got := fields.Names(fields.Watch)
	if len(got) != len(want) {
		t.Fatalf("watch class has %d fields, want %d: %v", len(got), len(want), got)
	}
	for i, name := range want {
		if got[i] != name {
			t.Fatalf("watch class[%d] = %q, want %q", i, got[i], name)
		}
	}
	for _, name := range want {
		if _, refused := fields.CheckWrite(fields.Set, name); refused {
			t.Errorf("set may not write %q", name)
		}
		if got := fields.Writer(name); got != fields.Set {
			t.Errorf("Writer(%q) = %q, want set", name, got)
		}
		f, refused := fields.CheckWrite(fields.Observe, name)
		if !refused || f.Code != "field_owner_violation" {
			t.Errorf("observe write of %q = (%+v, %v), want a field_owner_violation", name, f, refused)
		}
		if want := "james set <card> " + name + "=<value>"; f.Fix != want {
			t.Errorf("retry for %q = %q, want %q", name, f.Fix, want)
		}
	}
	for _, name := range model.R22DerivedFields() {
		if _, found := fields.Of(name); found {
			t.Errorf("derived value %q is in the ownership table: it must have no writer", name)
		}
	}
}
