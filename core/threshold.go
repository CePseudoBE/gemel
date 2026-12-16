package core

import (
	"errors"
	"fmt"
)

// ErrInvalidThreshold reports a threshold that could never work.
var ErrInvalidThreshold = errors.New("invalid threshold")

// Threshold derives a true or false property from each number of another property of the same entity.
type Threshold struct {
	// Name is the property to write: true while the value is above Above or below Below.
	Name string
	// Property is the property to watch; values that are not numbers are ignored.
	Property string
	// Type limits the threshold to entities of one type; empty means every type.
	Type string
	// Above and Below are the limits, themselves still in range; set at least one, with Below under Above.
	Above, Below *float64
}

// ValidateThreshold rejects bad names and types, and limits that are missing, not finite or the wrong way round.
func ValidateThreshold(t Threshold) error {
	if err := errors.Join(ValidatePropertyName(t.Name), ValidatePropertyName(t.Property)); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidThreshold, err)
	}
	if id, err := ParseEntityID(entityIDPrefix + t.Type + ":x"); t.Type != "" && (err != nil || id.Type() != t.Type) {
		return fmt.Errorf("%w: invalid entity type %q", ErrInvalidThreshold, t.Type)
	}
	switch {
	case t.Name == t.Property:
		return fmt.Errorf("%w: %q would overwrite the property it watches", ErrInvalidThreshold, t.Name)
	case t.Above == nil && t.Below == nil:
		return fmt.Errorf("%w: %q needs a limit above or below", ErrInvalidThreshold, t.Name)
	case t.Above != nil && !allFinite(*t.Above), t.Below != nil && !allFinite(*t.Below):
		return fmt.Errorf("%w: %q has a limit that is not finite", ErrInvalidThreshold, t.Name)
	case t.Above != nil && t.Below != nil && *t.Below >= *t.Above:
		return fmt.Errorf("%w: %q leaves no value in range: below must be under above", ErrInvalidThreshold, t.Name)
	}
	return nil
}

// AppliesTo reports whether t reads and writes entities of the type typ.
func (t Threshold) AppliesTo(typ string) bool {
	return t.Type == "" || t.Type == typ
}

// Overlaps reports whether some entity type is covered by both t and other.
func (t Threshold) Overlaps(other Threshold) bool {
	return other.Type == "" || t.AppliesTo(other.Type)
}

// Check returns the change that c causes, observed at the same time, or false when t does not watch c.
func (t Threshold) Check(c Change) (Change, bool) {
	number, ok := c.Property.Value.Number()
	if !ok || c.Name != t.Property || !t.AppliesTo(c.EntityID.Type()) {
		return Change{}, false
	}
	outside := t.Above != nil && number > *t.Above || t.Below != nil && number < *t.Below
	return Change{
		EntityID: c.EntityID,
		Name:     t.Name,
		Property: Property{Value: BoolValue(outside), ObservedAt: c.Property.ObservedAt},
	}, true
}
