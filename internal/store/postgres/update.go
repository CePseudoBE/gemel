package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"

	"github.com/CePseudoBE/gemel/core"
)

// Update revises stored entities in one transaction and changes nothing if any of them fails.
func (s *Store) Update(ctx context.Context, entities []core.Entity) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer rollback(tx)
	for _, e := range entities {
		if err := updateEntity(ctx, tx, e); err != nil {
			return fmt.Errorf("update %s: %w", e.ID, err)
		}
	}
	if err := replaceProperties(ctx, tx, entities); err != nil {
		return err
	}
	return commit(tx)
}

func updateEntity(ctx context.Context, tx *sql.Tx, e core.Entity) error {
	stored, err := readEntityHeader(ctx, tx, e.ID)
	if err != nil {
		return err
	}
	if stored.Properties, err = readProperties(ctx, tx, e.ID); err != nil {
		return err
	}
	if _, err := core.Revise(stored, e); err != nil {
		return err
	}
	place, err := encodePlace(e)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE entities SET place = $1 WHERE id = $2`, place, e.ID.String()); err != nil {
		return fmt.Errorf("write place: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM relationships WHERE from_id = $1`, e.ID.String()); err != nil {
		return fmt.Errorf("replace relationships: %w", err)
	}
	if err := writeRelationships(ctx, tx, e); err != nil {
		return err
	}
	return nil
}

// replaceProperties locks every series first and in the order of ingest, so that the two cannot deadlock.
func replaceProperties(ctx context.Context, tx *sql.Tx, entities []core.Entity) error {
	var changes []core.Change
	for _, e := range entities {
		for name, p := range e.Properties {
			changes = append(changes, core.Change{EntityID: e.ID, Name: name, Property: p})
		}
	}
	if len(changes) == 0 {
		return nil
	}
	seriesIDs, err := lockSeries(ctx, tx, changes)
	if err != nil {
		return err
	}
	// writeLatest would keep a current value that is newer than the model's.
	if _, err := tx.ExecContext(ctx, `DELETE FROM latest WHERE series_id = ANY($1)`, slices.Collect(maps.Values(seriesIDs))); err != nil {
		return fmt.Errorf("replace properties: %w", err)
	}
	return writeLatest(ctx, tx, seriesIDs, changes)
}
