package sqlite

import (
	"context"
	"database/sql"
	"fmt"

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
	if _, err := tx.ExecContext(ctx, `UPDATE entities SET place = ? WHERE id = ?`, place, e.ID.String()); err != nil {
		return fmt.Errorf("write place: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM relationships WHERE from_id = ?`, e.ID.String()); err != nil {
		return fmt.Errorf("replace relationships: %w", err)
	}
	if err := writeRelationships(ctx, tx, e); err != nil {
		return err
	}
	for name, p := range e.Properties {
		// writeLatest would keep a current value that is newer than the model's.
		_, err := tx.ExecContext(ctx,
			`DELETE FROM latest WHERE series_id IN (SELECT id FROM series WHERE entity_id = ? AND property = ?)`, e.ID.String(), name)
		if err != nil {
			return fmt.Errorf("replace %s: %w", name, err)
		}
		if err := writeLatest(ctx, tx, e.ID, name, p); err != nil {
			return err
		}
	}
	return nil
}
