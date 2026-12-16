// Package sqlite is an EntityStore and HistoryStore backed by SQLite through a pure-Go driver.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

const schema = `
CREATE TABLE IF NOT EXISTS entities (
	id         TEXT PRIMARY KEY,
	type       TEXT NOT NULL,
	place      TEXT,
	updated_at INTEGER
);
CREATE TABLE IF NOT EXISTS series (
	id        INTEGER PRIMARY KEY,
	entity_id TEXT NOT NULL REFERENCES entities (id),
	property  TEXT NOT NULL,
	unit      TEXT NOT NULL,
	UNIQUE (entity_id, property)
);
CREATE TABLE IF NOT EXISTS latest (
	series_id   INTEGER PRIMARY KEY REFERENCES series (id),
	observed_at INTEGER NOT NULL,
	value_num   REAL,
	value_json  TEXT
);
CREATE TABLE IF NOT EXISTS history (
	series_id   INTEGER NOT NULL REFERENCES series (id),
	observed_at INTEGER NOT NULL,
	value_num   REAL,
	value_json  TEXT,
	PRIMARY KEY (series_id, observed_at)
);
CREATE TABLE IF NOT EXISTS history_hourly (
	series_id INTEGER NOT NULL REFERENCES series (id),
	hour      INTEGER NOT NULL,
	avg       REAL NOT NULL,
	min       REAL NOT NULL,
	max       REAL NOT NULL,
	count     INTEGER NOT NULL,
	PRIMARY KEY (series_id, hour)
);
CREATE TABLE IF NOT EXISTS relationships (
	from_id TEXT NOT NULL REFERENCES entities (id),
	name    TEXT NOT NULL,
	to_id   TEXT NOT NULL,
	PRIMARY KEY (from_id, name)
);
CREATE TABLE IF NOT EXISTS subscriptions (
	id   TEXT PRIMARY KEY,
	body TEXT NOT NULL
);
`

// Store is an EntityStore and HistoryStore backed by a SQLite database; it is safe for concurrent use.
type Store struct {
	db *sql.DB
}

// Open opens the SQLite database at dsn with foreign keys enforced and creates the tables it needs.
func Open(ctx context.Context, dsn string) (*Store, error) {
	separator := "?"
	if strings.Contains(dsn, "?") {
		separator = "&"
	}
	// foreign_keys is per connection, so it goes in the DSN, which the driver applies to every new connection.
	db, err := sql.Open("sqlite", dsn+separator+"_pragma=foreign_keys(1)")
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Each connection to ":memory:" is a separate database, and SQLite allows one writer anyway.
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, schema); err != nil {
		return nil, errors.Join(fmt.Errorf("create schema: %w", err), db.Close())
	}
	return &Store{db: db}, nil
}

// Close closes the database.
func (s *Store) Close() error {
	return s.db.Close()
}

// Get returns the entity with id and the current value of each property.
func (s *Store) Get(ctx context.Context, id core.EntityID) (core.Entity, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return core.Entity{}, fmt.Errorf("begin: %w", err)
	}
	defer rollback(tx)
	e, err := readEntityHeader(ctx, tx, id)
	if err != nil {
		return core.Entity{}, err
	}
	e.Properties, err = readProperties(ctx, tx, id)
	if err != nil {
		return core.Entity{}, err
	}
	return e, nil
}

func readEntityHeader(ctx context.Context, tx *sql.Tx, id core.EntityID) (core.Entity, error) {
	var encodedPlace sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT place FROM entities WHERE id = ?`, id.String()).Scan(&encodedPlace)
	if errors.Is(err, sql.ErrNoRows) {
		return core.Entity{}, fmt.Errorf("%w: %s", store.ErrNotFound, id)
	}
	if err != nil {
		return core.Entity{}, fmt.Errorf("find entity %s: %w", id, err)
	}
	place, anchor, err := decodePlace(encodedPlace)
	if err != nil {
		return core.Entity{}, fmt.Errorf("read entity %s: %w", id, err)
	}
	relationships, err := readRelationships(ctx, tx, id)
	if err != nil {
		return core.Entity{}, err
	}
	return core.Entity{ID: id, Relationships: relationships, Place: place, Anchor: anchor}, nil
}

// Create stores e with its properties, relationships, place and anchor.
func (s *Store) Create(ctx context.Context, e core.Entity) error {
	if err := core.ValidateEntity(e); err != nil {
		return fmt.Errorf("create %s: %w", e.ID, err)
	}
	place, err := encodePlace(e)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer rollback(tx)
	res, err := tx.ExecContext(ctx,
		`INSERT INTO entities (id, type, place) VALUES (?, ?, ?) ON CONFLICT (id) DO NOTHING`,
		e.ID.String(), e.ID.Type(), place)
	if err != nil {
		return fmt.Errorf("insert entity %s: %w", e.ID, err)
	}
	inserted, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("insert entity %s: %w", e.ID, err)
	}
	if inserted == 0 {
		return fmt.Errorf("%w: %s", store.ErrAlreadyExists, e.ID)
	}
	for name, p := range e.Properties {
		if err := writeLatest(ctx, tx, e.ID, name, p); err != nil {
			return err
		}
	}
	if err := writeRelationships(ctx, tx, e); err != nil {
		return err
	}
	return commit(tx)
}

// Apply applies changes in order in one transaction and stores nothing if any change fails.
func (s *Store) Apply(ctx context.Context, changes []core.Change) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer rollback(tx)
	for _, c := range changes {
		e, err := readEntityHeader(ctx, tx, c.EntityID)
		if err != nil {
			return err
		}
		// Applying without properties runs only core's change validation; the late-data rule lives in writeLatest.
		if _, err := core.Apply(e, c); err != nil {
			return fmt.Errorf("apply %s: %w", c.EntityID, err)
		}
		if err := writeLatest(ctx, tx, c.EntityID, c.Name, c.Property); err != nil {
			return err
		}
	}
	return commit(tx)
}

func requireEntity(ctx context.Context, tx *sql.Tx, id core.EntityID) error {
	var found int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM entities WHERE id = ?`, id.String()).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s", store.ErrNotFound, id)
	}
	if err != nil {
		return fmt.Errorf("find entity %s: %w", id, err)
	}
	return nil
}

func readProperties(ctx context.Context, tx *sql.Tx, id core.EntityID) (map[string]core.Property, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT s.property, s.unit, l.observed_at, l.value_num, l.value_json
		FROM series s JOIN latest l ON l.series_id = s.id
		WHERE s.entity_id = ?`, id.String())
	if err != nil {
		return nil, fmt.Errorf("read properties of %s: %w", id, err)
	}
	defer rows.Close()
	properties := make(map[string]core.Property)
	for rows.Next() {
		var (
			name, unit string
			observedAt int64
			number     sql.NullFloat64
			encoded    sql.NullString
		)
		if err := rows.Scan(&name, &unit, &observedAt, &number, &encoded); err != nil {
			return nil, fmt.Errorf("read properties of %s: %w", id, err)
		}
		value, err := decodeValue(number, encoded)
		if err != nil {
			return nil, fmt.Errorf("read %s of %s: %w", name, id, err)
		}
		properties[name] = core.Property{Value: value, Unit: unit, ObservedAt: time.Unix(0, observedAt).UTC()}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read properties of %s: %w", id, err)
	}
	return properties, nil
}

func writeRelationships(ctx context.Context, tx *sql.Tx, e core.Entity) error {
	if parent, ok := e.Relationships[core.IsPartOf]; ok {
		if err := requireEntity(ctx, tx, parent); err != nil {
			return fmt.Errorf("create %s: parent: %w", e.ID, err)
		}
	}
	for name, target := range e.Relationships {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO relationships (from_id, name, to_id) VALUES (?, ?, ?)`, e.ID.String(), name, target.String())
		if err != nil {
			return fmt.Errorf("insert relationship %s of %s: %w", name, e.ID, err)
		}
	}
	return nil
}

func readRelationships(ctx context.Context, tx *sql.Tx, id core.EntityID) (map[string]core.EntityID, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name, to_id FROM relationships WHERE from_id = ?`, id.String())
	if err != nil {
		return nil, fmt.Errorf("read relationships of %s: %w", id, err)
	}
	defer rows.Close()
	var relationships map[string]core.EntityID
	for rows.Next() {
		var name, target string
		if err := rows.Scan(&name, &target); err != nil {
			return nil, fmt.Errorf("read relationships of %s: %w", id, err)
		}
		targetID, err := core.ParseEntityID(target)
		if err != nil {
			return nil, fmt.Errorf("read relationship %s of %s: %w", name, id, err)
		}
		if relationships == nil {
			relationships = make(map[string]core.EntityID)
		}
		relationships[name] = targetID
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read relationships of %s: %w", id, err)
	}
	return relationships, nil
}

func writeLatest(ctx context.Context, tx *sql.Tx, id core.EntityID, name string, p core.Property) error {
	number, encoded, err := encodeValue(p.Value)
	if err != nil {
		return fmt.Errorf("write %s of %s: %w", name, id, err)
	}
	seriesID, err := ensureSeries(ctx, tx, id, name, p.Unit)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `
		INSERT INTO latest (series_id, observed_at, value_num, value_json) VALUES (?, ?, ?, ?)
		ON CONFLICT (series_id) DO UPDATE
		SET observed_at = excluded.observed_at, value_num = excluded.value_num, value_json = excluded.value_json
		WHERE excluded.observed_at > latest.observed_at`,
		seriesID, p.ObservedAt.UnixNano(), number, encoded)
	if err != nil {
		return fmt.Errorf("write %s of %s: %w", name, id, err)
	}
	written, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("write %s of %s: %w", name, id, err)
	}
	if written == 0 {
		return nil
	}
	// The unit belongs to the current value, so a late reading must not change it.
	if _, err := tx.ExecContext(ctx, `UPDATE series SET unit = ? WHERE id = ?`, p.Unit, seriesID); err != nil {
		return fmt.Errorf("write unit of %s of %s: %w", name, id, err)
	}
	return nil
}

func ensureSeries(ctx context.Context, tx *sql.Tx, id core.EntityID, name, unit string) (int64, error) {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO series (entity_id, property, unit) VALUES (?, ?, ?) ON CONFLICT (entity_id, property) DO NOTHING`,
		id.String(), name, unit)
	if err != nil {
		return 0, fmt.Errorf("insert series %s of %s: %w", name, id, err)
	}
	var seriesID int64
	err = tx.QueryRowContext(ctx,
		`SELECT id FROM series WHERE entity_id = ? AND property = ?`, id.String(), name).Scan(&seriesID)
	if err != nil {
		return 0, fmt.Errorf("find series %s of %s: %w", name, id, err)
	}
	return seriesID, nil
}

func commit(tx *sql.Tx) error {
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// rollback is deferred after every BeginTx; after a commit it is a no-op that returns sql.ErrTxDone.
func rollback(tx *sql.Tx) {
	_ = tx.Rollback()
}
