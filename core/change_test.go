package core_test

import (
	"errors"
	"maps"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
)

func samePropertyValue(a, b core.Property) bool {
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

func TestApply(t *testing.T) {
	room := mustParseID(t, "urn:ngsi-ld:Room:K2.05")
	otherRoom := mustParseID(t, "urn:ngsi-ld:Room:K2.06")
	t0 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	property := func(value float64, unit string, at time.Time) core.Property {
		return core.Property{Value: core.NumberValue(value), Unit: unit, ObservedAt: at}
	}
	temperature := property(21.5, "celsius", t0)

	tests := []struct {
		name    string
		entity  core.Entity
		change  core.Change
		want    core.Entity
		wantErr error
	}{
		{
			name:   "new property on empty map",
			entity: core.Entity{ID: room, Properties: map[string]core.Property{}},
			change: core.Change{EntityID: room, Name: "co2", Property: property(400, "ppm", t0)},
			want:   core.Entity{ID: room, Properties: map[string]core.Property{"co2": property(400, "ppm", t0)}},
		},
		{
			name:   "nil properties map",
			entity: core.Entity{ID: room},
			change: core.Change{EntityID: room, Name: "co2", Property: property(400, "ppm", t0)},
			want:   core.Entity{ID: room, Properties: map[string]core.Property{"co2": property(400, "ppm", t0)}},
		},
		{
			name:   "newer reading replaces value and unit",
			entity: core.Entity{ID: room, Properties: map[string]core.Property{"co2": property(400, "ppm", t0)}},
			change: core.Change{EntityID: room, Name: "co2", Property: property(500, "ppb", t0.Add(time.Minute))},
			want:   core.Entity{ID: room, Properties: map[string]core.Property{"co2": property(500, "ppb", t0.Add(time.Minute))}},
		},
		{
			name:   "late reading ignored",
			entity: core.Entity{ID: room, Properties: map[string]core.Property{"co2": property(400, "ppm", t0)}},
			change: core.Change{EntityID: room, Name: "co2", Property: property(500, "ppb", t0.Add(-time.Minute))},
			want:   core.Entity{ID: room, Properties: map[string]core.Property{"co2": property(400, "ppm", t0)}},
		},
		{
			name:   "equal observedAt with different value ignored",
			entity: core.Entity{ID: room, Properties: map[string]core.Property{"co2": property(400, "ppm", t0)}},
			change: core.Change{EntityID: room, Name: "co2", Property: property(500, "ppb", t0)},
			want:   core.Entity{ID: room, Properties: map[string]core.Property{"co2": property(400, "ppm", t0)}},
		},
		{
			name: "other property untouched",
			entity: core.Entity{ID: room, Properties: map[string]core.Property{
				"co2":         property(400, "ppm", t0),
				"temperature": temperature,
			}},
			change: core.Change{EntityID: room, Name: "co2", Property: property(500, "ppm", t0.Add(time.Minute))},
			want: core.Entity{ID: room, Properties: map[string]core.Property{
				"co2":         property(500, "ppm", t0.Add(time.Minute)),
				"temperature": temperature,
			}},
		},
		{
			name:    "id mismatch",
			entity:  core.Entity{ID: room},
			change:  core.Change{EntityID: otherRoom, Name: "co2", Property: property(400, "ppm", t0)},
			wantErr: core.ErrIDMismatch,
		},
		{
			name:    "empty name",
			entity:  core.Entity{ID: room},
			change:  core.Change{EntityID: room, Name: "", Property: property(400, "ppm", t0)},
			wantErr: core.ErrEmptyName,
		},
		{
			name:    "reserved name id",
			entity:  core.Entity{ID: room},
			change:  core.Change{EntityID: room, Name: "id", Property: property(400, "ppm", t0)},
			wantErr: core.ErrReservedName,
		},
		{
			name:    "reserved name type",
			entity:  core.Entity{ID: room},
			change:  core.Change{EntityID: room, Name: "type", Property: property(400, "ppm", t0)},
			wantErr: core.ErrReservedName,
		},
		{
			name:    "reserved name @context",
			entity:  core.Entity{ID: room},
			change:  core.Change{EntityID: room, Name: "@context", Property: property(400, "ppm", t0)},
			wantErr: core.ErrReservedName,
		},
		{
			name:    "zero observedAt",
			entity:  core.Entity{ID: room},
			change:  core.Change{EntityID: room, Name: "co2", Property: property(400, "ppm", time.Time{})},
			wantErr: core.ErrZeroObservedAt,
		},
		{
			name:    "empty value",
			entity:  core.Entity{ID: room},
			change:  core.Change{EntityID: room, Name: "co2", Property: core.Property{Unit: "ppm", ObservedAt: t0}},
			wantErr: core.ErrEmptyValue,
		},
		{
			name:    "NaN value",
			entity:  core.Entity{ID: room},
			change:  core.Change{EntityID: room, Name: "co2", Property: property(math.NaN(), "ppm", t0)},
			wantErr: core.ErrNonFiniteValue,
		},
		{
			name:    "positive infinity",
			entity:  core.Entity{ID: room},
			change:  core.Change{EntityID: room, Name: "co2", Property: property(math.Inf(1), "ppm", t0)},
			wantErr: core.ErrNonFiniteValue,
		},
		{
			name:    "negative infinity",
			entity:  core.Entity{ID: room},
			change:  core.Change{EntityID: room, Name: "co2", Property: property(math.Inf(-1), "ppm", t0)},
			wantErr: core.ErrNonFiniteValue,
		},
		{
			name:    "observedAt before 1678",
			entity:  core.Entity{ID: room},
			change:  core.Change{EntityID: room, Name: "co2", Property: property(400, "ppm", time.Date(1600, 1, 1, 0, 0, 0, 0, time.UTC))},
			wantErr: core.ErrObservedAtOutOfRange,
		},
		{
			name:    "observedAt after 2262",
			entity:  core.Entity{ID: room},
			change:  core.Change{EntityID: room, Name: "co2", Property: property(400, "ppm", time.Date(2300, 1, 1, 0, 0, 0, 0, time.UTC))},
			wantErr: core.ErrObservedAtOutOfRange,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := core.Apply(tt.entity, tt.change)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Errorf("Apply() error = %v, want %v", err, tt.wantErr)
				}
				if !errors.Is(err, core.ErrInvalidChange) {
					t.Errorf("Apply() error = %v, want ErrInvalidChange", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Apply() unexpected error: %v", err)
			}
			if got.ID != tt.want.ID {
				t.Errorf("ID = %v, want %v", got.ID, tt.want.ID)
			}
			if !maps.EqualFunc(got.Properties, tt.want.Properties, samePropertyValue) {
				t.Errorf("Properties = %v, want %v", got.Properties, tt.want.Properties)
			}
		})
	}
}

func TestApplyDoesNotMutateInput(t *testing.T) {
	room := mustParseID(t, "urn:ngsi-ld:Room:K2.05")
	t0 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	original := core.Property{Value: core.NumberValue(400), Unit: "ppm", ObservedAt: t0}
	entity := core.Entity{ID: room, Properties: map[string]core.Property{"co2": original}}
	newer := core.Property{Value: core.NumberValue(500), Unit: "ppm", ObservedAt: t0.Add(time.Minute)}

	tests := []struct {
		name   string
		change core.Change
	}{
		{name: "replace existing key", change: core.Change{EntityID: room, Name: "co2", Property: newer}},
		{name: "add new key", change: core.Change{EntityID: room, Name: "temperature", Property: newer}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := core.Apply(entity, tt.change)
			if err != nil {
				t.Fatal(err)
			}
			got.Properties["co2"] = core.Property{Value: core.NumberValue(999), Unit: "ppm", ObservedAt: t0}

			if len(entity.Properties) != 1 {
				t.Errorf("input has %d properties, want 1", len(entity.Properties))
			}
			if !samePropertyValue(entity.Properties["co2"], original) {
				t.Errorf("input mutated: %v, want %v", entity.Properties["co2"], original)
			}
		})
	}
}

func TestValidateEntity(t *testing.T) {
	room := mustParseID(t, "urn:ngsi-ld:Room:K2.05")
	floor := mustParseID(t, "urn:ngsi-ld:Floor:K2")
	hvac := mustParseID(t, "urn:ngsi-ld:Device:ahu-1")
	t0 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	valid := core.Property{Value: core.NumberValue(400), Unit: "ppm", ObservedAt: t0}
	withCO2 := func(p core.Property) core.Entity {
		return core.Entity{ID: room, Properties: map[string]core.Property{"temperature": valid, "co2": p}}
	}

	tests := []struct {
		name    string
		entity  core.Entity
		wantErr error
	}{
		{name: "valid properties", entity: withCO2(valid)},
		{name: "no properties", entity: core.Entity{ID: room}},
		{name: "no ID", entity: core.Entity{}, wantErr: core.ErrInvalidEntityID},
		{
			name:    "empty property name",
			entity:  core.Entity{ID: room, Properties: map[string]core.Property{"": valid}},
			wantErr: core.ErrEmptyName,
		},
		{
			name:    "reserved property name",
			entity:  core.Entity{ID: room, Properties: map[string]core.Property{"type": valid}},
			wantErr: core.ErrReservedName,
		},
		{
			name:    "zero observedAt",
			entity:  withCO2(core.Property{Value: core.NumberValue(400), Unit: "ppm"}),
			wantErr: core.ErrZeroObservedAt,
		},
		{
			name:    "empty value",
			entity:  withCO2(core.Property{Unit: "ppm", ObservedAt: t0}),
			wantErr: core.ErrEmptyValue,
		},
		{
			name:    "NaN value",
			entity:  withCO2(core.Property{Value: core.NumberValue(math.NaN()), Unit: "ppm", ObservedAt: t0}),
			wantErr: core.ErrNonFiniteValue,
		},
		{
			name:    "infinite value",
			entity:  withCO2(core.Property{Value: core.NumberValue(math.Inf(1)), Unit: "ppm", ObservedAt: t0}),
			wantErr: core.ErrNonFiniteValue,
		},
		{
			name:    "observedAt out of range",
			entity:  withCO2(core.Property{Value: core.NumberValue(400), Unit: "ppm", ObservedAt: time.Date(2300, 1, 1, 0, 0, 0, 0, time.UTC)}),
			wantErr: core.ErrObservedAtOutOfRange,
		},
		{
			name:   "text at the length limit",
			entity: withCO2(core.Property{Value: core.TextValue(strings.Repeat("a", core.MaxTextLen)), ObservedAt: t0}),
		},
		{
			name:    "text over the length limit",
			entity:  withCO2(core.Property{Value: core.TextValue(strings.Repeat("a", core.MaxTextLen+1)), ObservedAt: t0}),
			wantErr: core.ErrInvalidText,
		},
		{
			name:    "text that is not UTF-8",
			entity:  withCO2(core.Property{Value: core.TextValue("\xff"), ObservedAt: t0}),
			wantErr: core.ErrInvalidText,
		},
		{
			name: "valid place and anchor",
			entity: core.Entity{
				ID:     room,
				Place:  core.Place{Kind: core.PlaceLocal, Local: core.Local{X: 2, Y: 3, Floor: 1}},
				Anchor: core.Anchor{Origin: core.GPS{Lat: 50.8, Lon: 4.4}, FloorHeight: 3},
			},
		},
		{
			name:    "invalid place",
			entity:  core.Entity{ID: room, Place: core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: 91}}},
			wantErr: core.ErrInvalidPlace,
		},
		{
			name:    "invalid anchor",
			entity:  core.Entity{ID: room, Anchor: core.Anchor{Origin: core.GPS{Lat: 50, Lon: 4}}},
			wantErr: core.ErrInvalidPlace,
		},
		{
			name:   "location property without a GPS place",
			entity: core.Entity{ID: room, Properties: map[string]core.Property{core.Location: valid}},
		},
		{
			name:    "location property with a GPS place",
			entity:  core.Entity{ID: room, Properties: map[string]core.Property{core.Location: valid}, Place: core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: 50.8, Lon: 4.4}}},
			wantErr: core.ErrNameClash,
		},
		{
			name:    "location relationship with a GPS place",
			entity:  core.Entity{ID: room, Relationships: map[string]core.EntityID{core.Location: floor}, Place: core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: 50.8, Lon: 4.4}}},
			wantErr: core.ErrNameClash,
		},
		{
			name:    "unit with a control character",
			entity:  withCO2(core.Property{Value: core.NumberValue(400), Unit: "pp\tm", ObservedAt: t0}),
			wantErr: core.ErrInvalidUnit,
		},
		{
			name:    "unit over the length limit",
			entity:  withCO2(core.Property{Value: core.NumberValue(400), Unit: strings.Repeat("u", core.MaxNameLen+1), ObservedAt: t0}),
			wantErr: core.ErrInvalidUnit,
		},
		{
			name:   "valid relationships",
			entity: core.Entity{ID: room, Relationships: map[string]core.EntityID{core.IsPartOf: floor, "servedBy": hvac}},
		},
		{
			name:    "empty relationship name",
			entity:  core.Entity{ID: room, Relationships: map[string]core.EntityID{"": floor}},
			wantErr: core.ErrEmptyName,
		},
		{
			name:    "reserved relationship name",
			entity:  core.Entity{ID: room, Relationships: map[string]core.EntityID{"id": floor}},
			wantErr: core.ErrReservedName,
		},
		{
			name:    "zero relationship target",
			entity:  core.Entity{ID: room, Relationships: map[string]core.EntityID{core.IsPartOf: {}}},
			wantErr: core.ErrInvalidRelationship,
		},
		{
			name:    "relationship name with a control character",
			entity:  core.Entity{ID: room, Relationships: map[string]core.EntityID{"served\nBy": hvac}},
			wantErr: core.ErrInvalidName,
		},
		{
			name:    "relationship name over the length limit",
			entity:  core.Entity{ID: room, Relationships: map[string]core.EntityID{strings.Repeat("r", core.MaxNameLen+1): hvac}},
			wantErr: core.ErrInvalidName,
		},
		{
			name:    "relationship to itself",
			entity:  core.Entity{ID: room, Relationships: map[string]core.EntityID{core.IsPartOf: room}},
			wantErr: core.ErrInvalidRelationship,
		},
		{
			name: "name used by a property and a relationship",
			entity: core.Entity{
				ID:            room,
				Properties:    map[string]core.Property{"servedBy": valid},
				Relationships: map[string]core.EntityID{"servedBy": hvac},
			},
			wantErr: core.ErrNameClash,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := core.ValidateEntity(tt.entity)
			if tt.wantErr == nil {
				if err != nil {
					t.Errorf("ValidateEntity() error = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("ValidateEntity() error = %v, want %v", err, tt.wantErr)
			}
			if !errors.Is(err, core.ErrInvalidChange) {
				t.Errorf("ValidateEntity() error = %v, want ErrInvalidChange", err)
			}
		})
	}
}

func TestValidatePropertyName(t *testing.T) {
	tests := []struct {
		name     string
		property string
		wantErr  error
	}{
		{name: "plain name", property: "temperature"},
		{name: "empty", property: "", wantErr: core.ErrEmptyName},
		{name: "id", property: "id", wantErr: core.ErrReservedName},
		{name: "type", property: "type", wantErr: core.ErrReservedName},
		{name: "@context", property: "@context", wantErr: core.ErrReservedName},
		{name: "unicode", property: "température"},
		{name: "at the length limit", property: strings.Repeat("p", core.MaxNameLen)},
		{name: "over the length limit", property: strings.Repeat("p", core.MaxNameLen+1), wantErr: core.ErrInvalidName},
		{name: "control character", property: "co2\n", wantErr: core.ErrInvalidName},
		{name: "NUL", property: "co2\x00", wantErr: core.ErrInvalidName},
		{name: "not UTF-8", property: "co2\xff", wantErr: core.ErrInvalidName},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := core.ValidatePropertyName(tt.property)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("ValidatePropertyName(%q) = %v, want %v", tt.property, err, tt.wantErr)
			}
		})
	}
}

func TestApplyWithRelationships(t *testing.T) {
	room := mustParseID(t, "urn:ngsi-ld:Room:K2.05")
	floor := mustParseID(t, "urn:ngsi-ld:Floor:K2")
	t0 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	reading := core.Property{Value: core.NumberValue(400), Unit: "ppm", ObservedAt: t0}
	entity := core.Entity{ID: room, Relationships: map[string]core.EntityID{core.IsPartOf: floor}}

	got, err := core.Apply(entity, core.Change{EntityID: room, Name: "co2", Property: reading})
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if !maps.Equal(got.Relationships, entity.Relationships) {
		t.Errorf("Relationships = %v, want %v", got.Relationships, entity.Relationships)
	}

	_, err = core.Apply(entity, core.Change{EntityID: room, Name: core.IsPartOf, Property: reading})
	if !errors.Is(err, core.ErrNameClash) {
		t.Errorf("Apply() on a relationship name error = %v, want ErrNameClash", err)
	}
	if len(entity.Properties) != 0 || !maps.Equal(entity.Relationships, map[string]core.EntityID{core.IsPartOf: floor}) {
		t.Errorf("input mutated: %+v", entity)
	}
}

func TestApplyLocationWithGPSPlace(t *testing.T) {
	room := mustParseID(t, "urn:ngsi-ld:Room:K2.05")
	reading := core.Property{Value: core.NumberValue(1), ObservedAt: time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)}
	change := core.Change{EntityID: room, Name: core.Location, Property: reading}
	tests := []struct {
		name    string
		place   core.Place
		wantErr error
	}{
		{name: "GPS place", place: core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: 50.8, Lon: 4.4}}, wantErr: core.ErrNameClash},
		{name: "local place", place: core.Place{Kind: core.PlaceLocal, Local: core.Local{X: 1}}},
		{name: "no place"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := core.Apply(core.Entity{ID: room, Place: tt.place}, change)
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("Apply() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestValidateUnit(t *testing.T) {
	tests := []struct {
		name    string
		unit    string
		wantErr bool
	}{
		{name: "UN/CEFACT code", unit: "CEL"},
		{name: "empty", unit: ""},
		{name: "not UTF-8", unit: "C\xff", wantErr: true},
		{name: "control character", unit: "C\x07", wantErr: true},
		{name: "over the length limit", unit: strings.Repeat("u", core.MaxNameLen+1), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := core.ValidateUnit(tt.unit)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidateUnit(%q) error = %v, wantErr %v", tt.unit, err, tt.wantErr)
			}
			if err != nil && !errors.Is(err, core.ErrInvalidUnit) {
				t.Errorf("ValidateUnit() error = %v, want ErrInvalidUnit", err)
			}
		})
	}
}

func TestValidateChangeName(t *testing.T) {
	room := mustParseID(t, "urn:ngsi-ld:Room:K2.05")
	floor := mustParseID(t, "urn:ngsi-ld:Floor:K2")
	e := core.Entity{
		ID:            room,
		Relationships: map[string]core.EntityID{core.IsPartOf: floor},
		Place:         core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: 50, Lon: 4}},
	}
	tests := []struct {
		name    string
		change  string
		wantErr error
	}{
		{name: "free name", change: "co2"},
		{name: "relationship name", change: core.IsPartOf, wantErr: core.ErrNameClash},
		{name: "GPS location", change: core.Location, wantErr: core.ErrNameClash},
		{name: "reserved name", change: "type", wantErr: core.ErrReservedName},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := core.ValidateChangeName(e, tt.change); !errors.Is(err, tt.wantErr) {
				t.Errorf("ValidateChangeName(%q) error = %v, want %v", tt.change, err, tt.wantErr)
			}
		})
	}
}

func TestValidateNotFuture(t *testing.T) {
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	room := mustParseID(t, "urn:ngsi-ld:Room:K2.05")
	at := func(observedAt time.Time) core.Entity {
		return core.Entity{ID: room, Properties: map[string]core.Property{"area": {Value: core.NumberValue(1), ObservedAt: observedAt}}}
	}
	tests := []struct {
		name    string
		entity  core.Entity
		wantErr error
	}{
		{name: "no properties", entity: core.Entity{ID: room}},
		{name: "past", entity: at(now.Add(-time.Hour))},
		{name: "now", entity: at(now)},
		{name: "one nanosecond ahead", entity: at(now.Add(time.Nanosecond)), wantErr: core.ErrFutureObservedAt},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := core.ValidateNotFuture(tt.entity, now); !errors.Is(err, tt.wantErr) {
				t.Errorf("ValidateNotFuture() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestValidateProperty(t *testing.T) {
	at := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name     string
		property core.Property
		wantErr  error
	}{
		{name: "valid", property: core.Property{Value: core.NumberValue(1), Unit: "ppm", ObservedAt: at}},
		{name: "zero time", property: core.Property{Value: core.NumberValue(1)}, wantErr: core.ErrZeroObservedAt},
		{name: "empty value", property: core.Property{ObservedAt: at}, wantErr: core.ErrEmptyValue},
		{name: "year 1000", property: core.Property{Value: core.NumberValue(1), ObservedAt: time.Date(1000, 1, 1, 0, 0, 0, 0, time.UTC)}, wantErr: core.ErrObservedAtOutOfRange},
		{name: "year 9999", property: core.Property{Value: core.NumberValue(1), ObservedAt: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)}, wantErr: core.ErrObservedAtOutOfRange},
		{name: "infinity", property: core.Property{Value: core.NumberValue(math.Inf(1)), ObservedAt: at}, wantErr: core.ErrNonFiniteValue},
		{name: "text too long", property: core.Property{Value: core.TextValue(strings.Repeat("a", core.MaxTextLen+1)), ObservedAt: at}, wantErr: core.ErrInvalidText},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := core.ValidateProperty(tt.property)
			if tt.wantErr == nil && err != nil || !errors.Is(err, tt.wantErr) {
				t.Errorf("ValidateProperty() error = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil && !errors.Is(err, core.ErrInvalidChange) {
				t.Errorf("ValidateProperty() error = %v, want it to wrap ErrInvalidChange", err)
			}
		})
	}
}
