package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

const maxSubscriptionBytes = 64 << 10

// Subscriptions keeps webhook subscriptions and delivers their notifications.
type Subscriptions interface {
	Create(ctx context.Context, s core.Subscription) error
	Delete(ctx context.Context, id core.EntityID) error
	List(ctx context.Context) ([]core.Subscription, error)
}

// subscriptionBody is the supported part of an NGSI-LD subscription.
type subscriptionBody struct {
	ID                core.EntityID         `json:"id,omitzero"`
	Type              string                `json:"type"`
	Entities          []core.EntitySelector `json:"entities,omitempty"`
	WatchedAttributes []string              `json:"watchedAttributes,omitempty"`
	Notification      struct {
		Endpoint struct {
			URI string `json:"uri"`
		} `json:"endpoint"`
	} `json:"notification"`
}

func bodyOf(s core.Subscription) subscriptionBody {
	body := subscriptionBody{ID: s.ID, Type: s.ID.Type(), Entities: s.Entities, WatchedAttributes: s.Attributes}
	body.Notification.Endpoint.URI = s.Endpoint
	return body
}

// forSubscribers refuses everyone but admins of the whole twin, and everyone when the API is open.
func (h handler) forSubscribers(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		grants, ok := h.identify(w, r)
		if !ok {
			return
		}
		if h.GrantsOf == nil || !core.CanSubscribe(grants) {
			h.writeJSON(r.Context(), w, http.StatusForbidden, problem{
				Type: "about:blank", Title: "Subscriptions need auth and an admin grant over the whole twin",
			})
			return
		}
		next(w, r)
	}
}

func (h handler) createSubscription(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		h.writeJSON(ctx, w, http.StatusUnsupportedMediaType, problem{Type: "about:blank", Title: "Content type must be application/json"})
		return
	}
	payload, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxSubscriptionBytes))
	if err != nil {
		h.writeJSON(ctx, w, http.StatusBadRequest, badRequest(fmt.Sprintf("the body cannot be read or is larger than %d bytes", maxSubscriptionBytes)))
		return
	}
	subscription, err := parseSubscription(payload)
	if err != nil {
		h.refuseQuery(ctx, w, err)
		return
	}
	switch err := h.Subscriptions.Create(ctx, subscription); {
	case err == nil:
		w.Header().Set("Location", "/ngsi-ld/v1/subscriptions/"+url.PathEscape(subscription.ID.String()))
		h.writeJSON(ctx, w, http.StatusCreated, bodyOf(subscription))
	case errors.Is(err, store.ErrAlreadyExists):
		h.writeJSON(ctx, w, http.StatusConflict, problem{Type: problemTypeBase + "AlreadyExists", Title: "Subscription already exists"})
	case errors.Is(err, core.ErrTooManySubscriptions):
		h.writeJSON(ctx, w, http.StatusForbidden, problem{Type: problemTypeBase + "TooManySubscriptions", Title: "Too many subscriptions"})
	default:
		h.subscriptionFailed(ctx, w, err)
	}
}

func parseSubscription(payload []byte) (core.Subscription, error) {
	var body subscriptionBody
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		// The same body without the strict check tells an unsupported member from a malformed body.
		if json.Unmarshal(payload, new(subscriptionBody)) == nil {
			return core.Subscription{}, fmt.Errorf("%w: only id, type, entities with type and id, watchedAttributes and notification.endpoint.uri", errUnsupported)
		}
		return core.Subscription{}, errors.New("the body is not a subscription in JSON")
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return core.Subscription{}, errors.New("data after the subscription")
	}
	if body.Type != "Subscription" {
		return core.Subscription{}, errors.New(`type must be "Subscription"`)
	}
	s := core.Subscription{ID: body.ID, Entities: body.Entities, Attributes: body.WatchedAttributes, Endpoint: body.Notification.Endpoint.URI}
	if s.ID == (core.EntityID{}) {
		var err error
		if s.ID, err = core.ParseEntityID("urn:ngsi-ld:Subscription:" + rand.Text()); err != nil {
			return core.Subscription{}, err
		}
	}
	return s, core.ValidateSubscription(s)
}

func (h handler) listSubscriptions(w http.ResponseWriter, r *http.Request) {
	subscriptions, err := h.Subscriptions.List(r.Context())
	if err != nil {
		h.subscriptionFailed(r.Context(), w, err)
		return
	}
	bodies := make([]subscriptionBody, 0, len(subscriptions))
	for _, s := range subscriptions {
		bodies = append(bodies, bodyOf(s))
	}
	h.writeJSON(r.Context(), w, http.StatusOK, bodies)
}

func (h handler) getSubscription(w http.ResponseWriter, r *http.Request) {
	id, err := core.ParseEntityID(r.PathValue("id"))
	if err != nil {
		h.subscriptionMissing(r.Context(), w)
		return
	}
	subscriptions, err := h.Subscriptions.List(r.Context())
	if err != nil {
		h.subscriptionFailed(r.Context(), w, err)
		return
	}
	for _, s := range subscriptions {
		if s.ID == id {
			h.writeJSON(r.Context(), w, http.StatusOK, bodyOf(s))
			return
		}
	}
	h.subscriptionMissing(r.Context(), w)
}

func (h handler) deleteSubscription(w http.ResponseWriter, r *http.Request) {
	id, err := core.ParseEntityID(r.PathValue("id"))
	if err != nil {
		h.subscriptionMissing(r.Context(), w)
		return
	}
	switch err := h.Subscriptions.Delete(r.Context(), id); {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, store.ErrNotFound):
		h.subscriptionMissing(r.Context(), w)
	default:
		h.subscriptionFailed(r.Context(), w, err)
	}
}

func (h handler) subscriptionMissing(ctx context.Context, w http.ResponseWriter) {
	h.writeJSON(ctx, w, http.StatusNotFound, problem{Type: problemTypeBase + "ResourceNotFound", Title: "Subscription not found"})
}

func (h handler) subscriptionFailed(ctx context.Context, w http.ResponseWriter, err error) {
	h.Logger.ErrorContext(ctx, "subscriptions", "err", err)
	h.writeJSON(ctx, w, http.StatusInternalServerError, internalError)
}
