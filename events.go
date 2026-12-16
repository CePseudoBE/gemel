package gemel

import (
	"context"
	"log/slog"

	"github.com/CePseudoBE/gemel/bus"
	"github.com/CePseudoBE/gemel/core"
)

// publishingStore announces every batch once it is stored, so that all inputs reach the same subscribers.
type publishingStore struct {
	closableStore
	events bus.EventBus
	logger *slog.Logger
}

// Apply reports only store errors: the batch is kept even when nobody can be told about it.
func (s publishingStore) Apply(ctx context.Context, changes []core.Change) error {
	if err := s.closableStore.Apply(ctx, changes); err != nil {
		return err
	}
	if len(changes) == 0 {
		return nil
	}
	if err := s.events.Publish(ctx, bus.Event{Changes: changes}); err != nil {
		s.logger.ErrorContext(ctx, "publish changes", "err", err)
	}
	return nil
}
