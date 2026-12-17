// Package postgres is an EntityStore and HistoryStore backed by PostgreSQL.
package postgres

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

// ErrInvalidURL reports a connection URL that cannot be parsed; it leaves out the URL, which may hold a password.
var ErrInvalidURL = errors.New("invalid Postgres URL: want postgres://user:password@host/database with special characters escaped")

const (
	maxOpenConns = 10
	// setupLock is the advisory lock that serializes table and partition creation, which IF NOT EXISTS alone does not.
	setupLock = 0x67656d656c
)

// Times are Unix nanoseconds because timestamptz drops them, and value_json is text because jsonb rejects NUL.
const schema = `
CREATE TABLE IF NOT EXISTS entities (
	id         TEXT PRIMARY KEY,
	type       TEXT NOT NULL,
	place      TEXT,
	updated_at BIGINT
);
CREATE TABLE IF NOT EXISTS series (
	id        BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	entity_id TEXT NOT NULL REFERENCES entities (id),
	property  TEXT NOT NULL,
	unit      TEXT NOT NULL,
	UNIQUE (entity_id, property)
);
CREATE TABLE IF NOT EXISTS latest (
	series_id   BIGINT PRIMARY KEY REFERENCES series (id),
	observed_at BIGINT NOT NULL,
	value_num   DOUBLE PRECISION,
	value_json  TEXT
);
-- No foreign key to series: attaching a partition would then lock series and deadlock with writers.
CREATE TABLE IF NOT EXISTS history (
	series_id   BIGINT NOT NULL,
	observed_at BIGINT NOT NULL,
	value_num   DOUBLE PRECISION,
	value_json  TEXT,
	PRIMARY KEY (series_id, observed_at)
) PARTITION BY RANGE (observed_at);
CREATE TABLE IF NOT EXISTS history_hourly (
	series_id BIGINT NOT NULL REFERENCES series (id),
	hour      BIGINT NOT NULL,
	avg       DOUBLE PRECISION NOT NULL,
	min       DOUBLE PRECISION NOT NULL,
	max       DOUBLE PRECISION NOT NULL,
	count     BIGINT NOT NULL,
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

// Store is an EntityStore and HistoryStore backed by a PostgreSQL database; it is safe for concurrent use.
type Store struct {
	db *sql.DB
}

// ValidateURL reports a connection URL that Open could not parse.
func ValidateURL(url string) error {
	_, err := parseURL(url)
	return err
}

// parseURL refuses what pgx accepts but reads wrongly, since the password would then end up in error messages:
// anything else than a postgres URL, and a password with an unescaped '@' or '/', which moves into the host or database.
func parseURL(url string) (*pgx.ConnConfig, error) {
	if !strings.HasPrefix(url, "postgres://") && !strings.HasPrefix(url, "postgresql://") {
		return nil, ErrInvalidURL
	}
	config, err := pgx.ParseConfig(url)
	if err != nil || strings.Contains(config.Host+config.Database, "@") {
		return nil, ErrInvalidURL
	}
	for _, fallback := range config.Fallbacks {
		if strings.Contains(fallback.Host, "@") {
			return nil, ErrInvalidURL
		}
	}
	return config, nil
}

// Open connects to the PostgreSQL database at url and creates the tables it needs.
func Open(ctx context.Context, url string) (*Store, error) {
	config, err := parseURL(url)
	if err != nil {
		return nil, err
	}
	db := stdlib.OpenDB(*config)
	db.SetMaxOpenConns(maxOpenConns)
	db.SetMaxIdleConns(maxOpenConns)
	s := &Store{db: db}
	err = s.setup(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, schema)
		return err
	})
	if err != nil {
		return nil, errors.Join(fmt.Errorf("create schema: %w", err), db.Close())
	}
	return s, nil
}

// setup calls run in a transaction while no other Gemel process or goroutine creates tables.
func (s *Store) setup(ctx context.Context, run func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer rollback(tx)
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, setupLock); err != nil {
		return fmt.Errorf("lock: %w", err)
	}
	if err := run(tx); err != nil {
		return err
	}
	return commit(tx)
}

// Close closes the connections.
func (s *Store) Close() error {
	return s.db.Close()
}

// Get returns the entity with id and the current value of each property.
func (s *Store) Get(ctx context.Context, id core.EntityID) (core.Entity, error) {
	// Repeatable read gives the three queries one snapshot.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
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
	err := tx.QueryRowContext(ctx, `SELECT place FROM entities WHERE id = $1`, id.String()).Scan(&encodedPlace)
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
		`INSERT INTO entities (id, type, place) VALUES ($1, $2, $3) ON CONFLICT (id) DO NOTHING`,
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
	if err := writeProperties(ctx, tx, e); err != nil {
		return err
	}
	if err := writeRelationships(ctx, tx, e); err != nil {
		return err
	}
	return commit(tx)
}

func writeProperties(ctx context.Context, tx *sql.Tx, e core.Entity) error {
	if len(e.Properties) == 0 {
		return nil
	}
	changes := make([]core.Change, 0, len(e.Properties))
	for name, p := range e.Properties {
		changes = append(changes, core.Change{EntityID: e.ID, Name: name, Property: p})
	}
	seriesIDs, err := lockSeries(ctx, tx, changes)
	if err != nil {
		return err
	}
	return writeLatest(ctx, tx, seriesIDs, changes)
}

// Apply applies changes in order in one transaction and stores nothing if any change fails.
func (s *Store) Apply(ctx context.Context, changes []core.Change) error {
	return s.write(ctx, changes, writeLatest)
}

// write validates changes, locks their series and calls writeAll, in one transaction. Every step sends the
// whole batch at once, because one round trip for each change would take longer than ingest waits.
func (s *Store) write(ctx context.Context, changes []core.Change, writeAll func(context.Context, *sql.Tx, map[seriesKey]int64, []core.Change) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer rollback(tx)
	if err := validateChanges(ctx, tx, changes); err != nil {
		return err
	}
	seriesIDs, err := lockSeries(ctx, tx, changes)
	if err != nil {
		return err
	}
	if err := writeAll(ctx, tx, seriesIDs, changes); err != nil {
		return err
	}
	return commit(tx)
}

func validateChanges(ctx context.Context, tx *sql.Tx, changes []core.Change) error {
	seen := make(map[core.EntityID]bool)
	var ids []string
	for _, c := range changes {
		if !seen[c.EntityID] {
			seen[c.EntityID] = true
			ids = append(ids, c.EntityID.String())
		}
	}
	entities, err := listHeaders(ctx, tx, `SELECT id, place FROM entities WHERE id = ANY($1)`, ids)
	if err != nil {
		return err
	}
	byID := indexByID(entities)
	if err := addRelationships(ctx, tx, byID, `SELECT from_id, name, to_id FROM relationships WHERE from_id = ANY($1)`, ids); err != nil {
		return err
	}
	for _, c := range changes {
		e, ok := byID[c.EntityID.String()]
		if !ok {
			return fmt.Errorf("%w: %s", store.ErrNotFound, c.EntityID)
		}
		// Applying without properties runs only core's change validation; the late-data rule lives in writeLatest.
		if _, err := core.Apply(*e, c); err != nil {
			return fmt.Errorf("change %s: %w", c.EntityID, err)
		}
	}
	return nil
}

type seriesKey struct {
	entityID string
	property string
}

func keyOf(c core.Change) seriesKey {
	return seriesKey{entityID: c.EntityID.String(), property: c.Name}
}

// lockSeries returns the series ID of every change, creating missing series. The sorted order keeps
// concurrent batches from deadlocking, and the locks make the hourly read-then-write safe.
func lockSeries(ctx context.Context, tx *sql.Tx, changes []core.Change) (map[seriesKey]int64, error) {
	sorted := slices.SortedStableFunc(slices.Values(changes), func(a, b core.Change) int {
		return cmp.Or(cmp.Compare(a.EntityID.String(), b.EntityID.String()), cmp.Compare(a.Name, b.Name))
	})
	sorted = slices.CompactFunc(sorted, func(a, b core.Change) bool { return keyOf(a) == keyOf(b) })
	var entityIDs, properties, units []string
	for _, c := range sorted {
		entityIDs = append(entityIDs, c.EntityID.String())
		properties = append(properties, c.Name)
		units = append(units, c.Property.Unit)
	}
	// The update changes nothing: it locks an existing row and makes RETURNING yield its ID.
	rows, err := tx.QueryContext(ctx, `
		INSERT INTO series (entity_id, property, unit)
		SELECT entity_id, property, unit
		FROM unnest($1::text[], $2::text[], $3::text[]) WITH ORDINALITY AS input (entity_id, property, unit, n)
		ORDER BY n
		ON CONFLICT (entity_id, property) DO UPDATE SET unit = series.unit
		RETURNING id, entity_id, property`, entityIDs, properties, units)
	if err != nil {
		return nil, fmt.Errorf("lock series: %w", err)
	}
	defer rows.Close()
	ids := make(map[seriesKey]int64, len(sorted))
	for rows.Next() {
		var (
			id                 int64
			entityID, property string
		)
		if err := rows.Scan(&id, &entityID, &property); err != nil {
			return nil, fmt.Errorf("lock series: %w", err)
		}
		ids[seriesKey{entityID: entityID, property: property}] = id
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("lock series: %w", err)
	}
	return ids, nil
}

func requireEntity(ctx context.Context, tx *sql.Tx, id core.EntityID) error {
	var found int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM entities WHERE id = $1`, id.String()).Scan(&found)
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
		WHERE s.entity_id = $1`, id.String())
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
			`INSERT INTO relationships (from_id, name, to_id) VALUES ($1, $2, $3)`, e.ID.String(), name, target.String())
		if err != nil {
			return fmt.Errorf("insert relationship %s of %s: %w", name, e.ID, err)
		}
	}
	return nil
}

func readRelationships(ctx context.Context, tx *sql.Tx, id core.EntityID) (map[string]core.EntityID, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name, to_id FROM relationships WHERE from_id = $1`, id.String())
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

func writeLatest(ctx context.Context, tx *sql.Tx, seriesIDs map[seriesKey]int64, changes []core.Change) error {
	// One statement cannot update a row twice, so only the change that wins each series is sent.
	newest := make(map[int64]core.Change, len(seriesIDs))
	for _, c := range changes {
		id := seriesIDs[keyOf(c)]
		if current, ok := newest[id]; !ok || c.Property.ObservedAt.After(current.Property.ObservedAt) {
			newest[id] = c
		}
	}
	var (
		readings columns
		units    []string
	)
	for id, c := range newest {
		if err := readings.add(id, c); err != nil {
			return err
		}
		units = append(units, c.Property.Unit)
	}
	// The unit belongs to the current value, so a late reading must not change it.
	_, err := tx.ExecContext(ctx, `
		WITH input AS (
			SELECT * FROM unnest($1::bigint[], $2::bigint[], $3::float8[], $4::text[], $5::text[])
				AS input (series_id, observed_at, value_num, value_json, unit)
		), written AS (
			INSERT INTO latest (series_id, observed_at, value_num, value_json)
			SELECT series_id, observed_at, value_num, value_json FROM input
			ON CONFLICT (series_id) DO UPDATE
			SET observed_at = excluded.observed_at, value_num = excluded.value_num, value_json = excluded.value_json
			WHERE excluded.observed_at > latest.observed_at
			RETURNING series_id
		)
		UPDATE series SET unit = input.unit
		FROM input JOIN written USING (series_id)
		WHERE series.id = input.series_id AND series.unit <> input.unit`,
		readings.seriesIDs, readings.observedAt, readings.numbers, readings.encoded, units)
	if err != nil {
		return fmt.Errorf("write current values: %w", err)
	}
	return nil
}

// columns holds readings as one array for each column, the form unnest takes. NULL is a nil pointer,
// because pgx cannot encode arrays of sql.Null types in the modes used behind PgBouncer.
type columns struct {
	seriesIDs, observedAt []int64
	numbers               []*float64
	encoded               []*string
}

func (r *columns) add(seriesID int64, c core.Change) error {
	number, encoded, err := encodeValue(c.Property.Value)
	if err != nil {
		return fmt.Errorf("write %s of %s: %w", c.Name, c.EntityID, err)
	}
	r.seriesIDs = append(r.seriesIDs, seriesID)
	r.observedAt = append(r.observedAt, c.Property.ObservedAt.UnixNano())
	if number.Valid {
		r.numbers, r.encoded = append(r.numbers, &number.Float64), append(r.encoded, nil)
	} else {
		r.numbers, r.encoded = append(r.numbers, nil), append(r.encoded, &encoded.String)
	}
	return nil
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
