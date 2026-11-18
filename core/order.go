package core

import (
	"errors"
	"fmt"
)

var (
	// ErrCycle reports entities whose isPartOf relationships form a loop.
	ErrCycle = errors.New("isPartOf cycle")
	// ErrDuplicateEntity reports an entity ID listed twice.
	ErrDuplicateEntity = errors.New("duplicate entity")
)

// OrderByPartOf returns entities with each one after its isPartOf parent when that parent is in the list,
// keeping the input order otherwise; parents outside the list are left for the store to check.
func OrderByPartOf(entities []Entity) ([]Entity, error) {
	byID := make(map[EntityID]Entity, len(entities))
	for _, e := range entities {
		if _, ok := byID[e.ID]; ok {
			return nil, fmt.Errorf("%w: %s", ErrDuplicateEntity, e.ID)
		}
		byID[e.ID] = e
	}
	const (
		unvisited = iota
		visiting
		done
	)
	state := make(map[EntityID]int, len(entities))
	ordered := make([]Entity, 0, len(entities))
	var visit func(e Entity) error
	visit = func(e Entity) error {
		switch state[e.ID] {
		case done:
			return nil
		case visiting:
			return fmt.Errorf("%w through %s", ErrCycle, e.ID)
		}
		state[e.ID] = visiting
		if parentID, ok := e.Relationships[IsPartOf]; ok {
			if parent, listed := byID[parentID]; listed {
				if err := visit(parent); err != nil {
					return err
				}
			}
		}
		state[e.ID] = done
		ordered = append(ordered, e)
		return nil
	}
	for _, e := range entities {
		if err := visit(e); err != nil {
			return nil, err
		}
	}
	return ordered, nil
}
