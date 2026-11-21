package ingest_test

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/ingest"
)

type collectorHarness struct {
	store *fakeStore
	log   *recorder
	ticks chan time.Time
	waits chan time.Duration
}

func newCollectorHarness() *collectorHarness {
	return &collectorHarness{store: newFakeStore(), log: newRecorder(), ticks: make(chan time.Time), waits: make(chan time.Duration, 16)}
}

func (h *collectorHarness) config(collect ingest.CollectFunc) ingest.CollectorConfig {
	return ingest.CollectorConfig{
		Name:    "meter",
		Collect: collect,
		Store:   h.store,
		History: &fakeHistory{},
		Now:     func() time.Time { return fixedNow },
		After: func(d time.Duration) <-chan time.Time {
			h.waits <- d
			return h.ticks
		},
		Logger: slog.New(h.log),
	}
}

func (h *collectorHarness) nextWait(t *testing.T) time.Duration {
	t.Helper()
	select {
	case d := <-h.waits:
		return d
	case <-time.After(testDeadline):
		t.Fatal("timed out waiting for a restart backoff")
		return 0
	}
}

func (h *collectorHarness) tick(t *testing.T) {
	t.Helper()
	select {
	case h.ticks <- fixedNow:
	case <-time.After(testDeadline):
		t.Fatal("timed out sending a tick")
	}
}

func startCollector(t *testing.T, cfg ingest.CollectorConfig) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ingest.RunCollector(ctx, cfg) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("RunCollector() after cancel = %v, want nil", err)
			}
		case <-time.After(testDeadline):
			t.Error("RunCollector did not return after ctx cancellation")
		}
	})
}

func reading(t *testing.T, value float64, at time.Time) core.Change {
	t.Helper()
	return core.Change{
		EntityID: mustParseID(t, "urn:ngsi-ld:Room:K2.05"),
		Name:     "power",
		Property: core.Property{Value: core.NumberValue(value), Unit: "KWT", ObservedAt: at},
	}
}

func TestRunCollectorStoresWhatTheCollectorEmits(t *testing.T) {
	h := newCollectorHarness()
	calls := &callLog{}
	h.store.log = calls
	cfg := h.config(func(ctx context.Context, emit ingest.EmitFunc) error {
		if err := emit(ctx, []core.Change{reading(t, 1, fixedNow)}); err != nil {
			return err
		}
		<-ctx.Done()
		return nil
	})
	cfg.History = &fakeHistory{log: calls}
	startCollector(t, cfg)

	if value, _ := h.store.next(t).Property.Value.Number(); value != 1 {
		t.Errorf("value = %v, want 1", value)
	}
	if got := calls.get(); len(got) != 2 || got[0] != "append 1" || got[1] != "apply 1" {
		t.Errorf("calls = %v, want history before the store", got)
	}
}

func TestRunCollectorRestartsAFailingCollectorWithBackoff(t *testing.T) {
	h := newCollectorHarness()
	var runs atomic.Int32
	startCollector(t, h.config(func(ctx context.Context, emit ingest.EmitFunc) error {
		if runs.Add(1) <= 2 {
			return errors.New("sensor offline")
		}
		if err := emit(ctx, []core.Change{reading(t, 3, fixedNow)}); err != nil {
			return err
		}
		<-ctx.Done()
		return nil
	}))

	first := h.nextWait(t)
	h.tick(t)
	second := h.nextWait(t)
	h.tick(t)

	if value, _ := h.store.next(t).Property.Value.Number(); value != 3 {
		t.Errorf("value after two restarts = %v, want 3", value)
	}
	if first != time.Second || second != 2*time.Second {
		t.Errorf("backoffs = %s then %s, want 1s then 2s", first, second)
	}
	if !h.log.hasLevel(slog.LevelError) {
		t.Error("no error logged for the failing collector")
	}
}

func TestRunCollectorCapsTheBackoff(t *testing.T) {
	h := newCollectorHarness()
	startCollector(t, h.config(func(context.Context, ingest.EmitFunc) error { return errors.New("down") }))

	var last time.Duration
	for range 12 {
		last = h.nextWait(t)
		h.tick(t)
	}
	if last != time.Minute {
		t.Errorf("backoff after 12 failures = %s, want the 1m cap", last)
	}
}

func TestRunCollectorResetsTheBackoffAfterALongRun(t *testing.T) {
	h := newCollectorHarness()
	var offset atomic.Int64
	var runs atomic.Int32
	cfg := h.config(func(context.Context, ingest.EmitFunc) error {
		if runs.Add(1) == 3 {
			offset.Add(int64(2 * time.Minute))
		}
		return errors.New("down")
	})
	cfg.Now = func() time.Time { return fixedNow.Add(time.Duration(offset.Load())) }
	startCollector(t, cfg)

	h.nextWait(t)
	h.tick(t)
	h.nextWait(t)
	h.tick(t)
	if got := h.nextWait(t); got != time.Second {
		t.Errorf("backoff after a two-minute run = %s, want it reset to 1s", got)
	}
}

func TestRunCollectorRecoversAPanic(t *testing.T) {
	h := newCollectorHarness()
	var runs atomic.Int32
	startCollector(t, h.config(func(ctx context.Context, emit ingest.EmitFunc) error {
		if runs.Add(1) == 1 {
			panic("nil map")
		}
		if err := emit(ctx, []core.Change{reading(t, 5, fixedNow)}); err != nil {
			return err
		}
		<-ctx.Done()
		return nil
	}))

	h.nextWait(t)
	h.tick(t)
	if value, _ := h.store.next(t).Property.Value.Number(); value != 5 {
		t.Errorf("value after the panic = %v, want 5", value)
	}
	if !h.log.hasLevel(slog.LevelError) {
		t.Error("no error logged for the panic")
	}
}

func TestEmitReturnsTheStoreErrorAndChecksTimes(t *testing.T) {
	tests := []struct {
		name     string
		change   func(t *testing.T) core.Change
		storeErr error
		wantErr  error
		wantAt   time.Time
	}{
		{name: "store failure", change: func(t *testing.T) core.Change { t.Helper(); return reading(t, 1, fixedNow) }, storeErr: errors.New("disk on fire")},
		{name: "far future", change: func(t *testing.T) core.Change { t.Helper(); return reading(t, 1, fixedNow.Add(time.Hour)) }, wantErr: ingest.ErrObservedAtInFuture},
		{name: "near future is clamped", change: func(t *testing.T) core.Change { t.Helper(); return reading(t, 1, fixedNow.Add(time.Minute)) }, wantAt: fixedNow},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newCollectorHarness()
			h.store = newFakeStore(tt.storeErr)
			history := &fakeHistory{}
			result := make(chan error, 1)
			cfg := h.config(func(ctx context.Context, emit ingest.EmitFunc) error {
				result <- emit(ctx, []core.Change{tt.change(t)})
				<-ctx.Done()
				return nil
			})
			cfg.History = history
			startCollector(t, cfg)
			var err error
			select {
			case err = <-result:
			case <-time.After(testDeadline):
				t.Fatal("emit did not return")
			}
			switch {
			case tt.storeErr != nil:
				if !errors.Is(err, tt.storeErr) {
					t.Errorf("emit() = %v, want the store error", err)
				}
			case tt.wantErr != nil:
				if !errors.Is(err, tt.wantErr) {
					t.Errorf("emit() = %v, want %v", err, tt.wantErr)
				}
				if history.callCount() != 0 || h.store.callCount() != 0 {
					t.Error("a rejected change reached history or the store")
				}
			default:
				if err != nil {
					t.Fatalf("emit() = %v", err)
				}
				if got := h.store.next(t).Property.ObservedAt; !got.Equal(tt.wantAt) {
					t.Errorf("ObservedAt = %s, want %s", got, tt.wantAt)
				}
			}
		})
	}
}

func TestRunCollectorRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name   string
		modify func(*ingest.CollectorConfig)
	}{
		{name: "no name", modify: func(c *ingest.CollectorConfig) { c.Name = "" }},
		{name: "no collect func", modify: func(c *ingest.CollectorConfig) { c.Collect = nil }},
		{name: "no store", modify: func(c *ingest.CollectorConfig) { c.Store = nil }},
		{name: "no history", modify: func(c *ingest.CollectorConfig) { c.History = nil }},
		{name: "no clock", modify: func(c *ingest.CollectorConfig) { c.Now = nil }},
		{name: "no logger", modify: func(c *ingest.CollectorConfig) { c.Logger = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := newCollectorHarness().config(func(context.Context, ingest.EmitFunc) error { return nil })
			tt.modify(&cfg)
			if err := ingest.RunCollector(t.Context(), cfg); !errors.Is(err, ingest.ErrInvalidConfig) {
				t.Errorf("RunCollector() = %v, want ErrInvalidConfig", err)
			}
		})
	}
}
