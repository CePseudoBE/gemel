package core

import (
	"errors"
	"fmt"
	"maps"
)

// ErrInvalidChange is the family of errors returned by Apply for a malformed change.
var ErrInvalidChange = errors.New("invalid change")

var (
	// ErrIDMismatch reports a change whose EntityID differs from the entity's ID.
	ErrIDMismatch = fmt.Errorf("%w: entity id mismatch", ErrInvalidChange)
	// ErrEmptyName reports a change without a property name.
	ErrEmptyName = fmt.Errorf("%w: empty property name", ErrInvalidChange)
	// ErrZeroObservedAt reports a change without an observation time.
	ErrZeroObservedAt = fmt.Errorf("%w: zero observation time", ErrInvalidChange)
	// ErrEmptyValue reports a change without a value.
	ErrEmptyValue = fmt.Errorf("%w: empty value", ErrInvalidChange)
)

// Change is one reading of one property of one entity.
type Change struct {
	EntityID EntityID
	Name     string
	Property Property
}

// Apply returns e with c applied; a change not newer than the current value is ignored.
func Apply(e Entity, c Change) (Entity, error) {
	if err := validate(e, c); err != nil {
		return Entity{}, err
	}
	if current, ok := e.Properties[c.Name]; ok && !current.ObservedAt.Before(c.Property.ObservedAt) {
		return e, nil
	}
	properties := maps.Clone(e.Properties)
	if properties == nil {
		properties = make(map[string]Property, 1)
	}
	properties[c.Name] = c.Property
	e.Properties = properties
	return e, nil
}

func validate(e Entity, c Change) error {
	switch {
	case c.EntityID != e.ID:
		return fmt.Errorf("%w: got %s, want %s", ErrIDMismatch, c.EntityID, e.ID)
	case c.Name == "":
		return ErrEmptyName
	case c.Property.ObservedAt.IsZero():
		return ErrZeroObservedAt
	case c.Property.Value == Value{}:
		return ErrEmptyValue
	}
	return nil
}
