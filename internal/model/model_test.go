package model_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/model"
)

var loadedAt = time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)

const building = `
entities:
  - id: urn:ngsi-ld:Room:k205
    relationships:
      isPartOf: urn:ngsi-ld:Floor:k2
      servedBy: urn:ngsi-ld:Device:ahu-1
    place:
      local: {x: 12.5, y: 4, z: 0.2, floor: 2}
    properties:
      name: {value: Lab K2.05}
      area: {value: 32.5, unit: MTK}
      seats: {value: 12}
      opened: {value: 2025-09-01}
      bookable: {value: true, observedAt: 2025-09-01T08:00:00Z}
  - id: urn:ngsi-ld:Floor:k2
    relationships: {isPartOf: urn:ngsi-ld:Building:k}
    place:
      node: {asset: building-k.glb, node: K2}
  - id: urn:ngsi-ld:Building:k
    place:
      gps: {lat: 50.8130, lon: 4.3820, alt: 80}
    anchor: {lat: 50.8130, lon: 4.3820, alt: 80, rotation: 12, floorHeight: 3.4}
`

func TestParse(t *testing.T) {
	entities, err := model.Parse(strings.NewReader(building), loadedAt)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(entities) != 3 {
		t.Fatalf("got %d entities, want 3", len(entities))
	}
	order := []string{entities[0].ID.String(), entities[1].ID.String(), entities[2].ID.String()}
	if strings.Join(order, " ") != "urn:ngsi-ld:Building:k urn:ngsi-ld:Floor:k2 urn:ngsi-ld:Room:k205" {
		t.Errorf("order = %v, want parents first", order)
	}

	b := entities[0]
	if b.Place != (core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: 50.813, Lon: 4.382, Alt: 80}}) {
		t.Errorf("building place = %+v", b.Place)
	}
	if b.Anchor != (core.Anchor{Origin: core.GPS{Lat: 50.813, Lon: 4.382, Alt: 80}, Rotation: 12, FloorHeight: 3.4}) {
		t.Errorf("building anchor = %+v", b.Anchor)
	}
	if f := entities[1]; f.Place != (core.Place{Kind: core.PlaceModelNode, Node: core.ModelNode{Asset: "building-k.glb", Node: "K2"}}) {
		t.Errorf("floor place = %+v", f.Place)
	}

	room := entities[2]
	if room.Place != (core.Place{Kind: core.PlaceLocal, Local: core.Local{X: 12.5, Y: 4, Z: 0.2, Floor: 2}}) {
		t.Errorf("room place = %+v", room.Place)
	}
	if room.Relationships[core.IsPartOf].String() != "urn:ngsi-ld:Floor:k2" || room.Relationships["servedBy"].String() != "urn:ngsi-ld:Device:ahu-1" {
		t.Errorf("room relationships = %v", room.Relationships)
	}
	want := map[string]core.Property{
		"name":     {Value: core.TextValue("Lab K2.05"), ObservedAt: loadedAt},
		"area":     {Value: core.NumberValue(32.5), Unit: "MTK", ObservedAt: loadedAt},
		"seats":    {Value: core.NumberValue(12), ObservedAt: loadedAt},
		"opened":   {Value: core.TextValue("2025-09-01"), ObservedAt: loadedAt},
		"bookable": {Value: core.BoolValue(true), ObservedAt: time.Date(2025, 9, 1, 8, 0, 0, 0, time.UTC)},
	}
	if len(room.Properties) != len(want) {
		t.Errorf("room properties = %v, want %v", room.Properties, want)
	}
	for name, w := range want {
		got := room.Properties[name]
		if got.Value != w.Value || got.Unit != w.Unit || !got.ObservedAt.Equal(w.ObservedAt) {
			t.Errorf("property %s = %+v, want %+v", name, got, w)
		}
	}
}

func TestParseRejects(t *testing.T) {
	tests := []struct {
		name string
		yaml string
	}{
		{name: "empty", yaml: ""},
		{name: "no entities", yaml: "entities: []"},
		{name: "unknown field", yaml: "entities:\n  - id: urn:ngsi-ld:Room:a\n    colour: red\n"},
		{name: "unknown top-level field", yaml: "rooms: []\n"},
		{name: "bad id", yaml: "entities:\n  - id: room-a\n"},
		{name: "missing id", yaml: "entities:\n  - place: {gps: {lat: 1, lon: 1}}\n"},
		{name: "bad relationship target", yaml: "entities:\n  - id: urn:ngsi-ld:Room:a\n    relationships: {isPartOf: floor}\n"},
		{name: "two place kinds", yaml: "entities:\n  - id: urn:ngsi-ld:Room:a\n    place: {gps: {lat: 1, lon: 1}, local: {x: 1}}\n"},
		{name: "empty place", yaml: "entities:\n  - id: urn:ngsi-ld:Room:a\n    place: {}\n"},
		{name: "latitude out of range", yaml: "entities:\n  - id: urn:ngsi-ld:Room:a\n    place: {gps: {lat: 91, lon: 1}}\n"},
		{name: "bad anchor", yaml: "entities:\n  - id: urn:ngsi-ld:Room:a\n    anchor: {lat: 50, lon: 4, rotation: 400, floorHeight: 3}\n"},
		{name: "property without value", yaml: "entities:\n  - id: urn:ngsi-ld:Room:a\n    properties: {area: {unit: MTK}}\n"},
		{name: "object value", yaml: "entities:\n  - id: urn:ngsi-ld:Room:a\n    properties: {area: {value: {a: 1}}}\n"},
		{name: "NaN value", yaml: "entities:\n  - id: urn:ngsi-ld:Room:a\n    properties: {area: {value: .nan}}\n"},
		{name: "reserved property", yaml: "entities:\n  - id: urn:ngsi-ld:Room:a\n    properties: {type: {value: 1}}\n"},
		{name: "duplicate entity", yaml: "entities:\n  - id: urn:ngsi-ld:Room:a\n  - id: urn:ngsi-ld:Room:a\n"},
		{name: "isPartOf cycle", yaml: "entities:\n  - id: urn:ngsi-ld:Room:a\n    relationships: {isPartOf: urn:ngsi-ld:Room:b}\n  - id: urn:ngsi-ld:Room:b\n    relationships: {isPartOf: urn:ngsi-ld:Room:a}\n"},
		{name: "second document", yaml: "entities:\n  - id: urn:ngsi-ld:Room:a\n---\nentities: []\n"},
		{name: "future observedAt", yaml: "entities:\n  - id: urn:ngsi-ld:Room:a\n    properties: {area: {value: 1, observedAt: 2027-01-01T00:00:00Z}}\n"},
		{name: "empty anchor", yaml: "entities:\n  - id: urn:ngsi-ld:Room:a\n    anchor: {}\n"},
		{name: "number above int64", yaml: "entities:\n  - id: urn:ngsi-ld:Room:a\n    properties: {area: {value: 18446744073709551615}}\n"},
		{name: "too large", yaml: "entities:\n  - id: urn:ngsi-ld:Room:a\n" + "# " + strings.Repeat("x", model.MaxSize) + "\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := model.Parse(strings.NewReader(tt.yaml), loadedAt)
			if !errors.Is(err, model.ErrInvalidModel) {
				t.Errorf("Parse() error = %v, want ErrInvalidModel", err)
			}
		})
	}
}

func TestParseExample(t *testing.T) {
	f, err := os.Open(filepath.Join("..", "..", "examples", "building.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	entities, err := model.Parse(f, loadedAt)
	if err != nil {
		t.Fatalf("Parse(examples/building.yaml) error = %v", err)
	}
	if len(entities) != 7 {
		t.Errorf("got %d entities, want 7", len(entities))
	}
}
