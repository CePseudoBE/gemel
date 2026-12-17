// Package store defines the persistence ports for entities.
package store

import (
	"context"
	"errors"

	"github.com/CePseudoBE/gemel/core"
)

var (
	// ErrNotFound reports an entity that does not exist in the store.
	ErrNotFound = errors.New("entity not found")
	// ErrAlreadyExists reports a Create for an entity ID that is already stored.
	ErrAlreadyExists = errors.New("entity already exists")
)

// EntityStore keeps entities and their current property values and never shares maps with callers.
type EntityStore interface {
	// Get returns the entity with id, or an error wrapping ErrNotFound.
	Get(ctx context.Context, id core.EntityID) (core.Entity, error)
	// Create stores a new entity, or returns an error wrapping ErrAlreadyExists.
	Create(ctx context.Context, e core.Entity) error
	// Apply applies changes in order with core.Apply semantics, all or none; an unknown entity fails with ErrNotFound.
	Apply(ctx context.Context, changes []core.Change) error
}

// EntityLister reads every entity at once; it is apart from EntityStore so that older outside adapters keep compiling.
type EntityLister interface {
	// List returns every entity with its current values, in the byte order of their IDs.
	List(ctx context.Context) ([]core.Entity, error)
}

// EntityUpdater brings an edited building model to stored entities; it is apart from EntityStore so that older outside
// adapters keep compiling.
type EntityUpdater interface {
	// Update revises each stored entity with core.Revise, all or none, and leaves history alone; entities names each one
	// once. An unknown entity or isPartOf target fails with ErrNotFound; the caller rules out isPartOf cycles with core.OrderByPartOf.
	Update(ctx context.Context, entities []core.Entity) error
}
