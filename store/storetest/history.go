package storetest

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

type historyContract struct {
	newStores func(t *testing.T) (store.EntityStore, store.HistoryStore)
}

// RunHistoryStore checks that the stores built by newStores follow the HistoryStore contract;
// newStores returns the entity and history views of one store, so the suite can create entities.
func RunHistoryStore(t *testing.T, newStores func(t *testing.T) (store.EntityStore, store.HistoryStore)) {
	t.Helper()
	c := historyContract{newStores: newStores}
	t.Run("append then range", c.appendThenRange)
	t.Run("range bounds", c.rangeBounds)
	t.Run("range limit", c.rangeLimit)
	t.Run("same reading stored once", c.sameReadingOnce)
	t.Run("replayed batch stores each reading once", c.replayedBatch)
	t.Run("batch with two values for one time keeps the first", c.oneTimeTwice)
	t.Run("late data is stored", c.lateData)
	t.Run("hourly buckets", c.hourlyBuckets)
	t.Run("hourly bounds", c.hourlyBounds)
	t.Run("hours are UTC hours", c.utcHours)
	t.Run("empty append", c.emptyAppend)
	t.Run("append leaves the current values alone", c.appendKeepsEntity)
	t.Run("text and boolean readings", c.textAndBool)
	t.Run("properties and entities kept apart", c.keptApart)
	t.Run("invalid change rejects the whole batch", c.invalidBatch)
	t.Run("unknown entity", c.unknownEntity)
	t.Run("name taken by another attribute", c.nameTaken)
	t.Run("returned slices are copies", c.copies)
	t.Run("concurrent appends", c.concurrent)
	t.Run("concurrent batches in opposite order", c.oppositeBatches)
	t.Run("readings one nanosecond apart", c.nanoseconds)
	t.Run("text with control characters", c.controlText)
	t.Run("readings centuries apart", c.farApart)
}

func (c historyContract) appendThenRange(t *testing.T) {
	h, room := c.newRoom(t)
	mustAppend(t, h, reading(room, "co2", 400, t0), reading(room, "co2", 500, t0.Add(time.Minute)))
	assertPoints(t, mustRange(t, h, room, "co2", t0, t0.Add(time.Hour)),
		[]store.Point{point(400, t0), point(500, t0.Add(time.Minute))})
}

func (c historyContract) rangeBounds(t *testing.T) {
	h, room := c.newRoom(t)
	mustAppend(t, h,
		reading(room, "co2", 1, t0.Add(-time.Second)),
		reading(room, "co2", 2, t0),
		reading(room, "co2", 3, t0.Add(time.Minute)),
		reading(room, "co2", 4, t0.Add(2*time.Minute)),
	)
	assertPoints(t, mustRange(t, h, room, "co2", t0, t0.Add(2*time.Minute)),
		[]store.Point{point(2, t0), point(3, t0.Add(time.Minute))})
	assertPoints(t, mustRange(t, h, room, "co2", t0.Add(time.Hour), t0), nil)
}

func (c historyContract) rangeLimit(t *testing.T) {
	h, room := c.newRoom(t)
	mustAppend(t, h,
		reading(room, "co2", 3, t0.Add(2*time.Minute)),
		reading(room, "co2", 1, t0),
		reading(room, "co2", 2, t0.Add(time.Minute)),
	)
	tests := []struct {
		limit int
		want  []store.Point
	}{
		{limit: 2, want: []store.Point{point(1, t0), point(2, t0.Add(time.Minute))}},
		{limit: 3, want: []store.Point{point(1, t0), point(2, t0.Add(time.Minute)), point(3, t0.Add(2*time.Minute))}},
		{limit: 0, want: nil},
		{limit: -1, want: nil},
	}
	for _, tt := range tests {
		points, err := h.Range(t.Context(), room, "co2", t0, t0.Add(time.Hour), tt.limit)
		if err != nil {
			t.Fatalf("Range(limit %d) error = %v", tt.limit, err)
		}
		assertPoints(t, points, tt.want)
	}
}

func (c historyContract) sameReadingOnce(t *testing.T) {
	h, room := c.newRoom(t)
	mustAppend(t, h, reading(room, "co2", 400, t0), reading(room, "co2", 999, t0))
	mustAppend(t, h, reading(room, "co2", 888, t0))
	assertPoints(t, mustRange(t, h, room, "co2", t0, t0.Add(time.Hour)), []store.Point{point(400, t0)})
	assertBuckets(t, mustHourly(t, h, room, "co2", t0, t0.Add(time.Hour)),
		[]core.HourlyBucket{{Hour: t0, Avg: 400, Min: 400, Max: 400, Count: 1}})
}

func (c historyContract) replayedBatch(t *testing.T) {
	h, room := c.newRoom(t)
	mustAppend(t, h, reading(room, "co2", 400, t0), reading(room, "co2", 500, t0.Add(time.Minute)))
	mustAppend(t, h, reading(room, "co2", 400, t0), reading(room, "co2", 500, t0.Add(time.Minute)), reading(room, "co2", 600, t0.Add(2*time.Minute)))
	assertPoints(t, mustRange(t, h, room, "co2", t0, t0.Add(time.Hour)),
		[]store.Point{point(400, t0), point(500, t0.Add(time.Minute)), point(600, t0.Add(2*time.Minute))})
	assertBuckets(t, mustHourly(t, h, room, "co2", t0, t0.Add(time.Hour)),
		[]core.HourlyBucket{{Hour: t0, Avg: 500, Min: 400, Max: 600, Count: 3}})
}

func (c historyContract) lateData(t *testing.T) {
	h, room := c.newRoom(t)
	mustAppend(t, h, reading(room, "co2", 500, t0.Add(time.Minute)))
	mustAppend(t, h, reading(room, "co2", 400, t0))
	assertPoints(t, mustRange(t, h, room, "co2", t0, t0.Add(time.Hour)),
		[]store.Point{point(400, t0), point(500, t0.Add(time.Minute))})
}

func (c historyContract) oneTimeTwice(t *testing.T) {
	h, room := c.newRoom(t)
	text := core.Change{EntityID: room, Name: "state", Property: core.Property{Value: core.TextValue("open"), ObservedAt: t0}}
	mustAppend(t, h,
		reading(room, "co2", 400, t0), reading(room, "co2", 900, t0), reading(room, "co2", 600, t0.Add(time.Minute)),
		text, reading(room, "state", 3, t0),
	)
	assertPoints(t, mustRange(t, h, room, "co2", t0, t0.Add(time.Hour)), []store.Point{point(400, t0), point(600, t0.Add(time.Minute))})
	assertBuckets(t, mustHourly(t, h, room, "co2", t0, t0.Add(time.Hour)), []core.HourlyBucket{{Hour: t0, Avg: 500, Min: 400, Max: 600, Count: 2}})
	assertPoints(t, mustRange(t, h, room, "state", t0, t0.Add(time.Hour)), []store.Point{{ObservedAt: t0, Value: core.TextValue("open")}})
	assertBuckets(t, mustHourly(t, h, room, "state", t0, t0.Add(time.Hour)), nil)
}

func (c historyContract) hourlyBuckets(t *testing.T) {
	h, room := c.newRoom(t)
	mustAppend(t, h,
		reading(room, "co2", 400, t0),
		reading(room, "co2", 600, t0.Add(30*time.Minute)),
		reading(room, "co2", 700, t0.Add(time.Hour+5*time.Minute)),
		reading(room, "co2", 900, t0.Add(2*time.Hour+59*time.Minute)),
	)
	mustAppend(t, h,
		reading(room, "co2", 800, t0.Add(2*time.Hour)),                   // late, into the third hour
		reading(room, "co2", 111, t0.Add(30*time.Minute)),                // duplicate, ignored
		reading(room, "co2", 500, t0.Add(59*time.Minute+59*time.Second)), // late, on the last second of the first hour
	)
	assertBuckets(t, mustHourly(t, h, room, "co2", t0, t0.Add(3*time.Hour)), []core.HourlyBucket{
		{Hour: t0, Avg: 500, Min: 400, Max: 600, Count: 3},
		{Hour: t0.Add(time.Hour), Avg: 700, Min: 700, Max: 700, Count: 1},
		{Hour: t0.Add(2 * time.Hour), Avg: 850, Min: 800, Max: 900, Count: 2},
	})
}

func (c historyContract) hourlyBounds(t *testing.T) {
	h, room := c.newRoom(t)
	for i := range 4 {
		mustAppend(t, h, reading(room, "co2", float64(i), t0.Add(time.Duration(i)*time.Hour)))
	}
	assertBuckets(t, mustHourly(t, h, room, "co2", t0.Add(time.Hour), t0.Add(3*time.Hour)), []core.HourlyBucket{
		{Hour: t0.Add(time.Hour), Avg: 1, Min: 1, Max: 1, Count: 1},
		{Hour: t0.Add(2 * time.Hour), Avg: 2, Min: 2, Max: 2, Count: 1},
	})
	// An hour that starts before from is left out even though part of it is inside the range.
	assertBuckets(t, mustHourly(t, h, room, "co2", t0.Add(30*time.Minute), t0.Add(2*time.Hour)), []core.HourlyBucket{
		{Hour: t0.Add(time.Hour), Avg: 1, Min: 1, Max: 1, Count: 1},
	})
}

func (c historyContract) utcHours(t *testing.T) {
	h, room := c.newRoom(t)
	india := time.FixedZone("IST", 5*3600+1800)
	mustAppend(t, h, reading(room, "co2", 400, t0.In(india).Add(10*time.Minute)))
	assertBuckets(t, mustHourly(t, h, room, "co2", t0, t0.Add(time.Hour)),
		[]core.HourlyBucket{{Hour: t0, Avg: 400, Min: 400, Max: 400, Count: 1}})
	assertPoints(t, mustRange(t, h, room, "co2", t0, t0.Add(time.Hour)), []store.Point{point(400, t0.Add(10*time.Minute))})
}

func (c historyContract) appendKeepsEntity(t *testing.T) {
	entities, h := c.newStores(t)
	room := mustCreate(t, entities, "urn:ngsi-ld:Room:K2.05")
	mustAppend(t, h, reading(room, "co2", 400, t0))
	got, err := entities.Get(t.Context(), room)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if len(got.Properties) != 0 {
		t.Errorf("Properties after Append = %v, want none: history does not set current values", got.Properties)
	}
}

func (c historyContract) emptyAppend(t *testing.T) {
	h, room := c.newRoom(t)
	mustAppend(t, h)
	assertPoints(t, mustRange(t, h, room, "co2", t0, t0.Add(time.Hour)), nil)
}

func (c historyContract) textAndBool(t *testing.T) {
	h, room := c.newRoom(t)
	text := core.Change{EntityID: room, Name: "state", Property: core.Property{Value: core.TextValue("open"), ObservedAt: t0}}
	flag := core.Change{EntityID: room, Name: "state", Property: core.Property{Value: core.BoolValue(true), ObservedAt: t0.Add(time.Minute)}}
	mustAppend(t, h, text, flag, reading(room, "state", 3, t0.Add(2*time.Minute)))
	assertPoints(t, mustRange(t, h, room, "state", t0, t0.Add(time.Hour)), []store.Point{
		{ObservedAt: t0, Value: core.TextValue("open")},
		{ObservedAt: t0.Add(time.Minute), Value: core.BoolValue(true)},
		point(3, t0.Add(2*time.Minute)),
	})
	assertBuckets(t, mustHourly(t, h, room, "state", t0, t0.Add(time.Hour)),
		[]core.HourlyBucket{{Hour: t0, Avg: 3, Min: 3, Max: 3, Count: 1}})
}

func (c historyContract) keptApart(t *testing.T) {
	entities, h := c.newStores(t)
	room := mustCreate(t, entities, "urn:ngsi-ld:Room:K2.05")
	other := mustCreate(t, entities, "urn:ngsi-ld:Room:K2.06")
	mustAppend(t, h, reading(room, "co2", 1, t0), reading(room, "temperature", 2, t0), reading(other, "co2", 3, t0))
	assertPoints(t, mustRange(t, h, room, "co2", t0, t0.Add(time.Hour)), []store.Point{point(1, t0)})
	assertPoints(t, mustRange(t, h, other, "co2", t0, t0.Add(time.Hour)), []store.Point{point(3, t0)})
	assertPoints(t, mustRange(t, h, room, "humidity", t0, t0.Add(time.Hour)), nil)
	assertBuckets(t, mustHourly(t, h, room, "humidity", t0, t0.Add(time.Hour)), nil)
}

func (c historyContract) invalidBatch(t *testing.T) {
	tests := []struct {
		name   string
		change func(room core.EntityID) core.Change
	}{
		{name: "empty name", change: func(room core.EntityID) core.Change { return reading(room, "", 1, t0) }},
		{name: "reserved name", change: func(room core.EntityID) core.Change { return reading(room, "type", 1, t0) }},
		{name: "name with a control character", change: func(room core.EntityID) core.Change { return reading(room, "co2\n", 1, t0) }},
		{name: "unit with a control character", change: func(room core.EntityID) core.Change {
			c := reading(room, "co2", 1, t0)
			c.Property.Unit = "pp\x00m"
			return c
		}},
		{name: "empty value", change: func(room core.EntityID) core.Change {
			return core.Change{EntityID: room, Name: "co2", Property: core.Property{ObservedAt: t0}}
		}},
		{name: "text that is not UTF-8", change: func(room core.EntityID) core.Change {
			return core.Change{EntityID: room, Name: "co2", Property: core.Property{Value: core.TextValue("\xff"), ObservedAt: t0}}
		}},
		{name: "text over the length limit", change: func(room core.EntityID) core.Change {
			return core.Change{EntityID: room, Name: "co2", Property: core.Property{Value: core.TextValue(strings.Repeat("a", core.MaxTextLen+1)), ObservedAt: t0}}
		}},
		{name: "NaN", change: func(room core.EntityID) core.Change { return reading(room, "co2", math.NaN(), t0) }},
		{name: "zero time", change: func(room core.EntityID) core.Change { return reading(room, "co2", 1, time.Time{}) }},
		{name: "after 2262", change: func(room core.EntityID) core.Change {
			return reading(room, "co2", 1, time.Date(2300, 1, 1, 0, 0, 0, 0, time.UTC))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, room := c.newRoom(t)
			err := h.Append(t.Context(), []core.Change{reading(room, "co2", 400, t0.Add(time.Minute)), tt.change(room)})
			if !errors.Is(err, core.ErrInvalidChange) {
				t.Errorf("Append() error = %v, want ErrInvalidChange", err)
			}
			assertPoints(t, mustRange(t, h, room, "co2", t0, t0.Add(time.Hour)), nil)
			assertBuckets(t, mustHourly(t, h, room, "co2", t0, t0.Add(time.Hour)), nil)
		})
	}
}

func (c historyContract) unknownEntity(t *testing.T) {
	h, room := c.newRoom(t)
	missing := mustParseID(t, "urn:ngsi-ld:Room:missing")
	err := h.Append(t.Context(), []core.Change{reading(room, "co2", 400, t0), reading(missing, "co2", 1, t0)})
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Append() error = %v, want ErrNotFound", err)
	}
	assertPoints(t, mustRange(t, h, room, "co2", t0, t0.Add(time.Hour)), nil)
	if _, err := h.Range(t.Context(), missing, "co2", t0, t0.Add(time.Hour), 10); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Range() error = %v, want ErrNotFound", err)
	}
	if _, err := h.Hourly(t.Context(), missing, "co2", t0, t0.Add(time.Hour)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Hourly() error = %v, want ErrNotFound", err)
	}
}

func (c historyContract) nameTaken(t *testing.T) {
	entities, h := c.newStores(t)
	floor := mustCreate(t, entities, "urn:ngsi-ld:Floor:K2")
	room := core.Entity{
		ID:            mustParseID(t, "urn:ngsi-ld:Room:K2.05"),
		Relationships: map[string]core.EntityID{core.IsPartOf: floor},
		Place:         core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: 50.8, Lon: 4.4}},
	}
	if err := entities.Create(t.Context(), room); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	for _, name := range []string{core.IsPartOf, core.Location} {
		if err := h.Append(t.Context(), []core.Change{reading(room.ID, name, 1, t0)}); !errors.Is(err, core.ErrNameClash) {
			t.Errorf("Append(%s) error = %v, want ErrNameClash", name, err)
		}
		assertPoints(t, mustRange(t, h, room.ID, name, t0, t0.Add(time.Hour)), nil)
	}
}

func (c historyContract) copies(t *testing.T) {
	h, room := c.newRoom(t)
	mustAppend(t, h, reading(room, "co2", 400, t0))
	points := mustRange(t, h, room, "co2", t0, t0.Add(time.Hour))
	points[0] = point(999, t0)
	buckets := mustHourly(t, h, room, "co2", t0, t0.Add(time.Hour))
	buckets[0].Count = 99
	assertPoints(t, mustRange(t, h, room, "co2", t0, t0.Add(time.Hour)), []store.Point{point(400, t0)})
	assertBuckets(t, mustHourly(t, h, room, "co2", t0, t0.Add(time.Hour)),
		[]core.HourlyBucket{{Hour: t0, Avg: 400, Min: 400, Max: 400, Count: 1}})
}

func (c historyContract) concurrent(t *testing.T) {
	const workers = 8
	h, room := c.newRoom(t)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			at := t0.Add(time.Duration(i) * time.Minute)
			if err := h.Append(t.Context(), []core.Change{reading(room, "co2", float64(i), at)}); err != nil {
				t.Errorf("Append() error = %v", err)
			}
			if _, err := h.Hourly(t.Context(), room, "co2", t0, t0.Add(time.Hour)); err != nil {
				t.Errorf("Hourly() error = %v", err)
			}
		})
	}
	wg.Wait()
	if got := mustRange(t, h, room, "co2", t0, t0.Add(time.Hour)); len(got) != workers {
		t.Errorf("Range() returned %d points, want %d", len(got), workers)
	}
	assertBuckets(t, mustHourly(t, h, room, "co2", t0, t0.Add(time.Hour)),
		[]core.HourlyBucket{{Hour: t0, Avg: 3.5, Min: 0, Max: workers - 1, Count: workers}})
}

func (c historyContract) oppositeBatches(t *testing.T) {
	const rounds = 25
	h, room := c.newRoom(t)
	var wg sync.WaitGroup
	batches := [][]string{{"co2", "humidity"}, {"humidity", "co2"}, {"co2", "humidity"}, {"humidity", "co2"}}
	for worker, names := range batches {
		wg.Go(func() {
			for i := range rounds {
				at := t0.Add(time.Duration(len(batches)*i+worker) * time.Second)
				// A new week each round makes the workers prepare storage for the same new period at once.
				later := at.AddDate(0, 0, 7*(i+1))
				batch := []core.Change{reading(room, names[0], 1, at), reading(room, names[1], 1, at), reading(room, names[0], 1, later)}
				if err := h.Append(t.Context(), batch); err != nil {
					t.Errorf("Append() error = %v", err)
				}
			}
		})
	}
	wg.Wait()
	for _, name := range []string{"co2", "humidity"} {
		assertBuckets(t, mustHourly(t, h, room, name, t0, t0.Add(time.Hour)),
			[]core.HourlyBucket{{Hour: t0, Avg: 1, Min: 1, Max: 1, Count: len(batches) * rounds}})
	}
}

func (c historyContract) nanoseconds(t *testing.T) {
	h, room := c.newRoom(t)
	next := t0.Add(time.Nanosecond)
	mustAppend(t, h, reading(room, "co2", 400, t0), reading(room, "co2", 500, next))
	assertPoints(t, mustRange(t, h, room, "co2", t0, t0.Add(time.Hour)), []store.Point{point(400, t0), point(500, next)})
	assertPoints(t, mustRange(t, h, room, "co2", t0, next), []store.Point{point(400, t0)})
}

func (c historyContract) controlText(t *testing.T) {
	h, room := c.newRoom(t)
	value := core.TextValue("a\x00b\n")
	mustAppend(t, h, core.Change{EntityID: room, Name: "note", Property: core.Property{Value: value, ObservedAt: t0}})
	assertPoints(t, mustRange(t, h, room, "note", t0, t0.Add(time.Hour)), []store.Point{{ObservedAt: t0, Value: value}})
}

func (c historyContract) farApart(t *testing.T) {
	h, room := c.newRoom(t)
	first, last := time.Unix(0, math.MinInt64), time.Unix(0, math.MaxInt64-1)
	mustAppend(t, h, reading(room, "co2", 1, first), reading(room, "co2", 2, t0), reading(room, "co2", 3, last))
	assertPoints(t, mustRange(t, h, room, "co2", first, last.Add(time.Second)), []store.Point{point(1, first), point(2, t0), point(3, last)})
}

func (c historyContract) newRoom(t *testing.T) (store.HistoryStore, core.EntityID) {
	t.Helper()
	entities, h := c.newStores(t)
	return h, mustCreate(t, entities, "urn:ngsi-ld:Room:K2.05")
}

func mustCreate(t *testing.T, s store.EntityStore, id string) core.EntityID {
	t.Helper()
	e := core.Entity{ID: mustParseID(t, id)}
	if err := s.Create(t.Context(), e); err != nil {
		t.Fatalf("Create(%s) error = %v", id, err)
	}
	return e.ID
}

func reading(id core.EntityID, name string, value float64, at time.Time) core.Change {
	return core.Change{EntityID: id, Name: name, Property: core.Property{Value: core.NumberValue(value), Unit: "ppm", ObservedAt: at}}
}

func point(value float64, at time.Time) store.Point {
	return store.Point{ObservedAt: at, Value: core.NumberValue(value)}
}

func mustAppend(t *testing.T, h store.HistoryStore, changes ...core.Change) {
	t.Helper()
	if err := h.Append(t.Context(), changes); err != nil {
		t.Fatalf("Append() error = %v", err)
	}
}

func mustRange(t *testing.T, h store.HistoryStore, id core.EntityID, property string, from, to time.Time) []store.Point {
	t.Helper()
	points, err := h.Range(t.Context(), id, property, from, to, math.MaxInt32)
	if err != nil {
		t.Fatalf("Range() error = %v", err)
	}
	return points
}

func mustHourly(t *testing.T, h store.HistoryStore, id core.EntityID, property string, from, to time.Time) []core.HourlyBucket {
	t.Helper()
	buckets, err := h.Hourly(t.Context(), id, property, from, to)
	if err != nil {
		t.Fatalf("Hourly() error = %v", err)
	}
	return buckets
}

func assertPoints(t *testing.T, got, want []store.Point) {
	t.Helper()
	same := func(a, b store.Point) bool { return a.Value == b.Value && a.ObservedAt.Equal(b.ObservedAt) }
	if !slices.EqualFunc(got, want, same) {
		t.Errorf("points = %v, want %v", got, want)
	}
}

func assertBuckets(t *testing.T, got, want []core.HourlyBucket) {
	t.Helper()
	same := func(a, b core.HourlyBucket) bool {
		return a.Hour.Equal(b.Hour) && a.Count == b.Count && a.Min == b.Min && a.Max == b.Max && math.Abs(a.Avg-b.Avg) <= 1e-9
	}
	if !slices.EqualFunc(got, want, same) {
		t.Errorf("buckets = %s, want %s", formatBuckets(got), formatBuckets(want))
	}
}

func formatBuckets(buckets []core.HourlyBucket) string {
	var s strings.Builder
	for _, b := range buckets {
		fmt.Fprintf(&s, "{%s avg=%v min=%v max=%v n=%d} ", b.Hour.Format(time.RFC3339), b.Avg, b.Min, b.Max, b.Count)
	}
	return s.String()
}
