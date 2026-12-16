package memory

import (
	"cmp"
	"context"
	"slices"

	"github.com/CePseudoBE/gemel/core"
)

// List returns a copy of every entity, ordered by ID.
func (s *Store) List(context.Context) ([]core.Entity, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entities := make([]core.Entity, 0, len(s.entities))
	for _, e := range s.entities {
		entities = append(entities, clone(e))
	}
	slices.SortFunc(entities, func(a, b core.Entity) int { return cmp.Compare(a.ID.String(), b.ID.String()) })
	return entities, nil
}
