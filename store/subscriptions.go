package store

import (
	"context"

	"github.com/CePseudoBE/gemel/core"
)

// SubscriptionStore keeps webhook subscriptions across restarts.
type SubscriptionStore interface {
	// CreateSubscription stores a new subscription, or returns an error wrapping ErrAlreadyExists or core.ErrInvalidSubscription.
	CreateSubscription(ctx context.Context, s core.Subscription) error
	// DeleteSubscription removes the subscription with id, or returns an error wrapping ErrNotFound.
	DeleteSubscription(ctx context.Context, id core.EntityID) error
	// ListSubscriptions returns every subscription, in the byte order of their IDs.
	ListSubscriptions(ctx context.Context) ([]core.Subscription, error)
}
