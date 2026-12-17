package storetest

import (
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

// UpdatingStore is an EntityStore with history whose entities can be updated.
type UpdatingStore interface {
	store.EntityStore
	store.HistoryStore
	store.EntityUpdater
}

// RunEntityUpdater checks that the stores built by newStore follow the EntityUpdater contract.
func RunEntityUpdater(t *testing.T, newStore func(t *testing.T) UpdatingStore) {
	t.Helper()
	c := updateContract{newStore: newStore}
	t.Run("update replaces what the model describes", c.replaces)
	t.Run("update can clear everything but properties", c.clears)
	t.Run("update sets a property whatever its time", c.setsProperties)
	t.Run("update keeps history", c.keepsHistory)
	t.Run("two entities swap their places in the hierarchy", c.swaps)
	t.Run("a bad entity rejects the whole batch", c.allOrNone)
	t.Run("update stores a copy", c.copies)
}

type updateContract struct {
	newStore func(t *testing.T) UpdatingStore
}

// newHouse returns a store with two floors and a room on the first one.
func (c updateContract) newHouse(t *testing.T) (s UpdatingStore, room core.Entity, otherFloor core.EntityID) {
	t.Helper()
	s = c.newStore(t)
	floor := mustParseID(t, "urn:ngsi-ld:Floor:K1")
	otherFloor = mustParseID(t, "urn:ngsi-ld:Floor:K2")
	room = roomEntity(t, "K2.05")
	room.Relationships = map[string]core.EntityID{core.IsPartOf: floor, "servedBy": mustParseID(t, "urn:ngsi-ld:Device:1")}
	room.Place = core.Place{Kind: core.PlaceLocal, Local: core.Local{X: 1}}
	room.Anchor = core.Anchor{Origin: core.GPS{Lat: 50, Lon: 4}, FloorHeight: 3}
	for _, e := range []core.Entity{{ID: floor}, {ID: otherFloor}, room} {
		if err := s.Create(t.Context(), e); err != nil {
			t.Fatalf("Create(%s) error = %v", e.ID, err)
		}
	}
	return s, room, otherFloor
}

func mustUpdate(t *testing.T, s store.EntityUpdater, entities ...core.Entity) {
	t.Helper()
	if err := s.Update(t.Context(), entities); err != nil {
		t.Fatalf("Update() error = %v", err)
	}
}

func assertEntity(t *testing.T, got, want core.Entity) {
	t.Helper()
	assertProperties(t, got, want.Properties)
	assertRelationships(t, got, want.Relationships)
	assertPlace(t, got, want.Place, want.Anchor)
}

func (c updateContract) replaces(t *testing.T) {
	s, room, otherFloor := c.newHouse(t)
	moved := core.Entity{
		ID:            room.ID,
		Relationships: map[string]core.EntityID{core.IsPartOf: otherFloor, "near": mustParseID(t, "urn:ngsi-ld:Room:unknown")},
		Place:         core.Place{Kind: core.PlaceModelNode, Node: core.ModelNode{Asset: "k.glb", Node: "K2.05"}},
		Anchor:        core.Anchor{Origin: core.GPS{Lat: 51, Lon: 5}, Rotation: 10, FloorHeight: 4},
	}
	mustUpdate(t, s, moved)
	moved.Properties = room.Properties
	assertEntity(t, mustGet(t, s, room.ID), moved)
	mustApply(t, s, core.Change{EntityID: room.ID, Name: "servedBy", Property: property(1, "", t0)})
}

func (c updateContract) clears(t *testing.T) {
	s, room, _ := c.newHouse(t)
	mustUpdate(t, s)
	assertEntity(t, mustGet(t, s, room.ID), room)
	mustUpdate(t, s, core.Entity{ID: room.ID})
	assertEntity(t, mustGet(t, s, room.ID), core.Entity{ID: room.ID, Properties: room.Properties})
}

func (c updateContract) setsProperties(t *testing.T) {
	s, room, _ := c.newHouse(t)
	want := maps.Clone(room.Properties)
	for _, at := range []time.Time{t0.Add(-time.Hour), t0.Add(-time.Hour), t0.Add(time.Hour)} {
		edited := room
		edited.Properties = map[string]core.Property{
			"co2":  {Value: core.TextValue("set at " + at.String()), Unit: "note", ObservedAt: at},
			"name": {Value: core.TextValue("Lab"), ObservedAt: at},
		}
		mustUpdate(t, s, edited)
		maps.Copy(want, edited.Properties)
		assertProperties(t, mustGet(t, s, room.ID), want)
	}
	newer := property(700, "ppm", t0.Add(2*time.Hour))
	mustApply(t, s,
		core.Change{EntityID: room.ID, Name: "co2", Property: property(600, "ppm", t0)},
		core.Change{EntityID: room.ID, Name: "name", Property: core.Property{Value: core.TextValue("late"), ObservedAt: t0}},
		core.Change{EntityID: room.ID, Name: "co2", Property: newer},
	)
	want["co2"] = newer
	assertProperties(t, mustGet(t, s, room.ID), want)
}

func (c updateContract) keepsHistory(t *testing.T) {
	s, room, otherFloor := c.newHouse(t)
	reading := core.Change{EntityID: room.ID, Name: "co2", Property: property(500, "ppm", t0.Add(time.Minute))}
	if err := s.Append(t.Context(), []core.Change{reading}); err != nil {
		t.Fatal(err)
	}
	mustUpdate(t, s, core.Entity{
		ID: room.ID, Relationships: map[string]core.EntityID{core.IsPartOf: otherFloor},
		Properties: map[string]core.Property{"co2": property(1, "ppm", t0.Add(2*time.Minute))},
	})
	points, err := s.Range(t.Context(), room.ID, "co2", t0, t0.Add(time.Hour), 10)
	if err != nil || len(points) != 1 || points[0].Value != reading.Property.Value {
		t.Errorf("Range() after an update = %v, %v, want only the reading", points, err)
	}
	if buckets, err := s.Hourly(t.Context(), room.ID, "co2", t0, t0.Add(time.Hour)); err != nil || len(buckets) != 1 {
		t.Errorf("Hourly() after an update = %v, %v, want one hour", buckets, err)
	}
}

func (c updateContract) swaps(t *testing.T) {
	s, room, _ := c.newHouse(t)
	floor := core.Entity{ID: room.Relationships[core.IsPartOf], Relationships: map[string]core.EntityID{core.IsPartOf: room.ID}}
	room.Relationships = nil
	mustUpdate(t, s, floor, room)
	assertRelationships(t, mustGet(t, s, floor.ID), floor.Relationships)
	assertRelationships(t, mustGet(t, s, room.ID), nil)
}

func (c updateContract) allOrNone(t *testing.T) {
	s, room, otherFloor := c.newHouse(t)
	missing := mustParseID(t, "urn:ngsi-ld:Floor:missing")
	partOf := func(id core.EntityID) map[string]core.EntityID { return map[string]core.EntityID{core.IsPartOf: id} }
	gps := core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: 50, Lon: 4}}
	mustApply(t, s, core.Change{EntityID: otherFloor, Name: core.Location, Property: property(1, "", t0)})
	tests := []struct {
		name string
		bad  core.Entity
		want error
	}{
		{"unknown entity", core.Entity{ID: missing}, store.ErrNotFound},
		{"unknown parent", core.Entity{ID: otherFloor, Relationships: partOf(missing)}, store.ErrNotFound},
		{"part of itself", core.Entity{ID: otherFloor, Relationships: partOf(otherFloor)}, core.ErrInvalidRelationship},
		{"invalid place", core.Entity{ID: otherFloor, Place: core.Place{Kind: 9}}, core.ErrInvalidPlace},
		{"relationship named like a stored property", core.Entity{ID: otherFloor, Relationships: map[string]core.EntityID{core.Location: room.ID}}, core.ErrNameClash},
		{"GPS place over a stored location", core.Entity{ID: otherFloor, Place: gps}, core.ErrNameClash},
		{"invalid property", core.Entity{ID: otherFloor, Properties: map[string]core.Property{"name": {}}}, core.ErrInvalidChange},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			good := core.Entity{ID: room.ID, Relationships: partOf(otherFloor), Properties: map[string]core.Property{"co2": property(1, "", t0)}}
			if err := s.Update(t.Context(), []core.Entity{good, tt.bad}); !errors.Is(err, tt.want) {
				t.Errorf("Update() error = %v, want %v", err, tt.want)
			}
			assertEntity(t, mustGet(t, s, room.ID), room)
			assertRelationships(t, mustGet(t, s, otherFloor), nil)
		})
	}
}

func (c updateContract) copies(t *testing.T) {
	s, room, otherFloor := c.newHouse(t)
	edited := core.Entity{
		ID: room.ID, Relationships: map[string]core.EntityID{core.IsPartOf: otherFloor},
		Properties: map[string]core.Property{"co2": property(1, "", t0)},
	}
	mustUpdate(t, s, edited)
	want := mustGet(t, s, room.ID)
	edited.Relationships[core.IsPartOf] = room.ID
	edited.Properties["co2"] = property(2, "", t0)
	assertEntity(t, mustGet(t, s, room.ID), want)
}
