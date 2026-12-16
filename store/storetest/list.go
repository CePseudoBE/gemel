package storetest

import (
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

// ListingStore is an EntityStore that also lists its entities.
type ListingStore interface {
	store.EntityStore
	store.EntityLister
}

// RunEntityLister checks that the stores built by newStore follow the EntityLister contract.
func RunEntityLister(t *testing.T, newStore func(t *testing.T) ListingStore) {
	t.Helper()
	t.Run("empty store", func(t *testing.T) {
		assertListed(t, newStore(t))
	})
	t.Run("list agrees with get, ordered by ID", func(t *testing.T) {
		s := newStore(t)
		floor := core.Entity{
			ID:     mustParseID(t, "urn:ngsi-ld:Floor:K2"),
			Anchor: core.Anchor{Origin: core.GPS{Lat: 50.8, Lon: 4.4}, FloorHeight: 3},
		}
		room := roomEntity(t, "b")
		room.Relationships = map[string]core.EntityID{core.IsPartOf: floor.ID, "near": mustParseID(t, "urn:ngsi-ld:Room:a")}
		room.Place = core.Place{Kind: core.PlaceLocal, Local: core.Local{X: 1, Y: 2, Floor: 2}}
		room.Properties["name"] = core.Property{Value: core.TextValue("Lab"), ObservedAt: t0}
		room.Properties["open"] = core.Property{Value: core.BoolValue(true), ObservedAt: t0}
		for _, e := range []core.Entity{floor, room, {ID: mustParseID(t, "urn:ngsi-ld:Room:a")}, {ID: mustParseID(t, "urn:ngsi-ld:Room:B")}} {
			if err := s.Create(t.Context(), e); err != nil {
				t.Fatalf("Create(%s) error = %v", e.ID, err)
			}
		}
		mustApply(t, s, core.Change{EntityID: room.ID, Name: "co2", Property: property(900, "ppm", t0.Add(time.Hour))})
		assertListed(t, s, "urn:ngsi-ld:Floor:K2", "urn:ngsi-ld:Room:B", "urn:ngsi-ld:Room:a", "urn:ngsi-ld:Room:b")
	})
	t.Run("list returns copies", func(t *testing.T) {
		s := newStore(t)
		room := roomEntity(t, "a")
		if err := s.Create(t.Context(), room); err != nil {
			t.Fatal(err)
		}
		delete(mustList(t, s)[0].Properties, "co2")
		assertProperties(t, mustList(t, s)[0], room.Properties)
	})
}

func mustList(t *testing.T, s ListingStore) []core.Entity {
	t.Helper()
	entities, err := s.List(t.Context())
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	return entities
}

func assertListed(t *testing.T, s ListingStore, want ...string) {
	t.Helper()
	listed := mustList(t, s)
	ids := make([]string, 0, len(listed))
	for _, e := range listed {
		ids = append(ids, e.ID.String())
		single := mustGet(t, s, e.ID)
		assertProperties(t, e, single.Properties)
		if !maps.Equal(e.Relationships, single.Relationships) {
			t.Errorf("%s: Relationships = %v, want %v", e.ID, e.Relationships, single.Relationships)
		}
		assertPlace(t, e, single.Place, single.Anchor)
	}
	if !slices.Equal(ids, want) {
		t.Errorf("List() = %v, want %v", ids, want)
	}
}
