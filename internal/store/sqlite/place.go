package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/CePseudoBE/gemel/core"
)

// The v0.1.0 schema has one place column, so it holds the place and the anchor, with JSON keys owned here rather than by core.
type placeColumn struct {
	Kind   string      `json:"kind,omitempty"`
	GPS    *gpsJSON    `json:"gps,omitempty"`
	Local  *localJSON  `json:"local,omitempty"`
	Node   *nodeJSON   `json:"node,omitempty"`
	Anchor *anchorJSON `json:"anchor,omitempty"`
}

type gpsJSON struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
	Alt float64 `json:"alt"`
}

type localJSON struct {
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	Z     float64 `json:"z"`
	Floor int     `json:"floor"`
}

type nodeJSON struct {
	Asset string `json:"asset"`
	Node  string `json:"node"`
}

type anchorJSON struct {
	Origin      gpsJSON `json:"origin"`
	Rotation    float64 `json:"rotation"`
	FloorHeight float64 `json:"floorHeight"`
}

var errBadPlaceKind = errors.New("unknown place kind")

func encodePlace(e core.Entity) (sql.NullString, error) {
	if e.Place == (core.Place{}) && e.Anchor == (core.Anchor{}) {
		return sql.NullString{}, nil
	}
	var column placeColumn
	switch e.Place.Kind {
	case core.PlaceNone:
	case core.PlaceGPS:
		column.Kind, column.GPS = "gps", (*gpsJSON)(&e.Place.GPS)
	case core.PlaceLocal:
		column.Kind, column.Local = "local", (*localJSON)(&e.Place.Local)
	case core.PlaceModelNode:
		column.Kind, column.Node = "node", (*nodeJSON)(&e.Place.Node)
	default:
		return sql.NullString{}, fmt.Errorf("encode place of %s: %w %d", e.ID, errBadPlaceKind, e.Place.Kind)
	}
	if e.Anchor != (core.Anchor{}) {
		column.Anchor = &anchorJSON{Origin: gpsJSON(e.Anchor.Origin), Rotation: e.Anchor.Rotation, FloorHeight: e.Anchor.FloorHeight}
	}
	encoded, err := json.Marshal(column)
	if err != nil {
		return sql.NullString{}, fmt.Errorf("encode place of %s: %w", e.ID, err)
	}
	return sql.NullString{String: string(encoded), Valid: true}, nil
}

func decodePlace(encoded sql.NullString) (core.Place, core.Anchor, error) {
	if !encoded.Valid {
		return core.Place{}, core.Anchor{}, nil
	}
	var column placeColumn
	if err := json.Unmarshal([]byte(encoded.String), &column); err != nil {
		return core.Place{}, core.Anchor{}, fmt.Errorf("decode place %q: %w", encoded.String, err)
	}
	var place core.Place
	switch {
	case column.Kind == "" && column.GPS == nil && column.Local == nil && column.Node == nil:
	case column.Kind == "gps" && column.GPS != nil:
		place = core.Place{Kind: core.PlaceGPS, GPS: core.GPS(*column.GPS)}
	case column.Kind == "local" && column.Local != nil:
		place = core.Place{Kind: core.PlaceLocal, Local: core.Local(*column.Local)}
	case column.Kind == "node" && column.Node != nil:
		place = core.Place{Kind: core.PlaceModelNode, Node: core.ModelNode(*column.Node)}
	default:
		return core.Place{}, core.Anchor{}, fmt.Errorf("decode place %q: %w", encoded.String, errBadPlaceKind)
	}
	var anchor core.Anchor
	if a := column.Anchor; a != nil {
		anchor = core.Anchor{Origin: core.GPS(a.Origin), Rotation: a.Rotation, FloorHeight: a.FloorHeight}
	}
	if err := errors.Join(core.ValidatePlace(place), core.ValidateAnchor(anchor)); err != nil {
		return core.Place{}, core.Anchor{}, fmt.Errorf("decode place %q: %w", encoded.String, err)
	}
	return place, anchor, nil
}
