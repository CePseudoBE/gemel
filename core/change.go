package core

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ErrInvalidChange is the family of errors returned by Apply and ValidateEntity for malformed input.
var ErrInvalidChange = errors.New("invalid change")

var (
	// ErrIDMismatch reports a change whose EntityID differs from the entity's ID.
	ErrIDMismatch = fmt.Errorf("%w: entity id mismatch", ErrInvalidChange)
	// ErrEmptyName reports a change without a property name.
	ErrEmptyName = fmt.Errorf("%w: empty property name", ErrInvalidChange)
	// ErrReservedName reports a property named id, type or @context, which NGSI-LD reserves.
	ErrReservedName = fmt.Errorf("%w: reserved property name", ErrInvalidChange)
	// ErrZeroObservedAt reports a change without an observation time.
	ErrZeroObservedAt = fmt.Errorf("%w: zero observation time", ErrInvalidChange)
	// ErrEmptyValue reports a change without a value.
	ErrEmptyValue = fmt.Errorf("%w: empty value", ErrInvalidChange)
	// ErrNonFiniteValue reports a change whose number is NaN or infinite.
	ErrNonFiniteValue = fmt.Errorf("%w: non-finite value", ErrInvalidChange)
	// ErrObservedAtOutOfRange reports an observation time outside what Unix nanoseconds can hold, about 1678 to 2262.
	ErrObservedAtOutOfRange = fmt.Errorf("%w: observation time out of range", ErrInvalidChange)
	// ErrInvalidName reports a property or relationship name that is not UTF-8, holds a control character or is longer than MaxNameLen bytes.
	ErrInvalidName = fmt.Errorf("%w: invalid name", ErrInvalidChange)
	// ErrInvalidUnit reports a unit that is not UTF-8, holds a control character or is longer than MaxNameLen bytes.
	ErrInvalidUnit = fmt.Errorf("%w: invalid unit", ErrInvalidChange)
	// ErrInvalidText reports a text value that is not valid UTF-8 or is longer than MaxTextLen bytes.
	ErrInvalidText = fmt.Errorf("%w: invalid text", ErrInvalidChange)
	// ErrInvalidRelationship reports a relationship without a target or pointing to its own entity.
	ErrInvalidRelationship = fmt.Errorf("%w: invalid relationship", ErrInvalidChange)
	// ErrNameClash reports a name used by more than one attribute of an entity: a property, a relationship or the GPS location.
	ErrNameClash = fmt.Errorf("%w: name used by two attributes", ErrInvalidChange)
)

// MaxTextLen is the longest text value in bytes.
const MaxTextLen = 4096

// Change is one reading of one property of one entity.
type Change struct {
	EntityID EntityID
	Name     string
	Property Property
}

// Apply returns e with c applied; a change not newer than the current value is ignored.
// The result shares Relationships with e, which Apply never writes.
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
	if c.EntityID != e.ID {
		return fmt.Errorf("%w: got %s, want %s", ErrIDMismatch, c.EntityID, e.ID)
	}
	if err := ValidateChangeName(e, c.Name); err != nil {
		return err
	}
	return ValidateProperty(c.Property)
}

// ValidateChangeName reports whether a change named name could ever apply to e: the name must be a valid
// property name and not be taken by one of e's relationships or by its GPS location.
func ValidateChangeName(e Entity, name string) error {
	if err := ValidatePropertyName(name); err != nil {
		return err
	}
	if _, ok := e.Relationships[name]; ok || locationTaken(e, name) {
		return fmt.Errorf("%w: %q", ErrNameClash, name)
	}
	return nil
}

// ErrFutureObservedAt reports a property observed after the time it was received or loaded.
var ErrFutureObservedAt = fmt.Errorf("%w: observation time in the future", ErrInvalidChange)

// ValidateNotFuture rejects an entity with a property observed after now, which would hide every real reading until then.
func ValidateNotFuture(e Entity, now time.Time) error {
	for name, p := range e.Properties {
		if p.ObservedAt.After(now) {
			return fmt.Errorf("property %q: %w: %s", name, ErrFutureObservedAt, p.ObservedAt.Format(time.RFC3339))
		}
	}
	return nil
}

// Location is the NGSI-LD attribute that carries a GPS place, so an entity with one cannot use it for a property or relationship.
const Location = "location"

func locationTaken(e Entity, name string) bool {
	return name == Location && e.Place.Kind == PlaceGPS
}

// ValidateEntity reports a missing ID or the first invalid property, relationship, place or anchor of e; properties follow the rules Apply uses.
func ValidateEntity(e Entity) error {
	if e.ID == (EntityID{}) {
		return fmt.Errorf("%w: %w: zero value", ErrInvalidChange, ErrInvalidEntityID)
	}
	for name, p := range e.Properties {
		if err := ValidatePropertyName(name); err != nil {
			return fmt.Errorf("property %q: %w", name, err)
		}
		if locationTaken(e, name) {
			return fmt.Errorf("property %q: %w", name, ErrNameClash)
		}
		if err := ValidateProperty(p); err != nil {
			return fmt.Errorf("property %q: %w", name, err)
		}
	}
	for name, target := range e.Relationships {
		if err := validateRelationship(e, name, target); err != nil {
			return fmt.Errorf("relationship %q: %w", name, err)
		}
	}
	if err := ValidatePlace(e.Place); err != nil {
		return fmt.Errorf("place: %w", err)
	}
	if err := ValidateAnchor(e.Anchor); err != nil {
		return fmt.Errorf("anchor: %w", err)
	}
	return nil
}

// MaxNameLen is the longest property, relationship or model node name, and the longest unit, in bytes.
const MaxNameLen = 256

// isCleanName keeps names printable and bounded, since they end up in JSON, logs and file names.
func isCleanName(s string) bool {
	return len(s) <= MaxNameLen && utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl)
}

func validateRelationship(e Entity, name string, target EntityID) error {
	if err := ValidatePropertyName(name); err != nil {
		return err
	}
	if _, ok := e.Properties[name]; ok || locationTaken(e, name) {
		return ErrNameClash
	}
	switch target {
	case EntityID{}:
		return fmt.Errorf("%w: no target", ErrInvalidRelationship)
	case e.ID:
		return fmt.Errorf("%w: points to itself", ErrInvalidRelationship)
	}
	return nil
}

// ValidatePropertyName rejects an empty name, the names NGSI-LD reserves and names that are not clean UTF-8 of at most MaxNameLen bytes.
func ValidatePropertyName(name string) error {
	switch name {
	case "":
		return ErrEmptyName
	case "id", "type", "@context":
		return fmt.Errorf("%w: %q", ErrReservedName, name)
	}
	if !isCleanName(name) {
		return fmt.Errorf("%w: must be UTF-8 without control characters, at most %d bytes", ErrInvalidName, MaxNameLen)
	}
	return nil
}

// ValidateUnit rejects a unit that is not clean UTF-8 of at most MaxNameLen bytes; an empty unit is valid.
func ValidateUnit(unit string) error {
	if !isCleanName(unit) {
		return fmt.Errorf("%w: must be UTF-8 without control characters, at most %d bytes", ErrInvalidUnit, MaxNameLen)
	}
	return nil
}

// ValidateProperty reports whether a store can keep p, with errors wrapping ErrInvalidChange.
func ValidateProperty(p Property) error {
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
	if err := ValidateUnit(p.Unit); err != nil {
		return err
	}
	if text, ok := p.Value.Text(); ok && (len(text) > MaxTextLen || !utf8.ValidString(text)) {
		return fmt.Errorf("%w: not UTF-8 or longer than %d bytes", ErrInvalidText, MaxTextLen)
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

// Revise returns stored with the relationships, place and anchor of edited, and the properties of edited set whatever
// their times; properties that edited does not name are kept.
func Revise(stored, edited Entity) (Entity, error) {
	if stored.ID != edited.ID {
		return Entity{}, fmt.Errorf("%w: got %s, want %s", ErrIDMismatch, edited.ID, stored.ID)
	}
	if len(edited.Properties) > 0 {
		properties := make(map[string]Property, len(stored.Properties)+len(edited.Properties))
		maps.Copy(properties, stored.Properties)
		maps.Copy(properties, edited.Properties)
		stored.Properties = properties
	}
	stored.Relationships, stored.Place, stored.Anchor = edited.Relationships, edited.Place, edited.Anchor
	return stored, ValidateEntity(stored)
}
