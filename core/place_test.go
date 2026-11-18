package core_test

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/CePseudoBE/gemel/core"
)

func TestValidatePlace(t *testing.T) {
	tests := []struct {
		name    string
		place   core.Place
		wantErr bool
	}{
		{name: "no place", place: core.Place{}},
		{name: "GPS", place: core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: 50.81, Lon: 4.38, Alt: 90}}},
		{name: "GPS bounds", place: core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: -90, Lon: 180}}},
		{name: "local", place: core.Place{Kind: core.PlaceLocal, Local: core.Local{X: 3, Y: -4, Z: 1.2, Floor: 2}}},
		{name: "model node", place: core.Place{Kind: core.PlaceModelNode, Node: core.ModelNode{Asset: "building-k.glb", Node: "K2.05"}}},
		{name: "latitude too high", place: core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: 90.1}}, wantErr: true},
		{name: "longitude too low", place: core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lon: -180.1}}, wantErr: true},
		{name: "NaN latitude", place: core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: math.NaN()}}, wantErr: true},
		{name: "infinite altitude", place: core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Alt: math.Inf(1)}}, wantErr: true},
		{name: "NaN local x", place: core.Place{Kind: core.PlaceLocal, Local: core.Local{X: math.NaN()}}, wantErr: true},
		{name: "empty asset", place: core.Place{Kind: core.PlaceModelNode, Node: core.ModelNode{Node: "K2.05"}}, wantErr: true},
		{name: "empty node", place: core.Place{Kind: core.PlaceModelNode, Node: core.ModelNode{Asset: "k.glb"}}, wantErr: true},
		{name: "unknown kind", place: core.Place{Kind: 9}, wantErr: true},
		{name: "node name not UTF-8", place: core.Place{Kind: core.PlaceModelNode, Node: core.ModelNode{Asset: "k.glb", Node: "K\xff"}}, wantErr: true},
		{name: "asset with a NUL", place: core.Place{Kind: core.PlaceModelNode, Node: core.ModelNode{Asset: "k\x00.glb", Node: "K2"}}, wantErr: true},
		{name: "node name too long", place: core.Place{Kind: core.PlaceModelNode, Node: core.ModelNode{Asset: "k.glb", Node: strings.Repeat("n", core.MaxNameLen+1)}}, wantErr: true},
		{name: "fields of another kind", place: core.Place{Kind: core.PlaceGPS, Local: core.Local{X: 1}}, wantErr: true},
		{name: "fields without a kind", place: core.Place{GPS: core.GPS{Lat: 1}}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := core.ValidatePlace(tt.place)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidatePlace() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && !errors.Is(err, core.ErrInvalidPlace) {
				t.Errorf("ValidatePlace() error = %v, want ErrInvalidPlace", err)
			}
		})
	}
}

func TestValidateAnchor(t *testing.T) {
	origin := core.GPS{Lat: 50.813, Lon: 4.382}
	tests := []struct {
		name    string
		anchor  core.Anchor
		wantErr bool
	}{
		{name: "no anchor", anchor: core.Anchor{}},
		{name: "valid", anchor: core.Anchor{Origin: origin, Rotation: 359.9, FloorHeight: 3.2}},
		{name: "rotation 360", anchor: core.Anchor{Origin: origin, Rotation: 360, FloorHeight: 3}, wantErr: true},
		{name: "negative rotation", anchor: core.Anchor{Origin: origin, Rotation: -1, FloorHeight: 3}, wantErr: true},
		{name: "NaN rotation", anchor: core.Anchor{Origin: origin, Rotation: math.NaN(), FloorHeight: 3}, wantErr: true},
		{name: "zero floor height", anchor: core.Anchor{Origin: origin}, wantErr: true},
		{name: "infinite floor height", anchor: core.Anchor{Origin: origin, FloorHeight: math.Inf(1)}, wantErr: true},
		{name: "bad origin", anchor: core.Anchor{Origin: core.GPS{Lat: 91}, FloorHeight: 3}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := core.ValidateAnchor(tt.anchor)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidateAnchor() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && !errors.Is(err, core.ErrInvalidPlace) {
				t.Errorf("ValidateAnchor() error = %v, want ErrInvalidPlace", err)
			}
		})
	}
}

// Reference points come from Vincenty's direct formula on WGS84, 100 m from the origin, about the size of a site.
func TestLocalToGPS(t *testing.T) {
	origin := core.GPS{Lat: 50.8130, Lon: 4.3820, Alt: 80}
	local := func(x, y, z float64, floor int) core.Place {
		return core.Place{Kind: core.PlaceLocal, Local: core.Local{X: x, Y: y, Z: z, Floor: floor}}
	}
	tests := []struct {
		name     string
		rotation float64
		place    core.Place
		want     core.GPS
	}{
		{name: "north, no rotation", rotation: 0, place: local(0, 100, 0, 0), want: core.GPS{Lat: 50.8138989192, Lon: 4.3820000000, Alt: 80}},
		{name: "east, no rotation", rotation: 0, place: local(100, 0, 0, 0), want: core.GPS{Lat: 50.8129999914, Lon: 4.3834188528, Alt: 80}},
		{name: "y rotated to east", rotation: 90, place: local(0, 100, 0, 0), want: core.GPS{Lat: 50.8129999914, Lon: 4.3834188528, Alt: 80}},
		{name: "negative x rotated to north", rotation: 90, place: local(-100, 0, 0, 0), want: core.GPS{Lat: 50.8138989192, Lon: 4.3820000000, Alt: 80}},
		{name: "y rotated to north-east", rotation: 45, place: local(0, 100, 0, 0), want: core.GPS{Lat: 50.8136356276, Lon: 4.3830032941, Alt: 80}},
		{name: "floor and height", rotation: 0, place: local(0, 0, 1.5, 2), want: core.GPS{Lat: 50.8130, Lon: 4.3820, Alt: 80 + 2*3 + 1.5}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			anchor := core.Anchor{Origin: origin, Rotation: tt.rotation, FloorHeight: 3}
			got, err := core.LocalToGPS(anchor, tt.place)
			if err != nil {
				t.Fatalf("LocalToGPS() error = %v", err)
			}
			if got.Kind != core.PlaceGPS {
				t.Fatalf("Kind = %v, want PlaceGPS", got.Kind)
			}
			// 1 cm is about 9e-8 degrees of latitude and 1.4e-7 of longitude at this latitude.
			if math.Abs(got.GPS.Lat-tt.want.Lat) > 9e-8 || math.Abs(got.GPS.Lon-tt.want.Lon) > 1.4e-7 ||
				math.Abs(got.GPS.Alt-tt.want.Alt) > 1e-9 {
				t.Errorf("LocalToGPS() = %+v, want %+v within 1 cm", got.GPS, tt.want)
			}
		})
	}
}

func TestLocalToGPSRejects(t *testing.T) {
	anchor := core.Anchor{Origin: core.GPS{Lat: 50, Lon: 4}, FloorHeight: 3}
	local := func(x, y float64) core.Place {
		return core.Place{Kind: core.PlaceLocal, Local: core.Local{X: x, Y: y}}
	}
	tests := []struct {
		name   string
		anchor core.Anchor
		place  core.Place
	}{
		{name: "GPS place", anchor: anchor, place: core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: 1, Lon: 1}}},
		{name: "no anchor", anchor: core.Anchor{}, place: local(1, 0)},
		{name: "invalid anchor", anchor: core.Anchor{Origin: anchor.Origin, Rotation: 360, FloorHeight: 3}, place: local(1, 0)},
		{name: "invalid local place", anchor: anchor, place: local(math.NaN(), 0)},
		{name: "origin at the pole", anchor: core.Anchor{Origin: core.GPS{Lat: 90}, FloorHeight: 3}, place: local(1, 0)},
		{name: "past the pole", anchor: anchor, place: local(0, 1e7)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, err := core.LocalToGPS(tt.anchor, tt.place); !errors.Is(err, core.ErrInvalidPlace) {
				t.Errorf("LocalToGPS() = %+v, %v, want ErrInvalidPlace", got, err)
			}
		})
	}
}

func TestLocalToGPSWrapsLongitude(t *testing.T) {
	anchor := core.Anchor{Origin: core.GPS{Lat: 0, Lon: 179.9999}, FloorHeight: 3}
	got, err := core.LocalToGPS(anchor, core.Place{Kind: core.PlaceLocal, Local: core.Local{X: 100}})
	if err != nil {
		t.Fatalf("LocalToGPS() error = %v", err)
	}
	if got.GPS.Lon > -179.99 || got.GPS.Lon < -180 {
		t.Errorf("Lon = %v, want just east of -180", got.GPS.Lon)
	}
}
