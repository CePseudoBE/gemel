// Package bustest is the contract suite every event bus adapter must pass.
package bustest

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/bus"
	"github.com/CePseudoBE/gemel/core"
)

const (
	deadline = 10 * time.Second
	// maxUnread is more events than any bus should keep for a subscriber that does not read.
	maxUnread = 100_000
)

type contract struct {
	newBus func(t *testing.T) bus.EventBus
}

// RunEventBus checks that the buses built by newBus follow the EventBus contract.
func RunEventBus(t *testing.T, newBus func(t *testing.T) bus.EventBus) {
	t.Helper()
	c := contract{newBus: newBus}
	t.Run("every subscriber gets every event in order", c.everySubscriber)
	t.Run("publish without subscribers", c.noSubscribers)
	t.Run("cancelled subscriber", c.cancelled)
	t.Run("slow subscriber is closed, others go on", c.slowSubscriber)
	t.Run("concurrent calls", c.concurrentCalls)
}

func (c contract) everySubscriber(t *testing.T) {
	b := c.newBus(t)
	first, second := mustSubscribe(t.Context(), t, b), mustSubscribe(t.Context(), t, b)
	mustPublish(t, b, event(t, 1))
	derived := event(t, 2)
	derived.Derived = true
	mustPublish(t, b, derived)
	for _, events := range []<-chan bus.Event{first, second} {
		if got := mustReceive(t, events); value(got) != 1 || got.Derived {
			t.Errorf("first event = %+v, want value 1, not derived", got)
		}
		if got := mustReceive(t, events); value(got) != 2 || !got.Derived {
			t.Errorf("second event = %+v, want value 2, derived", got)
		}
	}
}

func (c contract) noSubscribers(t *testing.T) {
	b := c.newBus(t)
	mustPublish(t, b, event(t, 1))
	events := mustSubscribe(t.Context(), t, b)
	mustPublish(t, b, event(t, 2))
	if got := value(mustReceive(t, events)); got != 2 {
		t.Errorf("first event = %v, want the one published after Subscribe", got)
	}
}

func (c contract) cancelled(t *testing.T) {
	b := c.newBus(t)
	ctx, cancel := context.WithCancel(t.Context())
	events := mustSubscribe(ctx, t, b)
	cancel()
	requireClosed(t, events)
	mustPublish(t, b, event(t, 1))
}

func (c contract) slowSubscriber(t *testing.T) {
	b := c.newBus(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	slow, quick := mustSubscribe(ctx, t, b), mustSubscribe(t.Context(), t, b)
	for i := range maxUnread {
		mustPublish(t, b, event(t, float64(i)))
		if got := value(mustReceive(t, quick)); got != float64(i) {
			t.Fatalf("event for the quick subscriber = %v, want %d", got, i)
		}
	}
	received := 0
	for e := range slow {
		if got := value(e); got != float64(received) {
			t.Fatalf("event %d for the slow subscriber = %v, want no gap", received, got)
		}
		received++
	}
	if received == maxUnread {
		t.Errorf("all %d events were kept, want a bound", maxUnread)
	}
	cancel()
	mustPublish(t, b, event(t, 1))
}

func (c contract) concurrentCalls(t *testing.T) {
	b := c.newBus(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			events, err := b.Subscribe(ctx)
			if err != nil {
				t.Errorf("Subscribe() error = %v", err)
				return
			}
			for range 100 {
				if err := b.Publish(t.Context(), bus.Event{}); err != nil {
					t.Errorf("Publish() error = %v", err)
				}
				select {
				case <-events:
				case <-time.After(deadline):
					t.Error("no event before the deadline")
					return
				}
			}
		})
	}
	wg.Wait()
}

func event(t *testing.T, number float64) bus.Event {
	t.Helper()
	id, err := core.ParseEntityID("urn:ngsi-ld:Room:K2.05")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	property := core.Property{Value: core.NumberValue(number), ObservedAt: at}
	return bus.Event{Changes: []core.Change{{EntityID: id, Name: "co2", Property: property}}}
}

func value(e bus.Event) float64 {
	number, _ := e.Changes[0].Property.Value.Number()
	return number
}

func mustSubscribe(ctx context.Context, t *testing.T, b bus.EventBus) <-chan bus.Event {
	t.Helper()
	events, err := b.Subscribe(ctx)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	return events
}

func mustPublish(t *testing.T, b bus.EventBus, e bus.Event) {
	t.Helper()
	if err := b.Publish(t.Context(), e); err != nil {
		t.Fatalf("Publish() error = %v", err)
	}
}

func mustReceive(t *testing.T, events <-chan bus.Event) bus.Event {
	t.Helper()
	select {
	case e, ok := <-events:
		if !ok {
			t.Fatal("the channel is closed")
		}
		return e
	case <-time.After(deadline):
		t.Fatal("no event before the deadline")
	}
	return bus.Event{}
}

func requireClosed(t *testing.T, events <-chan bus.Event) {
	t.Helper()
	select {
	case _, ok := <-events:
		if ok {
			t.Fatal("received an event, want a closed channel")
		}
	case <-time.After(deadline):
		t.Fatal("the channel is still open")
	}
}
