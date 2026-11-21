package ingest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/CePseudoBE/gemel/core"
)

const (
	maxPathSegments = 16
	maxPathBytes    = 256
	// maxUnixSeconds only keeps the float-to-int64 conversion from overflowing; core.ValidateProperty checks the real range.
	maxUnixSeconds = math.MaxInt64 / 1e9
)

// Kind is the type of value a reading extracts; the zero Kind is KindNumber.
type Kind string

// Value kinds a reading can extract.
const (
	KindNumber Kind = "number"
	KindText   Kind = "text"
	KindBool   Kind = "bool"
)

// Path locates a value in a JSON document by object keys and array indexes.
type Path []string

// ParsePath parses a dotted path such as "current.temperature_2m" or "items.0.value".
func ParsePath(s string) (Path, error) {
	if s == "" || len(s) > maxPathBytes {
		return nil, fmt.Errorf("%w: path must be 1 to %d bytes", ErrInvalidConfig, maxPathBytes)
	}
	if strings.ContainsFunc(s, unicode.IsControl) {
		return nil, fmt.Errorf("%w: path %q has a control character", ErrInvalidConfig, s)
	}
	segments := strings.Split(s, ".")
	if len(segments) > maxPathSegments {
		return nil, fmt.Errorf("%w: path %q has more than %d segments", ErrInvalidConfig, s, maxPathSegments)
	}
	for _, segment := range segments {
		if segment == "" {
			return nil, fmt.Errorf("%w: path %q has an empty segment", ErrInvalidConfig, s)
		}
	}
	return Path(segments), nil
}

func (p Path) lookup(doc any) (any, error) {
	node := doc
	for _, segment := range p {
		switch n := node.(type) {
		case map[string]any:
			child, ok := n[segment]
			if !ok {
				return nil, fmt.Errorf("%w: no key %q in %q", ErrInvalidPayload, segment, p)
			}
			node = child
		case []any:
			index, err := strconv.Atoi(segment)
			if err != nil || index < 0 || index >= len(n) || strconv.Itoa(index) != segment {
				return nil, fmt.Errorf("%w: no index %q in %q", ErrInvalidPayload, segment, p)
			}
			node = n[index]
		default:
			return nil, fmt.Errorf("%w: %q goes through a value that is not an object or array", ErrInvalidPayload, p)
		}
	}
	return node, nil
}

// String returns the dotted form of p.
func (p Path) String() string {
	return strings.Join(p, ".")
}

// DecodePayload decodes one JSON document, keeping numbers exact until a reading converts them.
func DecodePayload(payload []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.UseNumber()
	var doc any
	if err := decoder.Decode(&doc); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidPayload, err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: data after the JSON document", ErrInvalidPayload)
	}
	return doc, nil
}

// Reading maps one value of a JSON payload to one entity property.
type Reading struct {
	EntityID core.EntityID
	Property string
	Unit     string
	Kind     Kind
	Value    Path
	// ObservedAt locates an RFC 3339 string or Unix seconds; nil means the receive time.
	ObservedAt Path
}

// Change extracts the reading from doc, a payload decoded by DecodePayload and received at receivedAt.
func (r Reading) Change(doc any, receivedAt time.Time) (core.Change, error) {
	raw, err := r.Value.lookup(doc)
	if err != nil {
		return core.Change{}, err
	}
	value, err := r.value(raw)
	if err != nil {
		return core.Change{}, err
	}
	observedAt := receivedAt
	if r.ObservedAt != nil {
		if observedAt, err = r.observedAt(doc); err != nil {
			return core.Change{}, err
		}
	}
	observedAt, err = notInFuture(observedAt, receivedAt)
	if err != nil {
		return core.Change{}, err
	}
	property := core.Property{Value: value, Unit: r.Unit, ObservedAt: observedAt}
	if err := core.ValidateProperty(property); err != nil {
		return core.Change{}, fmt.Errorf("%w: %q: %w", ErrInvalidPayload, r.Value, err)
	}
	return core.Change{EntityID: r.EntityID, Name: r.Property, Property: property}, nil
}

func (r Reading) value(raw any) (core.Value, error) {
	switch r.kind() {
	case KindText:
		if s, ok := raw.(string); ok {
			return core.TextValue(s), nil
		}
	case KindBool:
		if b, ok := raw.(bool); ok {
			return core.BoolValue(b), nil
		}
	case KindNumber:
		if n, ok := raw.(json.Number); ok {
			f, err := n.Float64()
			if err != nil {
				return core.Value{}, fmt.Errorf("%w: %q is out of the float range", ErrInvalidPayload, r.Value)
			}
			return core.NumberValue(f), nil
		}
	}
	return core.Value{}, fmt.Errorf("%w: %q is not a %s", ErrInvalidPayload, r.Value, r.kind())
}

func (r Reading) kind() Kind {
	if r.Kind == "" {
		return KindNumber
	}
	return r.Kind
}

func (r Reading) observedAt(doc any) (time.Time, error) {
	raw, err := r.ObservedAt.lookup(doc)
	if err != nil {
		return time.Time{}, err
	}
	switch v := raw.(type) {
	case string:
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			return time.Time{}, fmt.Errorf("%w: %q is not an RFC 3339 time", ErrInvalidPayload, r.ObservedAt)
		}
		return t, nil
	case json.Number:
		seconds, err := v.Float64()
		if err != nil || math.Abs(seconds) > maxUnixSeconds {
			return time.Time{}, fmt.Errorf("%w: %q is out of range", ErrInvalidPayload, r.ObservedAt)
		}
		whole, fraction := math.Modf(seconds)
		return time.Unix(int64(whole), int64(math.Round(fraction*1e9))).UTC(), nil
	}
	return time.Time{}, fmt.Errorf("%w: %q is not a time", ErrInvalidPayload, r.ObservedAt)
}

// A future time would make late-data ordering drop genuine readings until that time passes.
func notInFuture(observedAt, receivedAt time.Time) (time.Time, error) {
	if observedAt.After(receivedAt.Add(maxClockSkew)) {
		return time.Time{}, fmt.Errorf("%w: %s is after %s", ErrObservedAtInFuture, observedAt, receivedAt)
	}
	if observedAt.After(receivedAt) {
		return receivedAt, nil
	}
	return observedAt, nil
}

// Source turns each payload of one topic or endpoint into changes of several properties;
// the changes of one payload are stored together, so a change the store rejects drops the whole payload.
type Source struct {
	Readings []Reading
	// Each, when set instead of Readings, takes entities and properties from the payload itself.
	Each *Each
}

// Validate reports a source whose readings could never be stored, wrapping ErrInvalidConfig.
func (s Source) Validate() error {
	if s.Each != nil {
		if len(s.Readings) > 0 {
			return fmt.Errorf("%w: source with both readings and each", ErrInvalidConfig)
		}
		return s.Each.validate()
	}
	if len(s.Readings) == 0 {
		return fmt.Errorf("%w: source with no readings", ErrInvalidConfig)
	}
	seen := make(map[string]bool, len(s.Readings))
	for _, r := range s.Readings {
		key := r.EntityID.String() + "." + r.Property
		if err := errors.Join(core.ValidatePropertyName(r.Property), core.ValidateUnit(r.Unit)); err != nil {
			return fmt.Errorf("%w: reading %s: %w", ErrInvalidConfig, key, err)
		}
		switch {
		case r.EntityID == core.EntityID{}:
			return fmt.Errorf("%w: reading %s has no entity", ErrInvalidConfig, key)
		case r.Value == nil:
			return fmt.Errorf("%w: reading %s has no value path", ErrInvalidConfig, key)
		case !slices.Contains([]Kind{"", KindNumber, KindText, KindBool}, r.Kind):
			return fmt.Errorf("%w: reading %s has unknown type %q", ErrInvalidConfig, key, r.Kind)
		case r.kind() != KindNumber && r.Unit != "":
			return fmt.Errorf("%w: reading %s has a unit but holds a %s", ErrInvalidConfig, key, r.kind())
		case seen[key]:
			return fmt.Errorf("%w: reading %s appears twice", ErrInvalidConfig, key)
		}
		seen[key] = true
	}
	return nil
}

// Changes decodes payload once and extracts every reading; a reading that fails is left out and returned as an error.
func (s Source) Changes(payload []byte, receivedAt time.Time) ([]core.Change, []error) {
	doc, err := DecodePayload(payload)
	if err != nil {
		return nil, []error{err}
	}
	if s.Each != nil {
		return s.Each.changes(doc, receivedAt)
	}
	changes := make([]core.Change, 0, len(s.Readings))
	var errs []error
	for _, reading := range s.Readings {
		change, err := reading.Change(doc, receivedAt)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s.%s: %w", reading.EntityID, reading.Property, err))
			continue
		}
		changes = append(changes, change)
	}
	return changes, errs
}
