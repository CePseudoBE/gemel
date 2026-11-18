package memory

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

type seriesKey struct {
	id       core.EntityID
	property string
}

// Append stores the readings in changes that are not stored yet, or none if any change is invalid.
func (s *Store) Append(_ context.Context, changes []core.Change) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range changes {
		e, ok := s.entities[c.EntityID]
		if !ok {
			return fmt.Errorf("%w: %s", store.ErrNotFound, c.EntityID)
		}
		// Only Apply's validation matters here; its result is the current value, which history does not keep.
		if _, err := core.Apply(e, c); err != nil {
			return fmt.Errorf("append %s: %w", c.EntityID, err)
		}
	}
	for _, c := range changes {
		s.appendReading(c)
	}
	return nil
}

func (s *Store) appendReading(c core.Change) {
	key := seriesKey{id: c.EntityID, property: c.Name}
	points := s.history[key]
	at := c.Property.ObservedAt.UTC()
	i, found := slices.BinarySearchFunc(points, at, func(p store.Point, t time.Time) int { return p.ObservedAt.Compare(t) })
	if found {
		return
	}
	s.history[key] = slices.Insert(points, i, store.Point{ObservedAt: at, Value: c.Property.Value})
	number, ok := c.Property.Value.Number()
	if !ok {
		return
	}
	if s.hourly[key] == nil {
		s.hourly[key] = make(map[int64]core.HourlyBucket)
	}
	hour := core.Hour(at)
	bucket, ok := s.hourly[key][hour.Unix()]
	if !ok {
		bucket = core.HourlyBucket{Hour: hour}
	}
	s.hourly[key][hour.Unix()] = bucket.Add(number)
}

// Range returns a copy of at most limit readings of property observed in [from, to), earliest first.
func (s *Store) Range(_ context.Context, id core.EntityID, property string, from, to time.Time, limit int) ([]store.Point, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.entities[id]; !ok {
		return nil, fmt.Errorf("%w: %s", store.ErrNotFound, id)
	}
	var points []store.Point
	for _, p := range s.history[seriesKey{id: id, property: property}] {
		if len(points) >= limit {
			break
		}
		if !p.ObservedAt.Before(from) && p.ObservedAt.Before(to) {
			points = append(points, p)
		}
	}
	return points, nil
}

// Hourly returns a copy of the rollups of property for the hours starting in [from, to).
func (s *Store) Hourly(_ context.Context, id core.EntityID, property string, from, to time.Time) ([]core.HourlyBucket, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.entities[id]; !ok {
		return nil, fmt.Errorf("%w: %s", store.ErrNotFound, id)
	}
	var buckets []core.HourlyBucket
	for _, b := range s.hourly[seriesKey{id: id, property: property}] {
		if !b.Hour.Before(from) && b.Hour.Before(to) {
			buckets = append(buckets, b)
		}
	}
	slices.SortFunc(buckets, func(a, b core.HourlyBucket) int { return a.Hour.Compare(b.Hour) })
	return buckets, nil
}
