// Package storetest is the contract suite every store adapter must pass.
package storetest

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

var t0 = time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

type contract struct {
	newStore func(t *testing.T) store.EntityStore
}

// RunEntityStore checks that the stores built by newStore follow the EntityStore contract.
func RunEntityStore(t *testing.T, newStore func(t *testing.T) store.EntityStore) {
	t.Helper()
	c := contract{newStore: newStore}
	t.Run("get missing entity", c.getMissing)
	t.Run("create then get", c.createThenGet)
	t.Run("create existing entity", c.createExisting)
	t.Run("create rejects an entity with an invalid property", c.createInvalid)
	t.Run("create rejects an entity without an ID", c.createWithoutID)
	t.Run("apply one change", c.applyOne)
	t.Run("apply adds new property", c.applyNewProperty)
	t.Run("apply batch in order", c.applyBatch)
	t.Run("batch with two values for one time keeps the first", c.applyOneTimeTwice)
	t.Run("same change applied twice", c.applyTwice)
	t.Run("entities are kept apart", c.entitiesKeptApart)
	t.Run("apply on missing entity", c.applyMissing)
	t.Run("invalid change rejects the whole batch", c.invalidBatch)
	t.Run("missing entity rejects the whole batch", c.missingBatch)
	t.Run("apply rejects values a store cannot keep", c.applyUnstorable)
	t.Run("reserved property names are rejected", c.reservedNames)
	t.Run("create stores a copy", c.createCopies)
	t.Run("get returns a copy", c.getCopies)
	t.Run("concurrent calls", c.concurrentCalls)
	t.Run("text and boolean values", c.textAndBoolValues)
	t.Run("property changes kind", c.propertyChangesKind)
	t.Run("create then get relationships", c.relationships)
	t.Run("apply leaves relationships untouched", c.applyKeepsRelationships)
	t.Run("isPartOf target must exist", c.partOfTargetMissing)
	t.Run("invalid relationship is rejected", c.invalidRelationship)
	t.Run("property cannot take a relationship name", c.propertyNamedLikeRelationship)
	t.Run("create then get places", c.places)
	t.Run("apply leaves the place untouched", c.applyKeepsPlace)
	t.Run("invalid place is rejected", c.invalidPlace)
	t.Run("location is taken by a GPS place", c.locationTakenByGPS)
	t.Run("names and units a store cannot keep", c.uncleanNames)
	t.Run("observation times keep their nanoseconds", c.nanoseconds)
	t.Run("text with control characters", c.controlText)
	t.Run("concurrent batches in opposite order", c.oppositeBatches)
}

func (c contract) nanoseconds(t *testing.T) {
	s, room := c.newRoom(t)
	next := property(500, "ppm", t0.Add(time.Nanosecond))
	mustApply(t, s, core.Change{EntityID: room.ID, Name: "co2", Property: next})
	want := maps.Clone(room.Properties)
	want["co2"] = next
	assertProperties(t, mustGet(t, s, room.ID), want)
}

func (c contract) controlText(t *testing.T) {
	s, room := c.newRoom(t)
	text := core.Property{Value: core.TextValue("a\x00b\n"), ObservedAt: t0}
	mustApply(t, s, core.Change{EntityID: room.ID, Name: "note", Property: text})
	want := maps.Clone(room.Properties)
	want["note"] = text
	assertProperties(t, mustGet(t, s, room.ID), want)
}

func (c contract) oppositeBatches(t *testing.T) {
	const rounds = 25
	s, room := c.newRoom(t)
	var wg sync.WaitGroup
	for _, names := range [][]string{{"co2", "temperature"}, {"temperature", "co2"}, {"co2", "temperature"}, {"temperature", "co2"}} {
		wg.Go(func() {
			for i := range rounds {
				at := t0.Add(time.Duration(i+1) * time.Second)
				changes := make([]core.Change, 0, len(names))
				for _, name := range names {
					changes = append(changes, core.Change{EntityID: room.ID, Name: name, Property: property(float64(i), "ppm", at)})
				}
				if err := s.Apply(t.Context(), changes); err != nil {
					t.Errorf("Apply() error = %v", err)
				}
			}
		})
	}
	wg.Wait()
	last := property(rounds-1, "ppm", t0.Add(rounds*time.Second))
	assertProperties(t, mustGet(t, s, room.ID), map[string]core.Property{"co2": last, "temperature": last})
}

func (c contract) uncleanNames(t *testing.T) {
	tests := []struct {
		name     string
		property string
		unit     string
		wantErr  error
	}{
		{name: "name with a control character", property: "co2\n", wantErr: core.ErrInvalidName},
		{name: "name not UTF-8", property: "co2\xff", wantErr: core.ErrInvalidName},
		{name: "name too long", property: strings.Repeat("p", core.MaxNameLen+1), wantErr: core.ErrInvalidName},
		{name: "unit with a NUL", property: "co2", unit: "pp\x00m", wantErr: core.ErrInvalidUnit},
		{name: "unit too long", property: "co2", unit: strings.Repeat("u", core.MaxNameLen+1), wantErr: core.ErrInvalidUnit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, room := c.newRoom(t)
			change := core.Change{EntityID: room.ID, Name: tt.property, Property: property(1, tt.unit, t0.Add(time.Minute))}
			if err := s.Apply(t.Context(), []core.Change{change}); !errors.Is(err, tt.wantErr) {
				t.Errorf("Apply() error = %v, want %v", err, tt.wantErr)
			}
			assertProperties(t, mustGet(t, s, room.ID), room.Properties)

			other := roomEntity(t, "K2.06")
			other.Properties[tt.property] = property(1, tt.unit, t0)
			if err := s.Create(t.Context(), other); !errors.Is(err, tt.wantErr) {
				t.Errorf("Create() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func (c contract) locationTakenByGPS(t *testing.T) {
	s := c.newStore(t)
	room := roomEntity(t, "K2.05")
	room.Place = core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: 50.8, Lon: 4.4}}
	if err := s.Create(t.Context(), room); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	change := core.Change{EntityID: room.ID, Name: core.Location, Property: property(1, "", t0.Add(time.Minute))}
	if err := s.Apply(t.Context(), []core.Change{change}); !errors.Is(err, core.ErrNameClash) {
		t.Errorf("Apply() error = %v, want ErrNameClash", err)
	}
	assertProperties(t, mustGet(t, s, room.ID), room.Properties)

	other := roomEntity(t, "K2.06")
	other.Place = room.Place
	other.Properties[core.Location] = property(1, "", t0)
	if err := s.Create(t.Context(), other); !errors.Is(err, core.ErrNameClash) {
		t.Errorf("Create() with a location property error = %v, want ErrNameClash", err)
	}

	linked := core.Entity{
		ID:            mustParseID(t, "urn:ngsi-ld:Room:K2.07"),
		Place:         room.Place,
		Relationships: map[string]core.EntityID{core.Location: room.ID},
	}
	if err := s.Create(t.Context(), linked); !errors.Is(err, core.ErrNameClash) {
		t.Errorf("Create() with a location relationship error = %v, want ErrNameClash", err)
	}
	for _, id := range []core.EntityID{other.ID, linked.ID} {
		if _, err := s.Get(t.Context(), id); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Get(%s) error = %v, want ErrNotFound", id, err)
		}
	}
}

func (c contract) places(t *testing.T) {
	anchor := core.Anchor{Origin: core.GPS{Lat: 50.8130123456789, Lon: 4.3820987654321, Alt: 81.25}, Rotation: 12.5, FloorHeight: 3.4}
	tests := []struct {
		name   string
		place  core.Place
		anchor core.Anchor
	}{
		{name: "GPS", place: core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: -33.8688, Lon: 151.2093, Alt: 0.1}}},
		{name: "local", place: core.Place{Kind: core.PlaceLocal, Local: core.Local{X: 1.25, Y: -7.5, Z: 0.9, Floor: -1}}},
		{name: "model node", place: core.Place{Kind: core.PlaceModelNode, Node: core.ModelNode{Asset: "building-k.glb", Node: "K2.05"}}},
		{name: "anchor only", anchor: anchor},
		{name: "GPS and anchor", place: core.Place{Kind: core.PlaceGPS, GPS: anchor.Origin}, anchor: anchor},
		{name: "none"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := c.newStore(t)
			room := roomEntity(t, "K2.05")
			room.Place, room.Anchor = tt.place, tt.anchor
			if err := s.Create(t.Context(), room); err != nil {
				t.Fatalf("Create() error = %v", err)
			}
			assertPlace(t, mustGet(t, s, room.ID), tt.place, tt.anchor)
		})
	}
}

func (c contract) applyKeepsPlace(t *testing.T) {
	s := c.newStore(t)
	room := roomEntity(t, "K2.05")
	room.Place = core.Place{Kind: core.PlaceLocal, Local: core.Local{X: 2, Y: 3}}
	room.Anchor = core.Anchor{Origin: core.GPS{Lat: 50, Lon: 4}, FloorHeight: 3}
	if err := s.Create(t.Context(), room); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	mustApply(t, s, core.Change{EntityID: room.ID, Name: "co2", Property: property(500, "ppm", t0.Add(time.Minute))})
	assertPlace(t, mustGet(t, s, room.ID), room.Place, room.Anchor)
}

func (c contract) invalidPlace(t *testing.T) {
	tests := []struct {
		name   string
		place  core.Place
		anchor core.Anchor
	}{
		{name: "latitude out of range", place: core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: 91}}},
		{name: "NaN local", place: core.Place{Kind: core.PlaceLocal, Local: core.Local{X: math.NaN()}}},
		{name: "empty node", place: core.Place{Kind: core.PlaceModelNode, Node: core.ModelNode{Asset: "k.glb"}}},
		{name: "anchor without floor height", anchor: core.Anchor{Origin: core.GPS{Lat: 50, Lon: 4}}},
		{name: "unknown kind", place: core.Place{Kind: 9}},
		{name: "fields of another kind", place: core.Place{Kind: core.PlaceGPS, Local: core.Local{X: 1}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := c.newStore(t)
			room := roomEntity(t, "K2.05")
			room.Place, room.Anchor = tt.place, tt.anchor
			if err := s.Create(t.Context(), room); !errors.Is(err, core.ErrInvalidPlace) {
				t.Errorf("Create() error = %v, want ErrInvalidPlace", err)
			}
			if _, err := s.Get(t.Context(), room.ID); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("Get() error = %v, want ErrNotFound", err)
			}
		})
	}
}

func assertPlace(t *testing.T, got core.Entity, place core.Place, anchor core.Anchor) {
	t.Helper()
	if got.Place != place || got.Anchor != anchor {
		t.Errorf("Place, Anchor = %+v, %+v, want %+v, %+v", got.Place, got.Anchor, place, anchor)
	}
}

func (c contract) relationships(t *testing.T) {
	s, floor := c.newFloor(t)
	room := roomEntity(t, "K2.05")
	room.Relationships = map[string]core.EntityID{
		core.IsPartOf: floor.ID,
		"servedBy":    mustParseID(t, "urn:ngsi-ld:Device:not-stored-yet"),
	}
	if err := s.Create(t.Context(), room); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	want := maps.Clone(room.Relationships)
	room.Relationships["servedBy"] = floor.ID
	assertRelationships(t, mustGet(t, s, room.ID), want)

	got := mustGet(t, s, room.ID)
	got.Relationships["servedBy"] = floor.ID
	assertRelationships(t, mustGet(t, s, room.ID), want)
	assertRelationships(t, mustGet(t, s, floor.ID), nil)
}

func (c contract) applyKeepsRelationships(t *testing.T) {
	s, floor := c.newFloor(t)
	room := roomEntity(t, "K2.05")
	room.Relationships = map[string]core.EntityID{core.IsPartOf: floor.ID}
	if err := s.Create(t.Context(), room); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	mustApply(t, s, core.Change{EntityID: room.ID, Name: "co2", Property: property(500, "ppm", t0.Add(time.Minute))})
	assertRelationships(t, mustGet(t, s, room.ID), room.Relationships)
}

func (c contract) partOfTargetMissing(t *testing.T) {
	s := c.newStore(t)
	room := roomEntity(t, "K2.05")
	room.Relationships = map[string]core.EntityID{core.IsPartOf: mustParseID(t, "urn:ngsi-ld:Floor:missing")}
	if err := s.Create(t.Context(), room); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Create() error = %v, want ErrNotFound", err)
	}
	if _, err := s.Get(t.Context(), room.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Get() error = %v, want ErrNotFound", err)
	}
}

func (c contract) invalidRelationship(t *testing.T) {
	room := roomEntity(t, "K2.05")
	tests := []struct {
		name          string
		relationships map[string]core.EntityID
		wantErr       error
	}{
		{name: "points to itself", relationships: map[string]core.EntityID{core.IsPartOf: room.ID}, wantErr: core.ErrInvalidRelationship},
		{name: "no target", relationships: map[string]core.EntityID{core.IsPartOf: {}}, wantErr: core.ErrInvalidRelationship},
		{name: "name of a property", relationships: map[string]core.EntityID{"co2": mustParseID(t, "urn:ngsi-ld:Device:x")}, wantErr: core.ErrNameClash},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := c.newStore(t)
			room.Relationships = tt.relationships
			if err := s.Create(t.Context(), room); !errors.Is(err, tt.wantErr) {
				t.Errorf("Create() error = %v, want %v", err, tt.wantErr)
			}
			if _, err := s.Get(t.Context(), room.ID); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("Get() error = %v, want ErrNotFound", err)
			}
		})
	}
}

func (c contract) propertyNamedLikeRelationship(t *testing.T) {
	s, floor := c.newFloor(t)
	room := roomEntity(t, "K2.05")
	room.Relationships = map[string]core.EntityID{core.IsPartOf: floor.ID}
	if err := s.Create(t.Context(), room); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	change := core.Change{EntityID: room.ID, Name: core.IsPartOf, Property: property(1, "", t0.Add(time.Minute))}
	if err := s.Apply(t.Context(), []core.Change{change}); !errors.Is(err, core.ErrNameClash) {
		t.Errorf("Apply() error = %v, want ErrNameClash", err)
	}
	got := mustGet(t, s, room.ID)
	assertProperties(t, got, room.Properties)
	assertRelationships(t, got, room.Relationships)
}

func (c contract) newFloor(t *testing.T) (store.EntityStore, core.Entity) {
	t.Helper()
	s := c.newStore(t)
	floor := core.Entity{ID: mustParseID(t, "urn:ngsi-ld:Floor:K2")}
	if err := s.Create(t.Context(), floor); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	return s, floor
}

func assertRelationships(t *testing.T, got core.Entity, want map[string]core.EntityID) {
	t.Helper()
	if !maps.Equal(got.Relationships, want) {
		t.Errorf("Relationships = %v, want %v", got.Relationships, want)
	}
}

func (c contract) textAndBoolValues(t *testing.T) {
	s := c.newStore(t)
	room := roomEntity(t, "K2.05")
	room.Properties["name"] = core.Property{Value: core.TextValue("Lab K2.05"), ObservedAt: t0}
	room.Properties["occupied"] = core.Property{Value: core.BoolValue(false), ObservedAt: t0}
	room.Properties["note"] = core.Property{Value: core.TextValue(""), ObservedAt: t0}
	if err := s.Create(t.Context(), room); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	assertProperties(t, mustGet(t, s, room.ID), room.Properties)

	occupied := core.Property{Value: core.BoolValue(true), ObservedAt: t0.Add(time.Minute)}
	status := core.Property{Value: core.TextValue("ok"), ObservedAt: t0.Add(time.Minute)}
	mustApply(t, s,
		core.Change{EntityID: room.ID, Name: "occupied", Property: occupied},
		core.Change{EntityID: room.ID, Name: "status", Property: status},
	)
	want := maps.Clone(room.Properties)
	want["occupied"] = occupied
	want["status"] = status
	assertProperties(t, mustGet(t, s, room.ID), want)
}

func (c contract) propertyChangesKind(t *testing.T) {
	s, room := c.newRoom(t)
	want := maps.Clone(room.Properties)
	for i, v := range []core.Value{core.TextValue("high"), core.BoolValue(true), core.NumberValue(450)} {
		p := core.Property{Value: v, ObservedAt: t0.Add(time.Duration(i+1) * time.Minute)}
		mustApply(t, s, core.Change{EntityID: room.ID, Name: "state", Property: p})
		want["state"] = p
		assertProperties(t, mustGet(t, s, room.ID), want)
	}
	late := core.Property{Value: core.TextValue("late"), ObservedAt: t0}
	mustApply(t, s, core.Change{EntityID: room.ID, Name: "state", Property: late})
	assertProperties(t, mustGet(t, s, room.ID), want)
}

func (c contract) getMissing(t *testing.T) {
	s := c.newStore(t)
	_, err := s.Get(t.Context(), mustParseID(t, "urn:ngsi-ld:Room:missing"))
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Get() error = %v, want ErrNotFound", err)
	}
}

func (c contract) createThenGet(t *testing.T) {
	s, room := c.newRoom(t)
	got := mustGet(t, s, room.ID)
	if got.ID != room.ID {
		t.Errorf("ID = %v, want %v", got.ID, room.ID)
	}
	assertProperties(t, got, room.Properties)
}

func (c contract) createExisting(t *testing.T) {
	s, room := c.newRoom(t)
	err := s.Create(t.Context(), room)
	if !errors.Is(err, store.ErrAlreadyExists) {
		t.Errorf("Create() error = %v, want ErrAlreadyExists", err)
	}
}

func (c contract) createWithoutID(t *testing.T) {
	s := c.newStore(t)
	if err := s.Create(t.Context(), core.Entity{}); !errors.Is(err, core.ErrInvalidEntityID) {
		t.Errorf("Create() error = %v, want ErrInvalidEntityID", err)
	}
	if _, err := s.Get(t.Context(), core.EntityID{}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Get() error = %v, want ErrNotFound", err)
	}
}

func (c contract) createInvalid(t *testing.T) {
	tests := []struct {
		name     string
		property core.Property
	}{
		{name: "NaN", property: property(math.NaN(), "ppm", t0)},
		{name: "infinity", property: property(math.Inf(1), "ppm", t0)},
		{name: "out-of-range time", property: property(400, "ppm", time.Date(2300, 1, 1, 0, 0, 0, 0, time.UTC))},
		{name: "empty value", property: core.Property{Unit: "ppm", ObservedAt: t0}},
		{name: "text that is not UTF-8", property: core.Property{Value: core.TextValue("\xff"), ObservedAt: t0}},
		{name: "text over the length limit", property: core.Property{Value: core.TextValue(strings.Repeat("a", core.MaxTextLen+1)), ObservedAt: t0}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := c.newStore(t)
			room := roomEntity(t, "K2.05")
			room.Properties["co2"] = tt.property
			err := s.Create(t.Context(), room)
			if !errors.Is(err, core.ErrInvalidChange) {
				t.Errorf("Create() error = %v, want ErrInvalidChange", err)
			}
			_, err = s.Get(t.Context(), room.ID)
			if !errors.Is(err, store.ErrNotFound) {
				t.Errorf("Get() error = %v, want ErrNotFound", err)
			}
		})
	}
}

func (c contract) applyOne(t *testing.T) {
	stored := property(400, "ppm", t0)
	newer := property(500, "ppb", t0.Add(time.Minute))
	tests := []struct {
		name    string
		change  core.Property
		wantCO2 core.Property
	}{
		{name: "newer replaces", change: newer, wantCO2: newer},
		{name: "older ignored", change: property(500, "ppb", t0.Add(-time.Minute)), wantCO2: stored},
		{name: "same time ignored", change: property(500, "ppb", t0), wantCO2: stored},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, room := c.newRoom(t)
			mustApply(t, s, core.Change{EntityID: room.ID, Name: "co2", Property: tt.change})
			want := maps.Clone(room.Properties)
			want["co2"] = tt.wantCO2
			assertProperties(t, mustGet(t, s, room.ID), want)
		})
	}
}

func (c contract) applyNewProperty(t *testing.T) {
	s, room := c.newRoom(t)
	humidity := property(40, "percent", t0)
	mustApply(t, s, core.Change{EntityID: room.ID, Name: "humidity", Property: humidity})
	want := maps.Clone(room.Properties)
	want["humidity"] = humidity
	assertProperties(t, mustGet(t, s, room.ID), want)
}

func (c contract) applyBatch(t *testing.T) {
	s, room := c.newRoom(t)
	co2 := property(500, "ppm", t0.Add(time.Minute))
	temperature := property(22, "celsius", t0.Add(time.Minute))
	mustApply(t, s,
		core.Change{EntityID: room.ID, Name: "co2", Property: co2},
		core.Change{EntityID: room.ID, Name: "temperature", Property: temperature},
		core.Change{EntityID: room.ID, Name: "co2", Property: property(450, "ppm", t0.Add(30*time.Second))},
	)
	want := map[string]core.Property{"co2": co2, "temperature": temperature}
	assertProperties(t, mustGet(t, s, room.ID), want)
}

func (c contract) entitiesKeptApart(t *testing.T) {
	s, room := c.newRoom(t)
	other := roomEntity(t, "K2.06")
	if err := s.Create(t.Context(), other); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	mustApply(t, s, core.Change{EntityID: room.ID, Name: "co2", Property: property(500, "ppm", t0.Add(time.Minute))})
	assertProperties(t, mustGet(t, s, other.ID), other.Properties)
	_, err := s.Get(t.Context(), mustParseID(t, "urn:ngsi-ld:Room:missing"))
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Get() error = %v, want ErrNotFound", err)
	}
}

func (c contract) applyMissing(t *testing.T) {
	s := c.newStore(t)
	id := mustParseID(t, "urn:ngsi-ld:Room:missing")
	change := core.Change{EntityID: id, Name: "co2", Property: property(400, "ppm", t0)}
	err := s.Apply(t.Context(), []core.Change{change})
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Apply() error = %v, want ErrNotFound", err)
	}
}

func (c contract) applyOneTimeTwice(t *testing.T) {
	s, room := c.newRoom(t)
	later := t0.Add(time.Minute)
	humidity := core.Property{Value: core.TextValue("dry"), ObservedAt: later}
	mustApply(t, s,
		core.Change{EntityID: room.ID, Name: "co2", Property: property(450, "ppb", t0.Add(time.Second))},
		core.Change{EntityID: room.ID, Name: "co2", Property: property(500, "ppm", later)},
		core.Change{EntityID: room.ID, Name: "humidity", Property: humidity},
		core.Change{EntityID: room.ID, Name: "co2", Property: property(600, "percent", later)},
		core.Change{EntityID: room.ID, Name: "humidity", Property: property(40, "percent", later)},
		core.Change{EntityID: room.ID, Name: "temperature", Property: property(99, "kelvin", t0)},
	)
	want := maps.Clone(room.Properties)
	want["co2"] = property(500, "ppm", later)
	want["humidity"] = humidity
	assertProperties(t, mustGet(t, s, room.ID), want)
}

func (c contract) applyTwice(t *testing.T) {
	s, room := c.newRoom(t)
	change := core.Change{EntityID: room.ID, Name: "co2", Property: property(500, "ppm", t0.Add(time.Minute))}
	mustApply(t, s, change)
	mustApply(t, s, change, change)
	want := maps.Clone(room.Properties)
	want["co2"] = change.Property
	assertProperties(t, mustGet(t, s, room.ID), want)
}

func (c contract) invalidBatch(t *testing.T) {
	s, room := c.newRoom(t)
	valid := core.Change{EntityID: room.ID, Name: "co2", Property: property(500, "ppm", t0.Add(time.Minute))}
	invalid := core.Change{EntityID: room.ID, Name: "", Property: property(1, "ppm", t0.Add(time.Minute))}
	err := s.Apply(t.Context(), []core.Change{valid, invalid})
	if !errors.Is(err, core.ErrInvalidChange) {
		t.Errorf("Apply() error = %v, want ErrInvalidChange", err)
	}
	assertProperties(t, mustGet(t, s, room.ID), room.Properties)
}

func (c contract) missingBatch(t *testing.T) {
	s, room := c.newRoom(t)
	newer := property(500, "ppm", t0.Add(time.Minute))
	valid := core.Change{EntityID: room.ID, Name: "co2", Property: newer}
	missing := core.Change{EntityID: mustParseID(t, "urn:ngsi-ld:Room:missing"), Name: "co2", Property: newer}
	err := s.Apply(t.Context(), []core.Change{valid, missing})
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Apply() error = %v, want ErrNotFound", err)
	}
	assertProperties(t, mustGet(t, s, room.ID), room.Properties)
}

func (c contract) applyUnstorable(t *testing.T) {
	tests := []struct {
		name     string
		property core.Property
	}{
		{name: "NaN", property: property(math.NaN(), "ppm", t0.Add(time.Minute))},
		{name: "positive infinity", property: property(math.Inf(1), "ppm", t0.Add(time.Minute))},
		{name: "negative infinity", property: property(math.Inf(-1), "ppm", t0.Add(time.Minute))},
		{name: "before 1678", property: property(500, "ppm", time.Date(1600, 1, 1, 0, 0, 0, 0, time.UTC))},
		{name: "after 2262", property: property(500, "ppm", time.Date(2300, 1, 1, 0, 0, 0, 0, time.UTC))},
		{name: "text that is not UTF-8", property: core.Property{Value: core.TextValue("a\xffb"), ObservedAt: t0.Add(time.Minute)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, room := c.newRoom(t)
			err := s.Apply(t.Context(), []core.Change{{EntityID: room.ID, Name: "co2", Property: tt.property}})
			if !errors.Is(err, core.ErrInvalidChange) {
				t.Errorf("Apply() error = %v, want ErrInvalidChange", err)
			}
			assertProperties(t, mustGet(t, s, room.ID), room.Properties)
		})
	}
}

func (c contract) reservedNames(t *testing.T) {
	for _, name := range []string{"id", "type", "@context"} {
		t.Run(name, func(t *testing.T) {
			s, room := c.newRoom(t)
			change := core.Change{EntityID: room.ID, Name: name, Property: property(500, "ppm", t0.Add(time.Minute))}
			if err := s.Apply(t.Context(), []core.Change{change}); !errors.Is(err, core.ErrReservedName) {
				t.Errorf("Apply() error = %v, want ErrReservedName", err)
			}
			assertProperties(t, mustGet(t, s, room.ID), room.Properties)

			other := roomEntity(t, "K2.06")
			other.Properties[name] = property(1, "ppm", t0)
			if err := s.Create(t.Context(), other); !errors.Is(err, core.ErrReservedName) {
				t.Errorf("Create() error = %v, want ErrReservedName", err)
			}
			if _, err := s.Get(t.Context(), other.ID); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("Get() error = %v, want ErrNotFound", err)
			}
		})
	}
}

func (c contract) createCopies(t *testing.T) {
	s, room := c.newRoom(t)
	want := maps.Clone(room.Properties)
	room.Properties["co2"] = property(999, "ppm", t0.Add(time.Hour))
	delete(room.Properties, "temperature")
	assertProperties(t, mustGet(t, s, room.ID), want)
}

func (c contract) getCopies(t *testing.T) {
	s, room := c.newRoom(t)
	got := mustGet(t, s, room.ID)
	got.Properties["co2"] = property(999, "ppm", t0.Add(time.Hour))
	delete(got.Properties, "temperature")
	assertProperties(t, mustGet(t, s, room.ID), room.Properties)
}

func (c contract) concurrentCalls(t *testing.T) {
	const workers = 8
	s, room := c.newRoom(t)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			other := roomEntity(t, fmt.Sprintf("worker-%d", i))
			if err := s.Create(t.Context(), other); err != nil {
				t.Errorf("Create(%v) error = %v", other.ID, err)
			}
			change := core.Change{EntityID: room.ID, Name: "co2", Property: property(float64(500+i), "ppm", t0.Add(time.Duration(i+1)*time.Minute))}
			if err := s.Apply(t.Context(), []core.Change{change}); err != nil {
				t.Errorf("Apply() error = %v", err)
			}
			if _, err := s.Get(t.Context(), room.ID); err != nil {
				t.Errorf("Get() error = %v", err)
			}
		})
	}
	wg.Wait()

	want := maps.Clone(room.Properties)
	want["co2"] = property(500+workers-1, "ppm", t0.Add(workers*time.Minute))
	assertProperties(t, mustGet(t, s, room.ID), want)
	for i := range workers {
		mustGet(t, s, mustParseID(t, fmt.Sprintf("urn:ngsi-ld:Room:worker-%d", i)))
	}
}

func (c contract) newRoom(t *testing.T) (store.EntityStore, core.Entity) {
	t.Helper()
	s := c.newStore(t)
	room := roomEntity(t, "K2.05")
	if err := s.Create(t.Context(), room); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	return s, room
}

func roomEntity(t *testing.T, local string) core.Entity {
	t.Helper()
	return core.Entity{
		ID: mustParseID(t, "urn:ngsi-ld:Room:"+local),
		Properties: map[string]core.Property{
			"co2":         property(400, "ppm", t0),
			"temperature": property(21.5, "celsius", t0),
		},
	}
}

func property(value float64, unit string, at time.Time) core.Property {
	return core.Property{Value: core.NumberValue(value), Unit: unit, ObservedAt: at}
}

func sameProperty(a, b core.Property) bool {
	return a.Value == b.Value && a.Unit == b.Unit && a.ObservedAt.Equal(b.ObservedAt)
}

func mustParseID(t *testing.T, s string) core.EntityID {
	t.Helper()
	id, err := core.ParseEntityID(s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func mustGet(t *testing.T, s store.EntityStore, id core.EntityID) core.Entity {
	t.Helper()
	e, err := s.Get(t.Context(), id)
	if err != nil {
		t.Fatalf("Get(%v) error = %v", id, err)
	}
	return e
}

func mustApply(t *testing.T, s store.EntityStore, changes ...core.Change) {
	t.Helper()
	if err := s.Apply(t.Context(), changes); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
}

func assertProperties(t *testing.T, got core.Entity, want map[string]core.Property) {
	t.Helper()
	if !maps.EqualFunc(got.Properties, want, sameProperty) {
		t.Errorf("Properties = %v, want %v", got.Properties, want)
	}
}
