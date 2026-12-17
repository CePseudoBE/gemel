package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/CePseudoBE/gemel/core"
)

// List returns every entity with its current values, ordered by ID.
func (s *Store) List(ctx context.Context) ([]core.Entity, error) {
	// Repeatable read gives the three queries one snapshot.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer rollback(tx)
	entities, err := listHeaders(ctx, tx, `SELECT id, place FROM entities ORDER BY id COLLATE "C"`)
	if err != nil {
		return nil, err
	}
	byID := indexByID(entities)
	if err := addRelationships(ctx, tx, byID, `SELECT from_id, name, to_id FROM relationships`); err != nil {
		return nil, err
	}
	if err := addProperties(ctx, tx, byID); err != nil {
		return nil, err
	}
	return entities, nil
}

func indexByID(entities []core.Entity) map[string]*core.Entity {
	byID := make(map[string]*core.Entity, len(entities))
	for i := range entities {
		byID[entities[i].ID.String()] = &entities[i]
	}
	return byID
}

func listHeaders(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]core.Entity, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list entities: %w", err)
	}
	defer rows.Close()
	var entities []core.Entity
	for rows.Next() {
		var (
			id    string
			place sql.NullString
		)
		if err := rows.Scan(&id, &place); err != nil {
			return nil, fmt.Errorf("list entities: %w", err)
		}
		e := core.Entity{Properties: make(map[string]core.Property)}
		if e.ID, err = core.ParseEntityID(id); err != nil {
			return nil, fmt.Errorf("list entities: %w", err)
		}
		if e.Place, e.Anchor, err = decodePlace(place); err != nil {
			return nil, fmt.Errorf("read entity %s: %w", id, err)
		}
		entities = append(entities, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list entities: %w", err)
	}
	return entities, nil
}

func addRelationships(ctx context.Context, tx *sql.Tx, byID map[string]*core.Entity, query string, args ...any) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("list relationships: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, name, target string
		if err := rows.Scan(&id, &name, &target); err != nil {
			return fmt.Errorf("list relationships: %w", err)
		}
		targetID, err := core.ParseEntityID(target)
		if err != nil {
			return fmt.Errorf("read relationship %s of %s: %w", name, id, err)
		}
		e := byID[id]
		if e.Relationships == nil {
			e.Relationships = make(map[string]core.EntityID)
		}
		e.Relationships[name] = targetID
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("list relationships: %w", err)
	}
	return nil
}

func addProperties(ctx context.Context, tx *sql.Tx, byID map[string]*core.Entity) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT s.entity_id, s.property, s.unit, l.observed_at, l.value_num, l.value_json
		FROM series s JOIN latest l ON l.series_id = s.id`)
	if err != nil {
		return fmt.Errorf("list properties: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id, name, unit string
			observedAt     int64
			number         sql.NullFloat64
			encoded        sql.NullString
		)
		if err := rows.Scan(&id, &name, &unit, &observedAt, &number, &encoded); err != nil {
			return fmt.Errorf("list properties: %w", err)
		}
		value, err := decodeValue(number, encoded)
		if err != nil {
			return fmt.Errorf("read %s of %s: %w", name, id, err)
		}
		byID[id].Properties[name] = core.Property{Value: value, Unit: unit, ObservedAt: time.Unix(0, observedAt).UTC()}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("list properties: %w", err)
	}
	return nil
}
