package model_test

import (
	"reflect"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/model"
)

// TestDraftIsDerivedFromProviderID is R51.1/R51.4 at the rule level: the state
// a read verb renders is draft exactly while observed.provider_id is empty, and
// binding the id flips it without a stored flag or a second run.
func TestDraftIsDerivedFromProviderID(t *testing.T) {
	cases := []struct {
		name  string
		card  model.Card
		draft bool
		want  string
	}{
		{
			name:  "card straight out of new",
			card:  model.Card{Observed: model.ObservedFields{}},
			draft: true,
			want:  model.StateDraft,
		},
		{
			name:  "a claimed state without an instance is still a draft",
			card:  model.Card{Observed: model.ObservedFields{State: "active"}},
			draft: true,
			want:  model.StateDraft,
		},
		{
			name:  "bound by observe provider_id",
			card:  model.Card{Observed: model.ObservedFields{State: "active", ProviderID: "i-0123456789abcdef0"}},
			draft: false,
			want:  "active",
		},
		{
			name:  "bound with no observed state yet",
			card:  model.Card{Observed: model.ObservedFields{ProviderID: "i-0123456789abcdef0"}},
			draft: false,
			want:  "",
		},
		{
			name:  "whitespace is not an instance id",
			card:  model.Card{Observed: model.ObservedFields{ProviderID: "   "}},
			draft: true,
			want:  model.StateDraft,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := model.IsDraft(tc.card); got != tc.draft {
				t.Fatalf("IsDraft = %v, want %v", got, tc.draft)
			}
			if got := model.DisplayState(tc.card); got != tc.want {
				t.Fatalf("DisplayState = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestMissingLaunchInputs is R51.2/S15 §3: only the inputs a card can carry are
// named, in launch order, and a complete card reports none rather than a
// placeholder.
func TestMissingLaunchInputs(t *testing.T) {
	cases := []struct {
		name string
		card model.Card
		want []string
	}{
		{
			name: "fresh card with a region",
			card: model.Card{Scope: &model.Scope{Account: "default", Region: "us-east-1"}},
			want: []string{"size", "key_pointer"},
		},
		{
			name: "no scope to resolve an image for",
			card: model.Card{},
			want: []string{"size", "key_pointer", "region image"},
		},
		{
			name: "a declared disk with no size",
			card: model.Card{
				Declared: model.DeclaredFields{KeyPointer: "keys/web-1.pem", VolumeType: "gp3"},
				Observed: model.ObservedFields{Size: "t4g.small"},
				Scope:    &model.Scope{Account: "default", Region: "us-east-1"},
			},
			want: []string{"storage_gb"},
		},
		{
			name: "every input present",
			card: model.Card{
				Declared: model.DeclaredFields{KeyPointer: "keys/web-1.pem", StorageGB: 10, VolumeType: "gp3"},
				Observed: model.ObservedFields{Size: "t4g.small"},
				Scope:    &model.Scope{Account: "default", Region: "us-east-1"},
			},
			want: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := model.MissingLaunchInputs(tc.card); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("MissingLaunchInputs = %v, want %v", got, tc.want)
			}
		})
	}
}
