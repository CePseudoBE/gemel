// Package process runs harvesters, which derive new values from stored changes.
package process

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/CePseudoBE/gemel/bus"
	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

// timeout bounds each call of a harvester and each write of what it returned.
const timeout = 5 * time.Second

// GetFunc reads an entity with its current values.
type GetFunc = func(context.Context, core.EntityID) (core.Entity, error)

// HarvestFunc returns the changes that one stored change causes.
type HarvestFunc func(ctx context.Context, change core.Change, get GetFunc) ([]core.Change, error)

// Config holds what one harvester needs to run; every field is required.
type Config struct {
	Name    string
	Harvest HarvestFunc
	Events  bus.EventBus
	// Store must not publish on Events itself: the harvester publishes its values marked as derived.
	Store   store.EntityStore
	History store.HistoryStore
	Now     func() time.Time
	Logger  *slog.Logger
}

// Subscribe starts listening at once and returns the function that runs the harvester until ctx is done.
func Subscribe(ctx context.Context, cfg Config) (func() error, error) {
	cfg.Logger = cfg.Logger.With("harvester", cfg.Name)
	handle := func(ctx context.Context, event bus.Event) {
		if !event.Derived {
			cfg.handle(ctx, event.Changes)
		}
	}
	missed := func(ctx context.Context) {
		cfg.Logger.ErrorContext(ctx, "harvester is too slow and missed changes")
	}
	return bus.Listen(ctx, cfg.Events, handle, missed)
}

func (cfg Config) handle(ctx context.Context, changes []core.Change) {
	var derived []core.Change
	for _, change := range changes {
		caused, err := cfg.harvest(ctx, change)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			cfg.Logger.ErrorContext(ctx, "harvest", "entity", change.EntityID.String(), "property", change.Name, "err", err)
			continue
		}
		derived = append(derived, caused...)
	}
	if len(derived) == 0 {
		return
	}
	err := cfg.write(ctx, derived)
	if len(derived) > 1 && (errors.Is(err, core.ErrInvalidChange) || errors.Is(err, store.ErrNotFound)) {
		// The stores take all or none, so one bad value must not take the others down.
		for _, change := range derived {
			cfg.logFailure(ctx, cfg.write(ctx, []core.Change{change}))
		}
		return
	}
	cfg.logFailure(ctx, err)
}

func (cfg Config) logFailure(ctx context.Context, err error) {
	if err != nil && ctx.Err() == nil {
		cfg.Logger.ErrorContext(ctx, "store derived values", "err", err)
	}
}

func (cfg Config) harvest(ctx context.Context, change core.Change) (caused []core.Change, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("harvester panicked: %v", r)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return cfg.Harvest(ctx, change, cfg.Store.Get)
}

func (cfg Config) write(ctx context.Context, derived []core.Change) error {
	now := cfg.Now()
	for _, change := range derived {
		if change.Property.ObservedAt.After(now) {
			return fmt.Errorf("%s.%s: %w", change.EntityID, change.Name, core.ErrFutureObservedAt)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := cfg.History.Append(ctx, derived); err != nil {
		return fmt.Errorf("append to history: %w", err)
	}
	if err := cfg.Store.Apply(ctx, derived); err != nil {
		return fmt.Errorf("apply: %w", err)
	}
	if err := cfg.Events.Publish(ctx, bus.Event{Changes: derived, Derived: true}); err != nil {
		cfg.Logger.ErrorContext(ctx, "publish derived values", "err", err)
	}
	return nil
}
