package core

import (
	"fmt"
	"math"
)

// ErrInvalidPlace reports a place or an anchor with out-of-range, non-finite or missing fields.
var ErrInvalidPlace = fmt.Errorf("%w: invalid place", ErrInvalidChange)

// PlaceKind tells which field of a Place is set.
type PlaceKind uint8

const (
	// PlaceNone means the entity has no place.
	PlaceNone PlaceKind = iota
	// PlaceGPS is a WGS84 position.
	PlaceGPS
	// PlaceLocal is a position in meters from the nearest ancestor anchor.
	PlaceLocal
	// PlaceModelNode is a node of a 3D model asset.
	PlaceModelNode
)

// GPS is a WGS84 position in degrees, with an altitude in meters.
type GPS struct {
	Lat, Lon, Alt float64
}

// Local is a position in meters on a floor: X east and Y north before the anchor's rotation, Z above the floor.
type Local struct {
	X, Y, Z float64
	Floor   int
}

// ModelNode names a node in a 3D model asset.
type ModelNode struct {
	Asset, Node string
}

// Place is where an entity is; only the field matching Kind is set.
type Place struct {
	Kind  PlaceKind
	GPS   GPS
	Local Local
	Node  ModelNode
}

// Anchor ties local places to the earth: a GPS origin, a clockwise rotation from north in degrees and a floor height in meters.
type Anchor struct {
	Origin      GPS
	Rotation    float64
	FloorHeight float64
}

// ValidatePlace rejects a place whose fields do not match its kind or are out of range; the zero Place is valid.
func ValidatePlace(p Place) error {
	var only Place
	switch p.Kind {
	case PlaceNone:
	case PlaceGPS:
		only = Place{Kind: p.Kind, GPS: p.GPS}
		if err := validateGPS(p.GPS); err != nil {
			return err
		}
	case PlaceLocal:
		only = Place{Kind: p.Kind, Local: p.Local}
		if !allFinite(p.Local.X, p.Local.Y, p.Local.Z) {
			return fmt.Errorf("%w: non-finite local coordinates", ErrInvalidPlace)
		}
	case PlaceModelNode:
		only = Place{Kind: p.Kind, Node: p.Node}
		if p.Node.Asset == "" || p.Node.Node == "" {
			return fmt.Errorf("%w: model node needs an asset and a node name", ErrInvalidPlace)
		}
		if !isCleanName(p.Node.Asset) || !isCleanName(p.Node.Node) {
			return fmt.Errorf("%w: model node names must be UTF-8 without control characters, at most %d bytes", ErrInvalidPlace, MaxNameLen)
		}
	default:
		return fmt.Errorf("%w: unknown kind %d", ErrInvalidPlace, p.Kind)
	}
	if p != only {
		return fmt.Errorf("%w: fields set that do not belong to kind %d", ErrInvalidPlace, p.Kind)
	}
	return nil
}

// ValidateAnchor rejects an anchor with a bad origin, a rotation outside [0, 360) or a floor height not above zero; the zero Anchor is valid.
func ValidateAnchor(a Anchor) error {
	if a == (Anchor{}) {
		return nil
	}
	if err := validateGPS(a.Origin); err != nil {
		return fmt.Errorf("origin: %w", err)
	}
	if !(a.Rotation >= 0 && a.Rotation < 360) {
		return fmt.Errorf("%w: rotation %v outside [0, 360)", ErrInvalidPlace, a.Rotation)
	}
	if !(a.FloorHeight > 0) || math.IsInf(a.FloorHeight, 0) {
		return fmt.Errorf("%w: floor height %v must be a positive number", ErrInvalidPlace, a.FloorHeight)
	}
	return nil
}

func validateGPS(g GPS) error {
	if !allFinite(g.Lat, g.Lon, g.Alt) {
		return fmt.Errorf("%w: non-finite GPS coordinates", ErrInvalidPlace)
	}
	if g.Lat < -90 || g.Lat > 90 || g.Lon < -180 || g.Lon > 180 {
		return fmt.Errorf("%w: latitude %v or longitude %v out of range", ErrInvalidPlace, g.Lat, g.Lon)
	}
	return nil
}

func allFinite(values ...float64) bool {
	for _, v := range values {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return true
}

const (
	wgs84SemiMajorAxis = 6378137.0
	wgs84Flattening    = 1 / 298.257223563
)

// LocalToGPS converts a local place to GPS on a tangent plane at the anchor origin, accurate to about 1 mm at 100 m.
func LocalToGPS(a Anchor, p Place) (Place, error) {
	if p.Kind != PlaceLocal {
		return Place{}, fmt.Errorf("%w: kind %d is not local", ErrInvalidPlace, p.Kind)
	}
	if a == (Anchor{}) {
		return Place{}, fmt.Errorf("%w: no anchor", ErrInvalidPlace)
	}
	if err := ValidateAnchor(a); err != nil {
		return Place{}, err
	}
	if err := ValidatePlace(p); err != nil {
		return Place{}, err
	}
	if math.Abs(a.Origin.Lat) == 90 {
		return Place{}, fmt.Errorf("%w: east has no direction at a pole", ErrInvalidPlace)
	}
	rotation := a.Rotation * math.Pi / 180
	east := p.Local.X*math.Cos(rotation) + p.Local.Y*math.Sin(rotation)
	north := -p.Local.X*math.Sin(rotation) + p.Local.Y*math.Cos(rotation)

	lat := a.Origin.Lat * math.Pi / 180
	e2 := wgs84Flattening * (2 - wgs84Flattening)
	w := 1 - e2*math.Sin(lat)*math.Sin(lat)
	meridian := wgs84SemiMajorAxis * (1 - e2) / (w * math.Sqrt(w))
	primeVertical := wgs84SemiMajorAxis / math.Sqrt(w)

	gps := GPS{
		Lat: a.Origin.Lat + north/meridian*180/math.Pi,
		Lon: math.Remainder(a.Origin.Lon+east/(primeVertical*math.Cos(lat))*180/math.Pi, 360),
		Alt: a.Origin.Alt + float64(p.Local.Floor)*a.FloorHeight + p.Local.Z,
	}
	// The tangent plane breaks down at the poles and over long distances, so its result is checked like any input.
	if err := validateGPS(gps); err != nil {
		return Place{}, fmt.Errorf("local place too far from the anchor: %w", err)
	}
	return Place{Kind: PlaceGPS, GPS: gps}, nil
}

// Locate returns the GPS position of e, its own or its local place measured from the nearest ancestor anchor; parentOf follows isPartOf.
func Locate(e Entity, parentOf func(Entity) (Entity, bool)) (GPS, bool) {
	if e.Place.Kind == PlaceGPS {
		return e.Place.GPS, true
	}
	if e.Place.Kind != PlaceLocal {
		return GPS{}, false
	}
	place, visited := e.Place, make(map[EntityID]bool)
	for !visited[e.ID] {
		visited[e.ID] = true
		parent, ok := parentOf(e)
		if !ok {
			break
		}
		if parent.Anchor != (Anchor{}) {
			located, err := LocalToGPS(parent.Anchor, place)
			return located.GPS, err == nil
		}
		e = parent
	}
	return GPS{}, false
}
