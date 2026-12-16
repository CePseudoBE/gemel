package bus

import (
	"context"
	"fmt"
)

// Listen subscribes at once, so that nothing published after it is missed, and returns the function that passes each
// event to handle until its context is done. It subscribes again after falling too far behind, which missed reports.
func Listen(ctx context.Context, b EventBus, handle func(context.Context, Event), missed func(context.Context)) (func(context.Context) error, error) {
	events, err := b.Subscribe(ctx)
	if err != nil {
		return nil, fmt.Errorf("subscribe to changes: %w", err)
	}
	return func(ctx context.Context) error {
		for {
			handleAll(ctx, events, handle)
			select {
			case <-ctx.Done():
				return nil
			default:
			}
			missed(ctx)
			next, err := b.Subscribe(ctx)
			if err != nil {
				return fmt.Errorf("subscribe to changes: %w", err)
			}
			events = next
		}
	}, nil
}

func handleAll(ctx context.Context, events <-chan Event, handle func(context.Context, Event)) {
	for event := range events {
		if ctx.Err() != nil {
			return
		}
		handle(ctx, event)
	}
}
