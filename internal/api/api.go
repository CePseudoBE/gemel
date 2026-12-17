// Package api serves entities over the NGSI-LD HTTP API.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/CePseudoBE/gemel/bus"
	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

const problemTypeBase = "https://uri.etsi.org/ngsi-ld/errors/"

var internalError = problem{Type: problemTypeBase + "InternalError", Title: "Internal error"}

type property struct {
	Type       string `json:"type"`
	Value      any    `json:"value"`
	UnitCode   string `json:"unitCode,omitempty"`
	ObservedAt string `json:"observedAt"`
}

type relationship struct {
	Type   string `json:"type"`
	Object string `json:"object"`
}

type geoProperty struct {
	Type  string   `json:"type"`
	Value geoPoint `json:"value"`
}

type geoPoint struct {
	Type        string    `json:"type"`
	Coordinates []float64 `json:"coordinates"`
}

type problem struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
}

// GrantsFunc returns what the sender of a request may read, or false when the sender is unknown.
type GrantsFunc func(*http.Request) ([]core.Grant, bool)

// EntityReader is the part of the entity stores that the API reads.
type EntityReader interface {
	Get(ctx context.Context, id core.EntityID) (core.Entity, error)
	store.EntityLister
}

// Config holds what the API serves.
type Config struct {
	Entities EntityReader
	History  store.HistoryStore
	// GrantsOf is nil when the API is open to everyone.
	GrantsOf GrantsFunc
	Events   bus.EventBus
	// Subscriptions are only for admins of the whole twin, so they need GrantsOf.
	Subscriptions Subscriptions
	// Files is nil when no 3D file is kept.
	Files Files
	// Stop ends the open streams, which would otherwise hold up a shutdown.
	Stop   <-chan struct{}
	Logger *slog.Logger
}

type handler struct {
	Config
	// historySlots bounds concurrent history queries, which share the store with ingest writes.
	historySlots chan struct{}
	// answerSlots bounds the history answers in memory.
	answerSlots chan struct{}
	// listSlot lets one request at a time read the whole twin.
	listSlot chan struct{}
	// streamSlots bounds the open streams.
	streamSlots chan struct{}
	// uploadSlots bounds the uploads, each of which may hold a part in memory.
	uploadSlots chan struct{}
	// relaySlots bounds the files that are passed on.
	relaySlots chan struct{}
	// relay reads the files that are kept on another server.
	relay *http.Client
}

// New returns a handler for the NGSI-LD routes and the live stream; NGSI-LD routes outside the supported subset answer 501.
func New(cfg Config) http.Handler {
	h := handler{
		Config:       cfg,
		historySlots: make(chan struct{}, maxHistoryQueries),
		answerSlots:  make(chan struct{}, maxHistoryAnswers),
		listSlot:     make(chan struct{}, 1),
		streamSlots:  make(chan struct{}, maxStreams),
		uploadSlots:  make(chan struct{}, maxUploads),
		relaySlots:   make(chan struct{}, maxRelays),
		relay:        newRelay(),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ngsi-ld/v1/entities", h.queryEntities)
	mux.HandleFunc("GET /ngsi-ld/v1/entities/{id}", h.forEntity(h.getEntity))
	mux.HandleFunc("GET /ngsi-ld/v1/temporal/entities/{id}", h.forEntity(h.getTemporalEntity))
	mux.HandleFunc("POST /ngsi-ld/v1/subscriptions", h.forSubscribers(h.createSubscription))
	mux.HandleFunc("GET /ngsi-ld/v1/subscriptions", h.forSubscribers(h.listSubscriptions))
	mux.HandleFunc("GET /ngsi-ld/v1/subscriptions/{id}", h.forSubscribers(h.getSubscription))
	mux.HandleFunc("DELETE /ngsi-ld/v1/subscriptions/{id}", h.forSubscribers(h.deleteSubscription))
	mux.HandleFunc("GET /api/stream", h.stream)
	mux.HandleFunc("GET /api/access", h.getAccess)
	mux.HandleFunc("GET /api/files", h.forFileManagers(h.listFiles))
	mux.HandleFunc("PUT /api/files/{key...}", h.forFileManagers(h.putFile))
	mux.HandleFunc("DELETE /api/files/{key...}", h.forFileManagers(h.deleteFile))
	mux.HandleFunc("GET /api/places", h.listPlaces)
	mux.HandleFunc("GET /api/places/{id}", h.forEntity(h.getPlace))
	mux.HandleFunc("GET /api/places/{id}/file", h.forEntity(h.getPlaceFile))
	mux.HandleFunc("/ngsi-ld/", h.notImplemented)
	return mux
}

// identify returns what the sender may read, or answers 401 and returns false.
func (h handler) identify(w http.ResponseWriter, r *http.Request) ([]core.Grant, bool) {
	if h.GrantsOf == nil {
		return nil, true
	}
	grants, known := h.GrantsOf(r)
	if !known {
		w.Header().Set("WWW-Authenticate", "Bearer")
		h.writeJSON(r.Context(), w, http.StatusUnauthorized, problem{Type: "about:blank", Title: "Login or API key required"})
	}
	return grants, known
}

// forEntity calls next only for an entity that the sender may read; any other one looks missing.
func (h handler) forEntity(next func(http.ResponseWriter, *http.Request, core.EntityID)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		grants, ok := h.identify(w, r)
		if !ok {
			return
		}
		id, err := core.ParseEntityID(r.PathValue("id"))
		if err != nil {
			h.writeJSON(ctx, w, http.StatusBadRequest, problem{
				Type:   problemTypeBase + "BadRequestData",
				Title:  "Invalid entity ID",
				Detail: "entity ID must be urn:ngsi-ld:<Type>:<id>",
			})
			return
		}
		if h.requireReadable(ctx, w, grants, id) {
			next(w, r, id)
		}
	}
}

// requireReadable reports whether grants cover id, or answers as if id did not exist and returns false.
func (h handler) requireReadable(ctx context.Context, w http.ResponseWriter, grants []core.Grant, id core.EntityID) bool {
	if h.GrantsOf == nil {
		return true
	}
	allowed, err := core.CanRead(grants, id, h.parentOf(ctx))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		h.Logger.ErrorContext(ctx, "check access", "id", id.String(), "err", err)
		h.writeJSON(ctx, w, http.StatusInternalServerError, internalError)
		return false
	}
	if !allowed {
		h.writeJSON(ctx, w, http.StatusNotFound, notFound(id))
	}
	return allowed
}

func (h handler) parentOf(ctx context.Context) func(core.EntityID) (core.EntityID, bool, error) {
	return func(id core.EntityID) (core.EntityID, bool, error) {
		entity, err := h.Entities.Get(ctx, id)
		parent, ok := entity.Relationships[core.IsPartOf]
		return parent, ok, err
	}
}

func notFound(id core.EntityID) problem {
	return problem{Type: problemTypeBase + "ResourceNotFound", Title: "Entity not found", Detail: id.String()}
}

func (h handler) getEntity(w http.ResponseWriter, r *http.Request, id core.EntityID) {
	ctx := r.Context()
	entity, err := h.Entities.Get(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		h.writeJSON(ctx, w, http.StatusNotFound, notFound(id))
	case err != nil:
		h.Logger.ErrorContext(ctx, "get entity", "id", id.String(), "err", err)
		h.writeJSON(ctx, w, http.StatusInternalServerError, internalError)
	default:
		h.writeJSON(ctx, w, http.StatusOK, Normalized(entity))
	}
}

// Normalized returns the NGSI-LD normalized form of e.
func Normalized(e core.Entity) map[string]any {
	body := make(map[string]any, len(e.Properties)+len(e.Relationships)+3)
	for name, p := range e.Properties {
		body[name] = property{
			Type:       "Property",
			Value:      jsonValue(p.Value),
			UnitCode:   p.Unit,
			ObservedAt: p.ObservedAt.UTC().Format(time.RFC3339Nano),
		}
	}
	for name, target := range e.Relationships {
		body[name] = relationship{Type: "Relationship", Object: target.String()}
	}
	if e.Place.Kind == core.PlaceGPS {
		body[core.Location] = geoProperty{Type: "GeoProperty", Value: geoPoint{Type: "Point", Coordinates: coordinates(e.Place.GPS)}}
	}
	body["id"] = e.ID.String()
	body["type"] = e.ID.Type()
	return body
}

func jsonValue(v core.Value) any {
	if n, ok := v.Number(); ok {
		return n
	}
	if s, ok := v.Text(); ok {
		return s
	}
	if b, ok := v.Bool(); ok {
		return b
	}
	return nil
}

// coordinates follows GeoJSON, which puts longitude first and leaves out an altitude of zero.
func coordinates(g core.GPS) []float64 {
	if g.Alt == 0 {
		return []float64{g.Lon, g.Lat}
	}
	return []float64{g.Lon, g.Lat, g.Alt}
}

// writeJSON encodes before writing the header, so an encoding failure still yields a 500.
func (h handler) writeJSON(ctx context.Context, w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		h.Logger.ErrorContext(ctx, "encode response", "err", err)
		status = http.StatusInternalServerError
		body, _ = json.Marshal(internalError)
	}
	h.writeBody(ctx, w, status, body)
}

func (h handler) writeBody(ctx context.Context, w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// What one person may read must not reach another through a shared cache.
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if _, err := w.Write(body); err != nil {
		h.Logger.ErrorContext(ctx, "write response", "err", err)
	}
}
