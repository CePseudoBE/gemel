package ingest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

const (
	firstCollectorBackoff = time.Second
	// maxCollectorBackoff caps the pause before restarting a collector that keeps failing.
	maxCollectorBackoff = time.Minute
)

// EmitFunc stores changes, history first, and returns the store error so the collector can retry.
type EmitFunc = func(ctx context.Context, changes []core.Change) error

// CollectFunc runs a custom collector until ctx is cancelled, storing what it reads through emit.
type CollectFunc func(ctx context.Context, emit EmitFunc) error

// CollectorConfig holds what RunCollector needs to run one custom collector.
type CollectorConfig struct {
	Name    string
	Collect CollectFunc
	Store   store.EntityStore
	History store.HistoryStore
	Now     func() time.Time
	// After waits before a restart; nil means time.After.
	After  func(d time.Duration) <-chan time.Time
	Logger *slog.Logger
	// ApplyTimeout bounds the history and store writes of each emit; zero means 5 seconds.
	ApplyTimeout time.Duration
	// Status is updated after each emit and crash; nil means not tracked.
	Status *Status
}

func (cfg CollectorConfig) validate() error {
	switch {
	case cfg.Name == "":
		return fmt.Errorf("%w: collector with no name", ErrInvalidConfig)
	case cfg.Collect == nil:
		return fmt.Errorf("%w: collector %q has no collect function", ErrInvalidConfig, cfg.Name)
	case cfg.Store == nil:
		return fmt.Errorf("%w: no store", ErrInvalidConfig)
	case cfg.History == nil:
		return fmt.Errorf("%w: no history store", ErrInvalidConfig)
	case cfg.Now == nil:
		return fmt.Errorf("%w: no clock", ErrInvalidConfig)
	case cfg.Logger == nil:
		return fmt.Errorf("%w: no logger", ErrInvalidConfig)
	case cfg.ApplyTimeout < 0:
		return fmt.Errorf("%w: negative apply timeout", ErrInvalidConfig)
	}
	return nil
}

// RunCollector runs cfg.Collect and restarts it with a growing pause whenever it returns or panics, until ctx is cancelled.
func RunCollector(ctx context.Context, cfg CollectorConfig) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	if cfg.ApplyTimeout == 0 {
		cfg.ApplyTimeout = defaultApplyTimeout
	}
	if cfg.After == nil {
		cfg.After = time.After
	}
	logger := cfg.Logger.With("collector", cfg.Name)
	emit := func(ctx context.Context, changes []core.Change) error { return emitChanges(ctx, cfg, changes) }
	backoff := firstCollectorBackoff
	for {
		started := cfg.Now()
		if err := collectSafely(ctx, cfg.Collect, emit); ctx.Err() == nil {
			// A long healthy run means the next failure is a new problem, not the same one.
			if cfg.Now().Sub(started) > maxCollectorBackoff {
				backoff = firstCollectorBackoff
			}
			logger.ErrorContext(ctx, "collector stopped, restarting", "err", err, "after", backoff)
			// Collector errors are free text from custom code, so the public status gets a fixed message.
			cfg.Status.recordFailure(0, errors.New("collector stopped and restarts; see the logs"), cfg.Now())
		}
		select {
		case <-ctx.Done():
			return nil
		case <-cfg.After(backoff):
		}
		backoff = min(2*backoff, maxCollectorBackoff)
	}
}

func collectSafely(ctx context.Context, collect CollectFunc, emit EmitFunc) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("collector panicked: %v", r)
		}
	}()
	if err := collect(ctx, emit); err != nil {
		return err
	}
	return errors.New("collector returned before shutdown")
}

func emitChanges(ctx context.Context, cfg CollectorConfig, changes []core.Change) error {
	now := cfg.Now()
	checked := make([]core.Change, len(changes))
	for i, change := range changes {
		observedAt, err := notInFuture(change.Property.ObservedAt, now)
		if err != nil {
			err = fmt.Errorf("%s.%s: %w", change.EntityID, change.Name, err)
			cfg.Status.recordFailure(len(changes), err, now)
			return err
		}
		change.Property.ObservedAt = observedAt
		checked[i] = change
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.ApplyTimeout)
	defer cancel()
	err := appendThenApply(ctx, Config{Store: cfg.Store, History: cfg.History}, checked)
	switch {
	case err == nil:
		cfg.Status.recordStored(len(checked), now)
	case errors.Is(err, core.ErrInvalidChange), errors.Is(err, store.ErrNotFound):
		cfg.Status.recordFailure(len(checked), err, now)
	default:
		cfg.Status.recordFailure(0, err, now)
	}
	return err
}
