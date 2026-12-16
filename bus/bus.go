// Package bus defines the port that announces stored changes to harvesters, streams and subscriptions.
package bus

import (
	"context"

	"github.com/CePseudoBE/gemel/core"
)

// Event is one batch of changes that the store has kept; receivers share Changes and must not modify it.
// Redelivered and late readings are announced too, so a change is not always the current value.
type Event struct {
	Changes []core.Change
	// Derived marks values written by a harvester, which harvesters must not react to.
	Derived bool
}

// EventBus hands every published event to every subscriber.
type EventBus interface {
	// Publish never waits for subscribers.
	Publish(ctx context.Context, event Event) error
	// Subscribe returns the events published from now on, in order. The channel is closed when ctx is done,
	// or when the subscriber reads so slowly that it would miss an event.
	Subscribe(ctx context.Context) (<-chan Event, error)
}
