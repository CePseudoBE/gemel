package core

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
)

// ErrInvalidSubscription reports a subscription that could never work.
var ErrInvalidSubscription = errors.New("invalid subscription")

// ErrTooManySubscriptions reports a new subscription past MaxSubscriptions.
var ErrTooManySubscriptions = fmt.Errorf("at most %d subscriptions", MaxSubscriptions)

// MaxSubscriptions is how many subscriptions one twin keeps, since each one costs a call per change.
const MaxSubscriptions = 100

const (
	maxSubscriptionItems = 100
	maxEndpointLen       = 2048
	// Postgres cannot index an ID of a few thousand bytes.
	maxSubscriptionIDLen = 256
)

// Subscription asks for a webhook call when a matching change is stored.
type Subscription struct {
	ID EntityID `json:"id"`
	// Entities limits the subscription to entities matching one selector; empty means every entity.
	Entities []EntitySelector `json:"entities,omitempty"`
	// Attributes limits the subscription to properties with one of these names; empty means every property.
	Attributes []string `json:"attributes,omitempty"`
	// Endpoint is the http or https URL to call; its path and query often hold a secret, so they must never be logged.
	Endpoint string `json:"endpoint"`
}

// EntitySelector matches entities of one type, or a single entity when ID is set.
type EntitySelector struct {
	Type string   `json:"type"`
	ID   EntityID `json:"id,omitzero"`
}

// ValidateSubscription rejects a subscription without limits, with an invalid limit or with an endpoint that cannot be called.
func ValidateSubscription(s Subscription) error {
	switch {
	case s.ID.Type() != "Subscription" || len(s.ID.String()) > maxSubscriptionIDLen:
		return fmt.Errorf("%w: the ID must be urn:ngsi-ld:Subscription:<id>, at most %d bytes", ErrInvalidSubscription, maxSubscriptionIDLen)
	case len(s.Entities) == 0 && len(s.Attributes) == 0:
		return fmt.Errorf("%w: it needs entities or attributes to watch", ErrInvalidSubscription)
	case len(s.Entities) > maxSubscriptionItems || len(s.Attributes) > maxSubscriptionItems:
		return fmt.Errorf("%w: at most %d entities and %d attributes", ErrInvalidSubscription, maxSubscriptionItems, maxSubscriptionItems)
	}
	for _, selector := range s.Entities {
		if !isEntityType(selector.Type) {
			return fmt.Errorf("%w: invalid entity type %q", ErrInvalidSubscription, selector.Type)
		}
		if selector.ID != (EntityID{}) && selector.ID.Type() != selector.Type {
			return fmt.Errorf("%w: %s is not of the type %q", ErrInvalidSubscription, selector.ID, selector.Type)
		}
	}
	for _, name := range s.Attributes {
		if err := ValidatePropertyName(name); err != nil {
			return fmt.Errorf("%w: attribute: %w", ErrInvalidSubscription, err)
		}
	}
	endpoint, err := url.Parse(s.Endpoint)
	if err != nil || len(s.Endpoint) > maxEndpointLen || endpoint.Scheme != "http" && endpoint.Scheme != "https" ||
		endpoint.Hostname() == "" || !isPort(endpoint.Port()) || endpoint.User != nil || endpoint.Fragment != "" {
		return fmt.Errorf("%w: the endpoint must be an http or https URL without a user or fragment, at most %d bytes", ErrInvalidSubscription, maxEndpointLen)
	}
	return nil
}

// isPort accepts no port at all, which means the default one.
func isPort(s string) bool {
	port, err := strconv.ParseUint(s, 10, 16)
	return s == "" || err == nil && port > 0
}

// Matches reports whether s asks for c.
func (s Subscription) Matches(c Change) bool {
	if len(s.Attributes) > 0 && !slices.Contains(s.Attributes, c.Name) {
		return false
	}
	return len(s.Entities) == 0 || slices.ContainsFunc(s.Entities, func(selector EntitySelector) bool {
		return selector.Type == c.EntityID.Type() && (selector.ID == EntityID{} || selector.ID == c.EntityID)
	})
}
