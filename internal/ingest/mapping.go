// Package ingest turns sensor messages into entity changes.
package ingest

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/CePseudoBE/gemel/core"
)

// ErrInvalidPayload reports a sensor payload that cannot be mapped to a change.
var ErrInvalidPayload = errors.New("invalid payload")

// ErrObservedAtInFuture reports an observation time too far after the reception time.
var ErrObservedAtInFuture = fmt.Errorf("%w: observation time in the future", ErrInvalidPayload)

const maxClockSkew = 5 * time.Minute

// Mapping turns the payloads of one sensor into changes of one entity property.
type Mapping struct {
	EntityID core.EntityID
	Property string
	Unit     string
}

// Change decodes a payload received at receivedAt into a change of the mapped property.
func (m Mapping) Change(payload []byte, receivedAt time.Time) (core.Change, error) {
	var reading struct {
		Value      *float64   `json:"value"`
		ObservedAt *time.Time `json:"observedAt"`
	}
	if err := json.Unmarshal(payload, &reading); err != nil {
		return core.Change{}, fmt.Errorf("%w: %w", ErrInvalidPayload, err)
	}
	if reading.Value == nil {
		return core.Change{}, fmt.Errorf("%w: missing value", ErrInvalidPayload)
	}
	observedAt := receivedAt
	if reading.ObservedAt != nil {
		observedAt = *reading.ObservedAt
	}
	if observedAt.After(receivedAt.Add(maxClockSkew)) {
		return core.Change{}, fmt.Errorf("%w: %s is after %s", ErrObservedAtInFuture, observedAt, receivedAt)
	}
	// A future time would make late-data ordering drop genuine readings until that time passes.
	if observedAt.After(receivedAt) {
		observedAt = receivedAt
	}
	return core.Change{
		EntityID: m.EntityID,
		Name:     m.Property,
		Property: core.Property{Value: core.NumberValue(*reading.Value), Unit: m.Unit, ObservedAt: observedAt},
	}, nil
}
