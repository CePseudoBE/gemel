package core_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
)

func TestRevise(t *testing.T) {
	at := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	room, floor := mustParseID(t, "urn:ngsi-ld:Room:1"), mustParseID(t, "urn:ngsi-ld:Floor:1")
	text := func(s string, at time.Time) core.Property {
		return core.Property{Value: core.TextValue(s), ObservedAt: at}
	}
	stored := core.Entity{
		ID:            room,
		Properties:    map[string]core.Property{"name": text("Lab", at), "note": text("kept", at)},
		Relationships: map[string]core.EntityID{"servedBy": floor},
		Place:         core.Place{Kind: core.PlaceLocal, Local: core.Local{X: 1}},
		Anchor:        core.Anchor{FloorHeight: 3},
	}
	earlier := text("Office", at.Add(-time.Hour))
	edited := core.Entity{ID: room, Properties: map[string]core.Property{"name": earlier}, Relationships: map[string]core.EntityID{core.IsPartOf: floor}}

	got, err := core.Revise(stored, edited)
	if err != nil {
		t.Fatal(err)
	}
	want := core.Entity{ID: room, Properties: map[string]core.Property{"name": earlier, "note": stored.Properties["note"]}, Relationships: edited.Relationships}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Revise() = %+v, want %+v", got, want)
	}
	if stored.Properties["name"] != text("Lab", at) {
		t.Error("Revise() changed the stored entity")
	}

	for name, bad := range map[string]struct {
		edited core.Entity
		want   error
	}{
		"another entity":                     {core.Entity{ID: floor}, core.ErrIDMismatch},
		"relationship named like a kept one": {core.Entity{ID: room, Relationships: map[string]core.EntityID{"note": floor}}, core.ErrNameClash},
		"invalid property":                   {core.Entity{ID: room, Properties: map[string]core.Property{"name": {}}}, core.ErrInvalidChange},
	} {
		if _, err := core.Revise(stored, bad.edited); !errors.Is(err, bad.want) {
			t.Errorf("%s: Revise() error = %v, want %v", name, err, bad.want)
		}
	}
}
