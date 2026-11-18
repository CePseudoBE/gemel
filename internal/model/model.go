// Package model reads the YAML building model file into entities.
package model

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/CePseudoBE/gemel/core"
)

// MaxSize is the largest model file in bytes.
const MaxSize = 4 << 20

// ErrInvalidModel reports a model file that cannot be read or holds an invalid entity.
var ErrInvalidModel = errors.New("invalid model file")

type file struct {
	Entities []entity `yaml:"entities"`
}

type entity struct {
	ID            core.EntityID            `yaml:"id"`
	Relationships map[string]core.EntityID `yaml:"relationships"`
	Place         *place                   `yaml:"place"`
	Anchor        *anchor                  `yaml:"anchor"`
	Properties    map[string]property      `yaml:"properties"`
}

type place struct {
	GPS   *gps   `yaml:"gps"`
	Local *local `yaml:"local"`
	Node  *node  `yaml:"node"`
}

type gps struct {
	Lat float64 `yaml:"lat"`
	Lon float64 `yaml:"lon"`
	Alt float64 `yaml:"alt"`
}

type local struct {
	X     float64 `yaml:"x"`
	Y     float64 `yaml:"y"`
	Z     float64 `yaml:"z"`
	Floor int     `yaml:"floor"`
}

type node struct {
	Asset string `yaml:"asset"`
	Node  string `yaml:"node"`
}

type anchor struct {
	gps         `yaml:",inline"`
	Rotation    float64 `yaml:"rotation"`
	FloorHeight float64 `yaml:"floorHeight"`
}

type property struct {
	Value      yaml.Node `yaml:"value"`
	Unit       string    `yaml:"unit"`
	ObservedAt time.Time `yaml:"observedAt"`
}

// Parse reads a model file, checks every entity with core and returns them parents first;
// properties without observedAt are stamped with loadedAt, and an observedAt after loadedAt is rejected.
func Parse(r io.Reader, loadedAt time.Time) ([]core.Entity, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxSize+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidModel, err)
	}
	if len(data) > MaxSize {
		return nil, fmt.Errorf("%w: larger than %d bytes", ErrInvalidModel, MaxSize)
	}
	parsed, err := decode(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidModel, err)
	}
	entities := make([]core.Entity, 0, len(parsed.Entities))
	for i, e := range parsed.Entities {
		converted, err := e.toCore(loadedAt)
		if err != nil {
			return nil, fmt.Errorf("%w: entity %d (%s): %w", ErrInvalidModel, i+1, e.ID, err)
		}
		entities = append(entities, converted)
	}
	ordered, err := core.OrderByPartOf(entities)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidModel, err)
	}
	return ordered, nil
}

func decode(data []byte) (file, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var parsed file
	if err := decoder.Decode(&parsed); err != nil {
		if errors.Is(err, io.EOF) {
			return file{}, errors.New("empty")
		}
		return file{}, err
	}
	if err := decoder.Decode(new(file)); !errors.Is(err, io.EOF) {
		return file{}, errors.New("more than one YAML document")
	}
	if len(parsed.Entities) == 0 {
		return file{}, errors.New("no entities")
	}
	return parsed, nil
}

func (e entity) toCore(loadedAt time.Time) (core.Entity, error) {
	if e.ID == (core.EntityID{}) {
		return core.Entity{}, errors.New("no id")
	}
	out := core.Entity{ID: e.ID, Relationships: e.Relationships}
	if e.Place != nil {
		p, err := e.Place.toCore()
		if err != nil {
			return core.Entity{}, err
		}
		out.Place = p
	}
	if e.Anchor != nil {
		// The zero Anchor means none, so an anchor written in the file must differ from it.
		if *e.Anchor == (anchor{}) {
			return core.Entity{}, errors.New("anchor needs an origin and a floorHeight")
		}
		out.Anchor = core.Anchor{Origin: core.GPS(e.Anchor.gps), Rotation: e.Anchor.Rotation, FloorHeight: e.Anchor.FloorHeight}
	}
	if len(e.Properties) > 0 {
		out.Properties = make(map[string]core.Property, len(e.Properties))
	}
	for name, p := range e.Properties {
		value, err := toValue(p.Value)
		if err != nil {
			return core.Entity{}, fmt.Errorf("property %q: %w", name, err)
		}
		observedAt := p.ObservedAt
		if observedAt.IsZero() {
			observedAt = loadedAt
		}
		out.Properties[name] = core.Property{Value: value, Unit: p.Unit, ObservedAt: observedAt}
	}
	if err := errors.Join(core.ValidateEntity(out), core.ValidateNotFuture(out, loadedAt)); err != nil {
		return core.Entity{}, err
	}
	return out, nil
}

func (p place) toCore() (core.Place, error) {
	var places []core.Place
	if p.GPS != nil {
		places = append(places, core.Place{Kind: core.PlaceGPS, GPS: core.GPS(*p.GPS)})
	}
	if p.Local != nil {
		places = append(places, core.Place{Kind: core.PlaceLocal, Local: core.Local(*p.Local)})
	}
	if p.Node != nil {
		places = append(places, core.Place{Kind: core.PlaceModelNode, Node: core.ModelNode(*p.Node)})
	}
	if len(places) != 1 {
		return core.Place{}, errors.New("place needs exactly one of gps, local or node")
	}
	return places[0], nil
}

func toValue(n yaml.Node) (core.Value, error) {
	if n.Kind != yaml.ScalarNode {
		return core.Value{}, errors.New("value must be a number, a text or a boolean")
	}
	// YAML reads an unquoted date as a timestamp; a model value is only a number, a text or a boolean.
	if n.Tag == "!!timestamp" {
		return core.TextValue(n.Value), nil
	}
	var raw any
	if err := n.Decode(&raw); err != nil {
		return core.Value{}, err
	}
	switch v := raw.(type) {
	case int:
		return core.NumberValue(float64(v)), nil
	case float64:
		return core.NumberValue(v), nil
	case string:
		return core.TextValue(v), nil
	case bool:
		return core.BoolValue(v), nil
	case uint64:
		return core.Value{}, fmt.Errorf("number %s is too large", n.Value)
	}
	return core.Value{}, fmt.Errorf("unsupported value %q", n.Value)
}
