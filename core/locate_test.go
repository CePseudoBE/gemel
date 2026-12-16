package core

import "testing"

func TestLocate(t *testing.T) {
	anchor := Anchor{Origin: GPS{Lat: 50, Lon: 4}, FloorHeight: 3}
	id := func(local string) EntityID { return EntityID{typ: "Thing", local: local} }
	partOf := func(local string) map[string]EntityID { return map[string]EntityID{IsPartOf: id(local)} }
	local := Place{Kind: PlaceLocal, Local: Local{Floor: 2}}
	entities := make(map[EntityID]Entity)
	for _, e := range []Entity{
		{ID: id("site"), Anchor: Anchor{Origin: GPS{Lat: 10, Lon: 10}, FloorHeight: 1}},
		{ID: id("building"), Relationships: partOf("site"), Anchor: anchor},
		{ID: id("floor"), Relationships: partOf("building")},
		{ID: id("room"), Relationships: partOf("floor"), Place: local},
		{ID: id("gps"), Place: Place{Kind: PlaceGPS, GPS: GPS{Lat: 1, Lon: 2}}},
		{ID: id("node"), Relationships: partOf("floor"), Place: Place{Kind: PlaceModelNode, Node: ModelNode{Asset: "a", Node: "b"}}},
		{ID: id("own anchor"), Place: local, Anchor: anchor},
		{ID: id("loop a"), Relationships: partOf("loop b"), Place: local},
		{ID: id("loop b"), Relationships: partOf("loop a")},
	} {
		entities[e.ID] = e
	}
	parentOf := func(e Entity) (Entity, bool) {
		parent, ok := entities[e.Relationships[IsPartOf]]
		return parent, ok
	}
	tests := []struct {
		id     string
		want   GPS
		wantOK bool
	}{
		{"room", GPS{Lat: 50, Lon: 4, Alt: 6}, true},
		{"gps", GPS{Lat: 1, Lon: 2}, true},
		{"node", GPS{}, false},
		{"floor", GPS{}, false},
		{"own anchor", GPS{}, false},
		{"loop a", GPS{}, false},
	}
	for _, tt := range tests {
		if got, ok := Locate(entities[id(tt.id)], parentOf); got != tt.want || ok != tt.wantOK {
			t.Errorf("Locate(%s) = %v, %v, want %v, %v", tt.id, got, ok, tt.want, tt.wantOK)
		}
	}
}
