package process_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/CePseudoBE/gemel/bus"
	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/process"
	"github.com/CePseudoBE/gemel/store"
)

var now = time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

// twin is a store of one entity and a bus whose subscribers get the next of streams.
type twin struct {
	id      core.EntityID
	entity  core.Entity
	streams chan chan bus.Event
	derived chan bus.Event
	history []core.Change
	// broken is returned by every Append, which counts its calls in appends.
	broken  error
	appends int
	// logs may be read once the harvester has stopped.
	logs bytes.Buffer
}

func (f *twin) Get(context.Context, core.EntityID) (core.Entity, error) { return f.entity, nil }
func (f *twin) Create(context.Context, core.Entity) error               { return errors.New("not used") }

func (f *twin) Apply(_ context.Context, changes []core.Change) error {
	updated := f.entity
	for _, c := range changes {
		var err error
		if updated, err = core.Apply(updated, c); err != nil {
			return err
		}
	}
	f.entity = updated
	return nil
}

func (f *twin) Append(_ context.Context, changes []core.Change) error {
	f.appends++
	if f.broken != nil {
		return f.broken
	}
	for _, c := range changes {
		if _, err := core.Apply(f.entity, c); err != nil {
			return err
		}
	}
	f.history = append(f.history, changes...)
	return nil
}

func (f *twin) Range(context.Context, core.EntityID, string, time.Time, time.Time, int) ([]store.Point, error) {
	return nil, errors.New("not used")
}

func (f *twin) Hourly(context.Context, core.EntityID, string, time.Time, time.Time) ([]core.HourlyBucket, error) {
	return nil, errors.New("not used")
}

func (f *twin) Publish(_ context.Context, event bus.Event) error {
	f.derived <- event
	return nil
}

func (f *twin) Subscribe(context.Context) (<-chan bus.Event, error) { return <-f.streams, nil }

func newTwin(t *testing.T) *twin {
	t.Helper()
	id, err := core.ParseEntityID("urn:ngsi-ld:Room:1")
	if err != nil {
		t.Fatal(err)
	}
	return &twin{id: id, entity: core.Entity{ID: id}, streams: make(chan chan bus.Event, 2), derived: make(chan bus.Event, 10)}
}

func (f *twin) changes(name string, values ...float64) []core.Change {
	changes := make([]core.Change, 0, len(values))
	for i, value := range values {
		at := now.Add(time.Duration(i-len(values)) * time.Second)
		changes = append(changes, core.Change{EntityID: f.id, Name: name, Property: core.Property{Value: core.NumberValue(value), ObservedAt: at}})
	}
	return changes
}

// run starts double on the first stream; the returned function stops it, then closes last as a real bus would.
func run(t *testing.T, f *twin) func(last chan bus.Event) {
	t.Helper()
	return runWith(t, f, double)
}

func runWith(t *testing.T, f *twin, harvest process.HarvestFunc) func(last chan bus.Event) {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	start, err := process.Subscribe(ctx, process.Config{
		Name: "test", Harvest: harvest, Events: f, Store: f, History: f,
		Now: func() time.Time { return now }, Logger: slog.New(slog.NewTextHandler(&f.logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- start() }()
	return func(last chan bus.Event) {
		stop()
		close(last)
		if err := <-done; err != nil {
			t.Errorf("run error = %v", err)
		}
	}
}

func (f *twin) next(t *testing.T) bus.Event {
	t.Helper()
	select {
	case event := <-f.derived:
		return event
	case <-time.After(10 * time.Second):
		t.Fatal("nothing derived before the deadline")
	}
	return bus.Event{}
}

// double derives "twice" from every value and misbehaves on some of them.
func double(_ context.Context, c core.Change, _ process.GetFunc) ([]core.Change, error) {
	number, _ := c.Property.Value.Number()
	twice := c
	twice.Name, twice.Property.Value = "twice", core.NumberValue(2*number)
	invalid, future := twice, twice
	invalid.Name = "type"
	future.Property.ObservedAt = now.Add(time.Second)
	switch number {
	case 1:
		return nil, errors.New("refused")
	case 2:
		panic("broken")
	case 3:
		return []core.Change{invalid, future, twice}, nil
	}
	return []core.Change{twice}, nil
}

func values(e bus.Event) []float64 {
	numbers := make([]float64, 0, len(e.Changes))
	for _, c := range e.Changes {
		number, _ := c.Property.Value.Number()
		numbers = append(numbers, number)
	}
	return numbers
}

func TestOneBadChangeDoesNotStopTheOthers(t *testing.T) {
	f, events := newTwin(t), make(chan bus.Event, 10)
	f.streams <- events
	stop := run(t, f)
	events <- bus.Event{Changes: f.changes("co2", 1, 2, 3, 4)}
	for _, want := range []float64{6, 8} {
		got := f.next(t)
		if !got.Derived || !slices.Equal(values(got), []float64{want}) {
			t.Errorf("derived %+v, want %v marked as derived", got, want)
		}
	}
	stop(events)
	if len(f.history) != 2 {
		t.Errorf("history = %v, want the two valid values", f.history)
	}
}

func TestOneEventIsWrittenAtOnce(t *testing.T) {
	f, events := newTwin(t), make(chan bus.Event, 10)
	f.streams <- events
	stop := run(t, f)
	events <- bus.Event{Changes: f.changes("co2", 4, 5)}
	if got := values(f.next(t)); !slices.Equal(got, []float64{8, 10}) {
		t.Errorf("derived %v, want 8 and 10 together", got)
	}
	stop(events)
}

func TestDerivedValuesAreNotHarvested(t *testing.T) {
	f, events := newTwin(t), make(chan bus.Event, 10)
	f.streams <- events
	stop := run(t, f)
	events <- bus.Event{Changes: f.changes("twice", 4), Derived: true}
	events <- bus.Event{Changes: f.changes("co2", 5)}
	if got := values(f.next(t)); !slices.Equal(got, []float64{10}) {
		t.Errorf("derived %v, want only 10", got)
	}
	stop(events)
}

func TestASlowHarvesterSubscribesAgain(t *testing.T) {
	f, first, second := newTwin(t), make(chan bus.Event, 1), make(chan bus.Event, 1)
	f.streams <- first
	f.streams <- second
	stop := run(t, f)
	first <- bus.Event{Changes: f.changes("co2", 4)}
	close(first)
	second <- bus.Event{Changes: f.changes("co2", 5)}
	for _, want := range []float64{8, 10} {
		if got := values(f.next(t)); !slices.Equal(got, []float64{want}) {
			t.Errorf("derived %v, want %v", got, want)
		}
	}
	stop(second)
	if !strings.Contains(f.logs.String(), "missed changes") {
		t.Errorf("logs = %s, want the missed changes reported", f.logs.String())
	}
}

func TestAStoreOutageIsTriedOnce(t *testing.T) {
	f, events := newTwin(t), make(chan bus.Event, 2)
	f.broken = errors.New("connection refused")
	f.streams <- events
	events <- bus.Event{Changes: f.changes("co2", 4, 5, 6)}
	seen := make(chan struct{})
	stop := runWith(t, f, func(ctx context.Context, c core.Change, get process.GetFunc) ([]core.Change, error) {
		if c.Name == "end" {
			close(seen)
		}
		return double(ctx, c, get)
	})
	events <- bus.Event{Changes: f.changes("end", 1)}
	<-seen
	stop(events)
	if f.appends != 1 || strings.Count(f.logs.String(), "connection refused") != 1 {
		t.Errorf("%d writes, logs %s; want one of each", f.appends, f.logs.String())
	}
}

func TestShutdownStopsHarvestingQuietly(t *testing.T) {
	f, events := newTwin(t), make(chan bus.Event, 1)
	f.streams <- events
	events <- bus.Event{Changes: f.changes("co2", 4, 5, 6)}
	calls, called := 0, make(chan struct{}, 3)
	stop := runWith(t, f, func(ctx context.Context, _ core.Change, _ process.GetFunc) ([]core.Change, error) {
		calls++
		called <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	})
	<-called
	stop(events)
	if calls != 1 || f.logs.Len() > 0 {
		t.Errorf("%d calls, logs %s; want one call and no logs", calls, f.logs.String())
	}
}

func TestAHarvestHasADeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, events := newTwin(t), make(chan bus.Event, 1)
		f.streams <- events
		events <- bus.Event{Changes: f.changes("co2", 4)}
		ended := make(chan error, 1)
		stop := runWith(t, f, func(ctx context.Context, _ core.Change, _ process.GetFunc) ([]core.Change, error) {
			<-ctx.Done()
			ended <- ctx.Err()
			return nil, ctx.Err()
		})
		if err := <-ended; !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("harvest ended with %v, want a deadline", err)
		}
		stop(events)
	})
}
