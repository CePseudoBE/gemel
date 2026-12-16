package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

// CreateSubscription stores a new subscription.
func (s *Store) CreateSubscription(ctx context.Context, subscription core.Subscription) error {
	if err := core.ValidateSubscription(subscription); err != nil {
		return fmt.Errorf("create subscription: %w", err)
	}
	body, err := json.Marshal(subscription)
	if err != nil {
		return fmt.Errorf("encode subscription %s: %w", subscription.ID, err)
	}
	result, err := s.db.ExecContext(ctx,
		`INSERT INTO subscriptions (id, body) VALUES ($1, $2) ON CONFLICT (id) DO NOTHING`, subscription.ID.String(), string(body))
	if err != nil {
		return fmt.Errorf("insert subscription %s: %w", subscription.ID, err)
	}
	return requireOneRow(result, subscription.ID, store.ErrAlreadyExists)
}

// DeleteSubscription removes the subscription with id.
func (s *Store) DeleteSubscription(ctx context.Context, id core.EntityID) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM subscriptions WHERE id = $1`, id.String())
	if err != nil {
		return fmt.Errorf("delete subscription %s: %w", id, err)
	}
	return requireOneRow(result, id, store.ErrNotFound)
}

func requireOneRow(result sql.Result, id core.EntityID, otherwise error) error {
	changed, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("write subscription %s: %w", id, err)
	}
	if changed == 0 {
		return fmt.Errorf("%w: %s", otherwise, id)
	}
	return nil
}

// ListSubscriptions returns every subscription, ordered by ID.
func (s *Store) ListSubscriptions(ctx context.Context) ([]core.Subscription, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT body FROM subscriptions ORDER BY id COLLATE "C"`)
	if err != nil {
		return nil, fmt.Errorf("list subscriptions: %w", err)
	}
	defer rows.Close()
	var subscriptions []core.Subscription
	for rows.Next() {
		var (
			body         string
			subscription core.Subscription
		)
		if err := rows.Scan(&body); err != nil {
			return nil, fmt.Errorf("list subscriptions: %w", err)
		}
		if err := json.Unmarshal([]byte(body), &subscription); err != nil {
			return nil, fmt.Errorf("decode subscription: %w", err)
		}
		subscriptions = append(subscriptions, subscription)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list subscriptions: %w", err)
	}
	return subscriptions, nil
}
