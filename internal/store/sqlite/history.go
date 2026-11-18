package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

// Append stores the readings in changes that are not stored yet, in one transaction, and rolls the new numbers into history_hourly.
func (s *Store) Append(ctx context.Context, changes []core.Change) error {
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
		// Applying without properties runs only core's change validation, which also sees relationships and the place.
		if _, err := core.Apply(e, c); err != nil {
			return fmt.Errorf("append %s: %w", c.EntityID, err)
		}
		if err := appendReading(ctx, tx, c); err != nil {
			return err
		}
	}
	return commit(tx)
}

func appendReading(ctx context.Context, tx *sql.Tx, c core.Change) error {
	seriesID, err := ensureSeries(ctx, tx, c.EntityID, c.Name, c.Property.Unit)
	if err != nil {
		return err
	}
	number, encoded, err := encodeValue(c.Property.Value)
	if err != nil {
		return fmt.Errorf("append %s of %s: %w", c.Name, c.EntityID, err)
	}
	res, err := tx.ExecContext(ctx, `
		INSERT INTO history (series_id, observed_at, value_num, value_json) VALUES (?, ?, ?, ?)
		ON CONFLICT (series_id, observed_at) DO NOTHING`,
		seriesID, c.Property.ObservedAt.UnixNano(), number, encoded)
	if err != nil {
		return fmt.Errorf("append %s of %s: %w", c.Name, c.EntityID, err)
	}
	inserted, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("append %s of %s: %w", c.Name, c.EntityID, err)
	}
	if inserted == 0 || !number.Valid {
		return nil
	}
	return rollUp(ctx, tx, seriesID, core.Hour(c.Property.ObservedAt), number.Float64)
}

func rollUp(ctx context.Context, tx *sql.Tx, seriesID int64, hour time.Time, v float64) error {
	bucket := core.HourlyBucket{Hour: hour}
	err := tx.QueryRowContext(ctx,
		`SELECT avg, min, max, count FROM history_hourly WHERE series_id = ? AND hour = ?`,
		seriesID, hour.UnixNano()).Scan(&bucket.Avg, &bucket.Min, &bucket.Max, &bucket.Count)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read hourly rollup: %w", err)
	}
	bucket = bucket.Add(v)
	_, err = tx.ExecContext(ctx, `
		INSERT INTO history_hourly (series_id, hour, avg, min, max, count) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (series_id, hour) DO UPDATE
		SET avg = excluded.avg, min = excluded.min, max = excluded.max, count = excluded.count`,
		seriesID, hour.UnixNano(), bucket.Avg, bucket.Min, bucket.Max, bucket.Count)
	if err != nil {
		return fmt.Errorf("write hourly rollup: %w", err)
	}
	return nil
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
		WHERE s.entity_id = ? AND s.property = ? AND h.observed_at >= ? AND h.observed_at < ?
		ORDER BY h.observed_at
		LIMIT ?`,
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
		WHERE s.entity_id = ? AND s.property = ? AND r.hour >= ? AND r.hour < ?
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
