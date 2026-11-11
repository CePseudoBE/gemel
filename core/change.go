package core

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"time"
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
	// ErrNonFiniteValue reports a change whose number is NaN or infinite.
	ErrNonFiniteValue = fmt.Errorf("%w: non-finite value", ErrInvalidChange)
	// ErrObservedAtOutOfRange reports an observation time outside what Unix nanoseconds can hold, about 1678 to 2262.
	ErrObservedAtOutOfRange = fmt.Errorf("%w: observation time out of range", ErrInvalidChange)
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
	}
	return validateProperty(c.Property)
}

// ValidateEntity reports the first invalid property of e with the same rules Apply uses for a change.
func ValidateEntity(e Entity) error {
	for name, p := range e.Properties {
		if name == "" {
			return ErrEmptyName
		}
		if err := validateProperty(p); err != nil {
			return fmt.Errorf("property %q: %w", name, err)
		}
	}
	return nil
}

func validateProperty(p Property) error {
	switch {
	case p.ObservedAt.IsZero():
		return ErrZeroObservedAt
	case p.Value == Value{}:
		return ErrEmptyValue
	case !fitsUnixNano(p.ObservedAt):
		return fmt.Errorf("%w: %s", ErrObservedAtOutOfRange, p.ObservedAt)
	case !isFinite(p.Value):
		return ErrNonFiniteValue
	}
	return nil
}

func fitsUnixNano(t time.Time) bool {
	return time.Unix(0, t.UnixNano()).Equal(t)
}

func isFinite(v Value) bool {
	n, ok := v.Number()
	return !ok || !math.IsNaN(n) && !math.IsInf(n, 0)
}
