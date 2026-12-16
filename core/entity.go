package core

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

const entityIDPrefix = "urn:ngsi-ld:"

// ErrInvalidEntityID reports an entity ID that is not of the form urn:ngsi-ld:<Type>:<id>.
var ErrInvalidEntityID = errors.New("invalid entity ID")

// EntityID identifies an entity; build one with ParseEntityID or UnmarshalText.
type EntityID struct {
	typ   string
	local string
}

// ParseEntityID parses an ID of the form urn:ngsi-ld:<Type>:<id>.
func ParseEntityID(s string) (EntityID, error) {
	if strings.ContainsFunc(s, isNotURNChar) {
		return EntityID{}, fmt.Errorf("%w: %q contains invalid characters", ErrInvalidEntityID, s)
	}
	if len(s) < len(entityIDPrefix) || !strings.EqualFold(s[:len(entityIDPrefix)], entityIDPrefix) {
		return EntityID{}, fmt.Errorf("%w: %q lacks the %s prefix", ErrInvalidEntityID, s, entityIDPrefix)
	}
	typ, local, _ := strings.Cut(s[len(entityIDPrefix):], ":")
	if typ == "" || local == "" {
		return EntityID{}, fmt.Errorf("%w: %q needs a type and an id", ErrInvalidEntityID, s)
	}
	return EntityID{typ: typ, local: local}, nil
}

// isNotURNChar allows the RFC 8141 name characters except "%", since percent-encoding is not decoded.
func isNotURNChar(r rune) bool {
	isAlphaNum := 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9'
	return !isAlphaNum && !strings.ContainsRune("-._~!$&'()*+,;=:@/", r)
}

func isEntityType(s string) bool {
	id, err := ParseEntityID(entityIDPrefix + s + ":x")
	return err == nil && id.typ == s
}

// Type returns the entity type encoded in the ID.
func (id EntityID) Type() string {
	return id.typ
}

// String returns the ID with a lowercase urn:ngsi-ld: prefix.
func (id EntityID) String() string {
	return entityIDPrefix + id.typ + ":" + id.local
}

// MarshalText encodes the ID as its string form and rejects the zero ID.
func (id EntityID) MarshalText() ([]byte, error) {
	if id == (EntityID{}) {
		return nil, fmt.Errorf("%w: zero value", ErrInvalidEntityID)
	}
	return []byte(id.String()), nil
}

// UnmarshalText parses the ID with ParseEntityID.
func (id *EntityID) UnmarshalText(text []byte) error {
	parsed, err := ParseEntityID(string(text))
	if err != nil {
		return err
	}
	*id = parsed
	return nil
}

// IsPartOf is the relationship that builds the spatial hierarchy: site, building, floor, room, device.
const IsPartOf = "isPartOf"

// Entity is a real thing with a stable ID, its current properties, its relationships to other entities and its place.
type Entity struct {
	ID            EntityID
	Properties    map[string]Property
	Relationships map[string]EntityID
	// Place is where the entity is; the zero Place means none.
	Place Place
	// Anchor places the local positions of the entity's descendants; the zero Anchor means none.
	Anchor Anchor
}

// Property is a value on an entity with its unit and observation time.
type Property struct {
	Value      Value
	Unit       string
	ObservedAt time.Time
}
