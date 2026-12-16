package memory

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

// CreateSubscription stores a new subscription.
func (s *Store) CreateSubscription(_ context.Context, subscription core.Subscription) error {
	if err := core.ValidateSubscription(subscription); err != nil {
		return fmt.Errorf("create subscription: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.subscriptions[subscription.ID]; ok {
		return fmt.Errorf("%w: %s", store.ErrAlreadyExists, subscription.ID)
	}
	s.subscriptions[subscription.ID] = cloneSubscription(subscription)
	return nil
}

func cloneSubscription(subscription core.Subscription) core.Subscription {
	subscription.Entities = slices.Clone(subscription.Entities)
	subscription.Attributes = slices.Clone(subscription.Attributes)
	return subscription
}

// DeleteSubscription removes the subscription with id.
func (s *Store) DeleteSubscription(_ context.Context, id core.EntityID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.subscriptions[id]; !ok {
		return fmt.Errorf("%w: %s", store.ErrNotFound, id)
	}
	delete(s.subscriptions, id)
	return nil
}

// ListSubscriptions returns every subscription, ordered by ID.
func (s *Store) ListSubscriptions(context.Context) ([]core.Subscription, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	byID := func(a, b core.Subscription) int { return cmp.Compare(a.ID.String(), b.ID.String()) }
	list := slices.SortedFunc(maps.Values(s.subscriptions), byID)
	for i := range list {
		list[i] = cloneSubscription(list[i])
	}
	return list, nil
}
