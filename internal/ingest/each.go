package ingest

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/CePseudoBE/gemel/core"
)

const (
	// MaxEachElements caps the entities one payload can name, since each new ID creates an entity.
	MaxEachElements = 1000
	// maxEntityIDBytes keeps an ID from the payload from becoming a huge key in the store.
	maxEntityIDBytes = 256
)

// Each reads a JSON array at the root of the payload, one element per entity, and stores every
// key of the element's measurements map as a property: {"<name>": {"value": <number>, "unit": "<unit>"}}.
type Each struct {
	// Type is the only entity type the payload may name, so a feed cannot write to model entities.
	Type string
	// EntityID locates the element's NGSI-LD URN, used as is as the entity ID.
	EntityID Path
	// ObservedAt locates an RFC 3339 string or Unix seconds; nil means the receive time.
	ObservedAt Path
	// Measurements locates the map from property name to value and optional unit.
	Measurements Path
}

func (e Each) validate() error {
	if id, err := core.ParseEntityID("urn:ngsi-ld:" + e.Type + ":x"); err != nil || id.Type() != e.Type {
		return fmt.Errorf("%w: each needs a valid entity type", ErrInvalidConfig)
	}
	switch {
	case e.EntityID == nil:
		return fmt.Errorf("%w: each has no entity path", ErrInvalidConfig)
	case e.Measurements == nil:
		return fmt.Errorf("%w: each has no measurements path", ErrInvalidConfig)
	}
	return nil
}

func (e Each) changes(doc any, receivedAt time.Time) ([]core.Change, []error) {
	elements, ok := doc.([]any)
	switch {
	case !ok:
		return nil, []error{fmt.Errorf("%w: payload is not a JSON array", ErrInvalidPayload)}
	case len(elements) > MaxEachElements:
		return nil, []error{fmt.Errorf("%w: %d elements, more than %d", ErrInvalidPayload, len(elements), MaxEachElements)}
	}
	var changes []core.Change
	var errs []error
	for i, element := range elements {
		elementChanges, elementErrs := e.element(element, receivedAt)
		changes = append(changes, elementChanges...)
		for _, err := range elementErrs {
			errs = append(errs, fmt.Errorf("element %d: %w", i, err))
		}
	}
	return changes, errs
}

func (e Each) element(element any, receivedAt time.Time) ([]core.Change, []error) {
	id, err := e.entityID(element)
	if err != nil {
		return nil, []error{err}
	}
	observedAt, err := e.observedAt(element, receivedAt)
	if err != nil {
		return nil, []error{fmt.Errorf("%s: %w", id, err)}
	}
	raw, err := e.Measurements.lookup(element)
	if err != nil {
		return nil, []error{fmt.Errorf("%s: %w", id, err)}
	}
	measurements, ok := raw.(map[string]any)
	if !ok {
		return nil, []error{fmt.Errorf("%w: %s: %q is not an object", ErrInvalidPayload, id, e.Measurements)}
	}
	var changes []core.Change
	var errs []error
	// Sorted so that the batch, and its errors, are the same for the same payload.
	for _, name := range slices.Sorted(maps.Keys(measurements)) {
		property, err := measurement(measurements[name], observedAt)
		if err == nil {
			err = errors.Join(core.ValidatePropertyName(name), core.ValidateProperty(property))
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%w: %s.%s: %w", ErrInvalidPayload, id, truncate(name), err))
			continue
		}
		changes = append(changes, core.Change{EntityID: id, Name: name, Property: property})
	}
	return changes, errs
}

func (e Each) entityID(element any) (core.EntityID, error) {
	raw, err := e.EntityID.lookup(element)
	if err != nil {
		return core.EntityID{}, err
	}
	s, ok := raw.(string)
	switch {
	case !ok:
		return core.EntityID{}, fmt.Errorf("%w: %q is not a string", ErrInvalidPayload, e.EntityID)
	case len(s) > maxEntityIDBytes:
		return core.EntityID{}, fmt.Errorf("%w: %q is longer than %d bytes", ErrInvalidPayload, e.EntityID, maxEntityIDBytes)
	}
	id, err := core.ParseEntityID(s)
	switch {
	case err != nil:
		return core.EntityID{}, fmt.Errorf("%w: %q is not an NGSI-LD URN: %s", ErrInvalidPayload, e.EntityID, truncate(s))
	case id.Type() != e.Type:
		return core.EntityID{}, fmt.Errorf("%w: %s is not of type %s", ErrInvalidPayload, id, e.Type)
	}
	return id, nil
}

func (e Each) observedAt(element any, receivedAt time.Time) (time.Time, error) {
	if e.ObservedAt == nil {
		return receivedAt, nil
	}
	t, err := Reading{ObservedAt: e.ObservedAt}.observedAt(element)
	if err != nil {
		return time.Time{}, err
	}
	return notInFuture(t, receivedAt)
}

func measurement(raw any, observedAt time.Time) (core.Property, error) {
	object, ok := raw.(map[string]any)
	if !ok {
		return core.Property{}, errors.New("not an object with a value")
	}
	number, ok := object["value"].(json.Number)
	if !ok {
		return core.Property{}, errors.New("value is not a number")
	}
	value, err := number.Float64()
	if err != nil {
		return core.Property{}, errors.New("value is out of the float range")
	}
	unit, isText := object["unit"].(string)
	if _, present := object["unit"]; present && !isText {
		return core.Property{}, errors.New("unit is not a string")
	}
	return core.Property{Value: core.NumberValue(value), Unit: unit, ObservedAt: observedAt}, nil
}

// truncate keeps a key from the payload short in errors, since keys are untrusted text.
func truncate(s string) string {
	const maxKeyBytes = 64
	if len(s) <= maxKeyBytes {
		return s
	}
	return strings.ToValidUTF8(s[:maxKeyBytes], "") + "..."
}
