package gemel

import (
	"errors"
	"log/slog"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/store/sqlite"
	"github.com/CePseudoBE/gemel/store"
)

var loadedAt = time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

func modelID(t *testing.T, s string) core.EntityID {
	t.Helper()
	id, err := core.ParseEntityID("urn:ngsi-ld:" + s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func partOf(t *testing.T, parent string) map[string]core.EntityID {
	t.Helper()
	return map[string]core.EntityID{core.IsPartOf: modelID(t, parent)}
}

func named(name string, at time.Time) map[string]core.Property {
	return map[string]core.Property{"name": {Value: core.TextValue(name), ObservedAt: at}}
}

func house(t *testing.T) []core.Entity {
	t.Helper()
	return []core.Entity{
		{ID: modelID(t, "Building:k"), Anchor: core.Anchor{Origin: core.GPS{Lat: 50, Lon: 4}, FloorHeight: 3}},
		{ID: modelID(t, "Floor:1"), Relationships: partOf(t, "Building:k")},
		{ID: modelID(t, "Floor:2"), Relationships: partOf(t, "Building:k")},
		{ID: modelID(t, "Room:1"), Relationships: partOf(t, "Floor:1"), Place: core.Place{Kind: core.PlaceLocal, Local: core.Local{X: 1}}, Properties: named("Lab", loadedAt)},
	}
}

func storeWithHouse(t *testing.T) *sqlite.Store {
	t.Helper()
	s, err := sqlite.Open(t.Context(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := applyModel(t.Context(), s, house(t), slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestApplyModelUpdatesWhatChanged(t *testing.T) {
	later := loadedAt.Add(time.Hour)
	tests := []struct {
		name string
		edit func(model []core.Entity)
		want string
	}{
		{"the same file loaded later", func(m []core.Entity) { m[3].Properties = named("Lab", later) }, ""},
		{"a new name", func(m []core.Entity) { m[3].Properties = named("Office", later) }, "Room:1"},
		{"a new name with an old date", func(m []core.Entity) { m[3].Properties = named("Office", loadedAt.Add(-time.Hour)) }, "Room:1"},
		{"another floor", func(m []core.Entity) { m[3].Relationships = partOf(t, "Floor:2") }, "Room:1"},
		{"another place", func(m []core.Entity) { m[3].Place.Local.X = 2 }, "Room:1"},
		{"no place", func(m []core.Entity) { m[3].Place = core.Place{} }, "Room:1"},
		{"another anchor", func(m []core.Entity) { m[0].Anchor.FloorHeight = 4 }, "Building:k"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := storeWithHouse(t)
			model := house(t)
			tt.edit(model)
			var logs strings.Builder
			if err := applyModel(t.Context(), s, model, slog.New(slog.NewTextHandler(&logs, nil))); err != nil {
				t.Fatal(err)
			}
			if lines := strings.Count(logs.String(), "updated from the model"); (lines == 1) != (tt.want != "") || !strings.Contains(logs.String(), tt.want) {
				t.Errorf("logs = %q, want one update of %q (none if empty)", logs.String(), tt.want)
			}
			for _, want := range model {
				got, err := s.Get(t.Context(), want.ID)
				if err != nil {
					t.Fatal(err)
				}
				if got.Place != want.Place || got.Anchor != want.Anchor || !maps.Equal(got.Relationships, want.Relationships) ||
					got.Properties["name"].Value != want.Properties["name"].Value {
					t.Errorf("stored %+v, want %+v", got, want)
				}
			}
		})
	}
}

func TestApplyModelKeepsReadings(t *testing.T) {
	s := storeWithHouse(t)
	room := modelID(t, "Room:1")
	read := []core.Change{{EntityID: room, Name: "co2", Property: core.Property{Value: core.NumberValue(900), ObservedAt: loadedAt}}}
	if err := errors.Join(s.Append(t.Context(), read), s.Apply(t.Context(), read)); err != nil {
		t.Fatal(err)
	}
	model := house(t)
	model[3].Relationships = partOf(t, "Floor:2")
	model[3].Properties["co2"] = core.Property{Value: core.NumberValue(400), ObservedAt: loadedAt.Add(time.Hour)}
	if err := applyModel(t.Context(), s, model, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(t.Context(), room)
	if err != nil || got.Properties["co2"] != read[0].Property || got.Relationships[core.IsPartOf] != modelID(t, "Floor:2") {
		t.Errorf("stored room = %+v, %v, want it on floor 2 with its last reading", got, err)
	}
	points, err := s.Range(t.Context(), room, "co2", loadedAt, loadedAt.Add(2*time.Hour), 10)
	if err != nil || len(points) != 1 {
		t.Errorf("history = %v, %v, want the reading", points, err)
	}
}

func TestApplyModelRefusesABadModelBeforeWriting(t *testing.T) {
	tests := []struct {
		name  string
		extra []core.Entity
		want  error
	}{
		{"unknown parent", []core.Entity{{ID: modelID(t, "Room:9"), Relationships: partOf(t, "Floor:9")}}, nil},
		// Floor 1 is stored but not in this model, and stays part of the building.
		{"loop through a stored entity", []core.Entity{{ID: modelID(t, "Building:k"), Relationships: partOf(t, "Floor:1")}}, core.ErrCycle},
		{"relationship named like a stored property", []core.Entity{{ID: modelID(t, "Room:1"), Relationships: map[string]core.EntityID{"name": modelID(t, "Floor:1")}}}, core.ErrNameClash},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := storeWithHouse(t)
			fresh := modelID(t, "Room:new")
			err := applyModel(t.Context(), s, append([]core.Entity{{ID: fresh}}, tt.extra...), slog.New(slog.DiscardHandler))
			if !errors.Is(err, ErrInvalidConfig) || tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("applyModel() error = %v, want ErrInvalidConfig and %v", err, tt.want)
			}
			if _, err := s.Get(t.Context(), fresh); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("the bad model created an entity: %v", err)
			}
		})
	}
}
