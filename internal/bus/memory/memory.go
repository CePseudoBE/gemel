// Package memory is an EventBus inside one process.
package memory

import (
	"context"
	"sync"

	"github.com/CePseudoBE/gemel/bus"
)

// maxWaiting is how many events a subscriber may leave unread.
const maxWaiting = 1024

// Bus is an EventBus kept in memory; it is safe for concurrent use.
type Bus struct {
	mu sync.Mutex
	// subscribers maps each channel to the function that stops waiting for the end of its context.
	subscribers map[chan bus.Event]func() bool
}

// New returns a Bus without subscribers.
func New() *Bus {
	return &Bus{subscribers: make(map[chan bus.Event]func() bool)}
}

// Publish hands event to every subscriber and drops those that are too far behind.
func (b *Bus) Publish(_ context.Context, event bus.Event) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for events := range b.subscribers {
		select {
		case events <- event:
		default:
			b.remove(events)
		}
	}
	return nil
}

// Subscribe returns a channel of the events published until ctx is done.
func (b *Bus) Subscribe(ctx context.Context) (<-chan bus.Event, error) {
	events := make(chan bus.Event, maxWaiting)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.subscribers[events] = context.AfterFunc(ctx, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.remove(events)
	})
	return events, nil
}

// remove needs b.mu, and does nothing for a subscriber already removed.
func (b *Bus) remove(events chan bus.Event) {
	if stop, ok := b.subscribers[events]; ok {
		stop()
		delete(b.subscribers, events)
		close(events)
	}
}
