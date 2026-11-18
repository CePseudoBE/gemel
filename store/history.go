package store

import (
	"context"
	"time"

	"github.com/CePseudoBE/gemel/core"
)

// Point is one stored reading of a property.
type Point struct {
	ObservedAt time.Time
	Value      core.Value
}

// HistoryStore keeps every reading of every property and its hourly rollups.
type HistoryStore interface {
	// Append stores changes, all or none: an invalid change fails with core.ErrInvalidChange and an unknown entity
	// with ErrNotFound; a reading already stored for the same entity, property and observation time is kept and the new one ignored.
	Append(ctx context.Context, changes []core.Change) error
	// Range returns at most limit readings observed in [from, to), earliest first; an unknown property yields none
	// and an unknown entity fails with ErrNotFound.
	Range(ctx context.Context, id core.EntityID, property string, from, to time.Time, limit int) ([]Point, error)
	// Hourly returns the rollups of numeric readings for the UTC hours starting in [from, to), in time order;
	// an unknown property yields none and an unknown entity fails with ErrNotFound.
	Hourly(ctx context.Context, id core.EntityID, property string, from, to time.Time) ([]core.HourlyBucket, error)
}
