package storetest

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

// RunSubscriptionStore checks that the stores built by newStore follow the SubscriptionStore contract.
func RunSubscriptionStore(t *testing.T, newStore func(t *testing.T) store.SubscriptionStore) {
	t.Helper()
	every := core.Subscription{
		ID: mustParseID(t, "urn:ngsi-ld:Subscription:b"),
		Entities: []core.EntitySelector{
			{Type: "Room"},
			{Type: "Floor", ID: mustParseID(t, "urn:ngsi-ld:Floor:K2")},
		},
		Attributes: []string{"co2", "température <&>"},
		Endpoint:   "https://example.test/hook?key=a%20b&c=d",
	}
	small := core.Subscription{ID: mustParseID(t, "urn:ngsi-ld:Subscription:B"), Attributes: []string{"co2"}, Endpoint: "http://example.test"}

	t.Run("create, list in order, delete", func(t *testing.T) {
		s := newStore(t)
		assertSubscriptions(t, s)
		for _, subscription := range []core.Subscription{every, small} {
			if err := s.CreateSubscription(t.Context(), subscription); err != nil {
				t.Fatalf("CreateSubscription() error = %v", err)
			}
		}
		assertSubscriptions(t, s, small, every)
		if err := s.DeleteSubscription(t.Context(), small.ID); err != nil {
			t.Fatalf("DeleteSubscription() error = %v", err)
		}
		assertSubscriptions(t, s, every)
	})
	t.Run("callers cannot edit what is stored", func(t *testing.T) {
		s := newStore(t)
		given := small
		given.Attributes = []string{"co2"}
		if err := s.CreateSubscription(t.Context(), given); err != nil {
			t.Fatal(err)
		}
		given.Attributes[0] = "edited"
		listed, err := s.ListSubscriptions(t.Context())
		if err != nil || len(listed) != 1 {
			t.Fatalf("ListSubscriptions() = %v, %v", listed, err)
		}
		listed[0].Attributes[0] = "edited"
		assertSubscriptions(t, s, small)
	})
	t.Run("existing ID is kept", func(t *testing.T) {
		s := newStore(t)
		if err := s.CreateSubscription(t.Context(), small); err != nil {
			t.Fatal(err)
		}
		other := every
		other.ID = small.ID
		if err := s.CreateSubscription(t.Context(), other); !errors.Is(err, store.ErrAlreadyExists) {
			t.Errorf("CreateSubscription() error = %v, want ErrAlreadyExists", err)
		}
		assertSubscriptions(t, s, small)
	})
	t.Run("invalid subscription", func(t *testing.T) {
		s := newStore(t)
		invalid := small
		invalid.Endpoint = "ftp://example.test"
		longID := small
		longID.ID = mustParseID(t, "urn:ngsi-ld:Subscription:"+strings.Repeat("a", 8000))
		for _, subscription := range []core.Subscription{invalid, longID} {
			if err := s.CreateSubscription(t.Context(), subscription); !errors.Is(err, core.ErrInvalidSubscription) {
				t.Errorf("CreateSubscription() error = %v, want ErrInvalidSubscription", err)
			}
		}
		assertSubscriptions(t, s)
	})
	t.Run("delete missing", func(t *testing.T) {
		if err := newStore(t).DeleteSubscription(t.Context(), small.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("DeleteSubscription() error = %v, want ErrNotFound", err)
		}
	})
}

func assertSubscriptions(t *testing.T, s store.SubscriptionStore, want ...core.Subscription) {
	t.Helper()
	got, err := s.ListSubscriptions(t.Context())
	if err != nil {
		t.Fatalf("ListSubscriptions() error = %v", err)
	}
	if len(got)+len(want) > 0 && !reflect.DeepEqual(got, want) {
		t.Errorf("ListSubscriptions() = %+v, want %+v", got, want)
	}
}
