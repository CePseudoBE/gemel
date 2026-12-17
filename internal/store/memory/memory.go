// Package memory is an in-process EntityStore and HistoryStore for tests.
package memory

import (
	"context"
	"fmt"
	"maps"
	"sync"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

// Store is an EntityStore and a HistoryStore kept in maps; it is safe for concurrent use.
type Store struct {
	mu            sync.RWMutex
	entities      map[core.EntityID]core.Entity
	history       map[seriesKey][]store.Point
	hourly        map[seriesKey]map[int64]core.HourlyBucket
	subscriptions map[core.EntityID]core.Subscription
}

// New returns an empty Store.
func New() *Store {
	return &Store{
		entities:      make(map[core.EntityID]core.Entity),
		history:       make(map[seriesKey][]store.Point),
		hourly:        make(map[seriesKey]map[int64]core.HourlyBucket),
		subscriptions: make(map[core.EntityID]core.Subscription),
	}
}

// Get returns a copy of the entity with id.
func (s *Store) Get(_ context.Context, id core.EntityID) (core.Entity, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.entities[id]
	if !ok {
		return core.Entity{}, fmt.Errorf("%w: %s", store.ErrNotFound, id)
	}
	return clone(e), nil
}

// Create stores a copy of e.
func (s *Store) Create(_ context.Context, e core.Entity) error {
	if err := core.ValidateEntity(e); err != nil {
		return fmt.Errorf("create %s: %w", e.ID, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.entities[e.ID]; ok {
		return fmt.Errorf("%w: %s", store.ErrAlreadyExists, e.ID)
	}
	if parent, ok := e.Relationships[core.IsPartOf]; ok {
		if _, found := s.entities[parent]; !found {
			return fmt.Errorf("create %s: parent: %w: %s", e.ID, store.ErrNotFound, parent)
		}
	}
	s.entities[e.ID] = clone(e)
	return nil
}

func clone(e core.Entity) core.Entity {
	e.Properties = maps.Clone(e.Properties)
	e.Relationships = maps.Clone(e.Relationships)
	return e
}

// Apply applies changes in order and stores the result only if every change succeeds.
func (s *Store) Apply(_ context.Context, changes []core.Change) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	updated := make(map[core.EntityID]core.Entity)
	for _, c := range changes {
		e, ok := updated[c.EntityID]
		if !ok {
			e, ok = s.entities[c.EntityID]
		}
		if !ok {
			return fmt.Errorf("%w: %s", store.ErrNotFound, c.EntityID)
		}
		applied, err := core.Apply(e, c)
		if err != nil {
			return fmt.Errorf("apply %s: %w", c.EntityID, err)
		}
		updated[c.EntityID] = applied
	}
	maps.Copy(s.entities, updated)
	return nil
}

// Update revises stored entities with core.Revise, all or none.
func (s *Store) Update(_ context.Context, entities []core.Entity) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	updated := make(map[core.EntityID]core.Entity, len(entities))
	for _, e := range entities {
		stored, ok := s.entities[e.ID]
		if !ok {
			return fmt.Errorf("%w: %s", store.ErrNotFound, e.ID)
		}
		if parent, ok := e.Relationships[core.IsPartOf]; ok {
			if _, found := s.entities[parent]; !found {
				return fmt.Errorf("update %s: parent: %w: %s", e.ID, store.ErrNotFound, parent)
			}
		}
		revised, err := core.Revise(stored, e)
		if err != nil {
			return fmt.Errorf("update %s: %w", e.ID, err)
		}
		updated[e.ID] = clone(revised)
	}
	maps.Copy(s.entities, updated)
	return nil
}
