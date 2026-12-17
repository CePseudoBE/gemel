package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

const week = 7 * 24 * time.Hour

// firstWeek is a Monday; older readings share one partition, so a sender with absurd dates cannot create thousands.
var firstWeek = time.Date(2020, 1, 6, 0, 0, 0, 0, time.UTC)

// maxAppendTries is how often Append runs when a partition attached a moment ago is not visible yet.
const maxAppendTries = 5

// Append stores the readings in changes that are not stored yet, in one transaction, and rolls the new numbers into history_hourly.
func (s *Store) Append(ctx context.Context, changes []core.Change) error {
	if err := s.ensurePartitions(ctx, changes); err != nil {
		return err
	}
	var err error
	for range maxAppendTries {
		if err = s.write(ctx, changes, appendReadings); !isMissingPartition(err) {
			return err
		}
	}
	return err
}

// isMissingPartition relies on history having no CHECK constraint, the other cause of this error code.
func isMissingPartition(err error) bool {
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	return ok && pgErr.Code == "23514"
}

// ensurePartitions creates the missing partitions before the transaction of Append, so that they are
// visible to every writer even if that transaction fails.
func (s *Store) ensurePartitions(ctx context.Context, changes []core.Change) error {
	checked := make(map[string]bool)
	for _, c := range changes {
		if err := core.ValidateProperty(c.Property); err != nil {
			return fmt.Errorf("change %s: %w", c.EntityID, err)
		}
		name, from, to := partitionOf(c.Property.ObservedAt)
		if checked[name] {
			continue
		}
		checked[name] = true
		attached, err := isAttached(ctx, s.db, name)
		if err != nil {
			return err
		}
		if attached {
			continue
		}
		if err := s.createPartition(ctx, name, from, to); err != nil {
			return fmt.Errorf("create partition %s: %w", name, err)
		}
	}
	return nil
}

// createPartition attaches a new table, because CREATE TABLE PARTITION OF would wait for every open reader
// of history, such as a backup, and block all others meanwhile.
func (s *Store) createPartition(ctx context.Context, name, from, to string) error {
	return s.setup(ctx, func(tx *sql.Tx) error {
		attached, err := isAttached(ctx, tx, name)
		if err != nil || attached {
			return err
		}
		if _, err := tx.ExecContext(ctx, "CREATE TABLE "+name+" (LIKE history INCLUDING ALL)"); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "ALTER TABLE history ATTACH PARTITION "+name+" FOR VALUES FROM ("+from+") TO ("+to+")")
		return err
	})
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func isAttached(ctx context.Context, q queryer, name string) (bool, error) {
	var attached bool
	err := q.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
			WHERE i.inhparent = 'history'::regclass AND c.relname = $1
		)`, name).Scan(&attached)
	if err != nil {
		return false, fmt.Errorf("find partition %s: %w", name, err)
	}
	return attached, nil
}

// partitionOf returns the name and the SQL bounds of the history partition that holds at.
func partitionOf(at time.Time) (name, from, to string) {
	if at.Before(firstWeek) {
		return "history_before_2020", "MINVALUE", nanos(firstWeek)
	}
	start := firstWeek.Add(at.Sub(firstWeek).Truncate(week))
	name = "history_" + start.Format("20060102")
	end := start.Add(week)
	if end.After(time.Unix(0, math.MaxInt64)) {
		return name, nanos(start), "MAXVALUE"
	}
	return name, nanos(start), nanos(end)
}

func nanos(t time.Time) string {
	return strconv.FormatInt(t.UnixNano(), 10)
}

type readingKey struct {
	seriesID, observedAt int64
}

func appendReadings(ctx context.Context, tx *sql.Tx, seriesIDs map[seriesKey]int64, changes []core.Change) error {
	var readings columns
	for _, c := range changes {
		if err := readings.add(seriesIDs[keyOf(c)], c); err != nil {
			return err
		}
	}
	inserted, err := insertReadings(ctx, tx, readings)
	if err != nil {
		return err
	}
	added := make(map[bucketKey][]float64)
	for i, number := range readings.numbers {
		key := readingKey{seriesID: readings.seriesIDs[i], observedAt: readings.observedAt[i]}
		if !inserted[key] {
			continue
		}
		// Only the first of two readings with one time was stored.
		delete(inserted, key)
		if number != nil {
			bucket := bucketKey{seriesID: key.seriesID, hour: core.Hour(changes[i].Property.ObservedAt).UnixNano()}
			added[bucket] = append(added[bucket], *number)
		}
	}
	return rollUp(ctx, tx, added)
}

// insertReadings returns the readings that were not stored yet.
func insertReadings(ctx context.Context, tx *sql.Tx, readings columns) (map[readingKey]bool, error) {
	rows, err := tx.QueryContext(ctx, `
		INSERT INTO history (series_id, observed_at, value_num, value_json)
		SELECT series_id, observed_at, value_num, value_json
		FROM unnest($1::bigint[], $2::bigint[], $3::float8[], $4::text[]) WITH ORDINALITY
			AS input (series_id, observed_at, value_num, value_json, n)
		ORDER BY n
		ON CONFLICT (series_id, observed_at) DO NOTHING
		RETURNING series_id, observed_at`,
		readings.seriesIDs, readings.observedAt, readings.numbers, readings.encoded)
	if err != nil {
		return nil, fmt.Errorf("append readings: %w", err)
	}
	defer rows.Close()
	inserted := make(map[readingKey]bool, len(readings.seriesIDs))
	for rows.Next() {
		var key readingKey
		if err := rows.Scan(&key.seriesID, &key.observedAt); err != nil {
			return nil, fmt.Errorf("append readings: %w", err)
		}
		inserted[key] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("append readings: %w", err)
	}
	return inserted, nil
}

type bucketKey struct {
	seriesID, hour int64
}

func rollUp(ctx context.Context, tx *sql.Tx, added map[bucketKey][]float64) error {
	if len(added) == 0 {
		return nil
	}
	buckets, err := readBuckets(ctx, tx, slices.Collect(maps.Keys(added)))
	if err != nil {
		return err
	}
	var (
		seriesIDs, hours, counts []int64
		avgs, mins, maxs         []float64
	)
	for key, numbers := range added {
		bucket := buckets[key]
		for _, v := range numbers {
			bucket = bucket.Add(v)
		}
		seriesIDs, hours, counts = append(seriesIDs, key.seriesID), append(hours, key.hour), append(counts, int64(bucket.Count))
		avgs, mins, maxs = append(avgs, bucket.Avg), append(mins, bucket.Min), append(maxs, bucket.Max)
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO history_hourly (series_id, hour, avg, min, max, count)
		SELECT * FROM unnest($1::bigint[], $2::bigint[], $3::float8[], $4::float8[], $5::float8[], $6::bigint[])
		ON CONFLICT (series_id, hour) DO UPDATE
		SET avg = excluded.avg, min = excluded.min, max = excluded.max, count = excluded.count`,
		seriesIDs, hours, avgs, mins, maxs, counts)
	if err != nil {
		return fmt.Errorf("write hourly rollups: %w", err)
	}
	return nil
}

func readBuckets(ctx context.Context, tx *sql.Tx, keys []bucketKey) (map[bucketKey]core.HourlyBucket, error) {
	var seriesIDs, hours []int64
	for _, key := range keys {
		seriesIDs, hours = append(seriesIDs, key.seriesID), append(hours, key.hour)
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT r.series_id, r.hour, r.avg, r.min, r.max, r.count
		FROM history_hourly r JOIN unnest($1::bigint[], $2::bigint[]) AS input (series_id, hour) USING (series_id, hour)`,
		seriesIDs, hours)
	if err != nil {
		return nil, fmt.Errorf("read hourly rollups: %w", err)
	}
	defer rows.Close()
	buckets := make(map[bucketKey]core.HourlyBucket, len(keys))
	for rows.Next() {
		var (
			key bucketKey
			b   core.HourlyBucket
		)
		if err := rows.Scan(&key.seriesID, &key.hour, &b.Avg, &b.Min, &b.Max, &b.Count); err != nil {
			return nil, fmt.Errorf("read hourly rollups: %w", err)
		}
		buckets[key] = b
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read hourly rollups: %w", err)
	}
	return buckets, nil
}

// Range returns at most limit readings of property observed in [from, to), earliest first.
func (s *Store) Range(ctx context.Context, id core.EntityID, property string, from, to time.Time, limit int) ([]store.Point, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer rollback(tx)
	if err := requireEntity(ctx, tx, id); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT h.observed_at, h.value_num, h.value_json
		FROM history h JOIN series s ON s.id = h.series_id
		WHERE s.entity_id = $1 AND s.property = $2 AND h.observed_at >= $3 AND h.observed_at < $4
		ORDER BY h.observed_at
		LIMIT $5`,
		id.String(), property, clampedUnixNano(from), clampedUnixNano(to), max(limit, 0))
	if err != nil {
		return nil, fmt.Errorf("read history of %s %s: %w", id, property, err)
	}
	defer rows.Close()
	var points []store.Point
	for rows.Next() {
		var (
			observedAt int64
			number     sql.NullFloat64
			encoded    sql.NullString
		)
		if err := rows.Scan(&observedAt, &number, &encoded); err != nil {
			return nil, fmt.Errorf("read history of %s %s: %w", id, property, err)
		}
		value, err := decodeValue(number, encoded)
		if err != nil {
			return nil, fmt.Errorf("read history of %s %s: %w", id, property, err)
		}
		points = append(points, store.Point{ObservedAt: time.Unix(0, observedAt).UTC(), Value: value})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read history of %s %s: %w", id, property, err)
	}
	return points, nil
}

// Hourly returns the rollups of property for the hours starting in [from, to) in time order.
func (s *Store) Hourly(ctx context.Context, id core.EntityID, property string, from, to time.Time) ([]core.HourlyBucket, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer rollback(tx)
	if err := requireEntity(ctx, tx, id); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT r.hour, r.avg, r.min, r.max, r.count
		FROM history_hourly r JOIN series s ON s.id = r.series_id
		WHERE s.entity_id = $1 AND s.property = $2 AND r.hour >= $3 AND r.hour < $4
		ORDER BY r.hour`,
		id.String(), property, clampedUnixNano(from), clampedUnixNano(to))
	if err != nil {
		return nil, fmt.Errorf("read hourly history of %s %s: %w", id, property, err)
	}
	defer rows.Close()
	var buckets []core.HourlyBucket
	for rows.Next() {
		var (
			hour int64
			b    core.HourlyBucket
		)
		if err := rows.Scan(&hour, &b.Avg, &b.Min, &b.Max, &b.Count); err != nil {
			return nil, fmt.Errorf("read hourly history of %s %s: %w", id, property, err)
		}
		b.Hour = time.Unix(0, hour).UTC()
		buckets = append(buckets, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read hourly history of %s %s: %w", id, property, err)
	}
	return buckets, nil
}

// clampedUnixNano keeps query bounds outside the int64 nanosecond range from wrapping around.
func clampedUnixNano(t time.Time) int64 {
	switch {
	case t.Before(time.Unix(0, math.MinInt64)):
		return math.MinInt64
	case t.After(time.Unix(0, math.MaxInt64)):
		return math.MaxInt64
	}
	return t.UnixNano()
}
