// Package api serves entities over the NGSI-LD HTTP API.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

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

type handler struct {
	entities store.EntityStore
	history  store.HistoryStore
	grantsOf GrantsFunc
	logger   *slog.Logger
	// historySlots bounds concurrent history queries, which share the store with ingest writes.
	historySlots chan struct{}
}

// New returns a handler for the NGSI-LD routes backed by entities and their history; a nil grantsOf opens them to everyone.
func New(entities store.EntityStore, history store.HistoryStore, grantsOf GrantsFunc, logger *slog.Logger) http.Handler {
	h := handler{
		entities: entities, history: history, grantsOf: grantsOf, logger: logger,
		historySlots: make(chan struct{}, maxHistoryQueries),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ngsi-ld/v1/entities/{id}", h.forEntity(h.getEntity))
	mux.HandleFunc("GET /ngsi-ld/v1/temporal/entities/{id}", h.forEntity(h.getTemporalEntity))
	return mux
}

// forEntity calls next only for an entity that the sender may read; any other one looks missing.
func (h handler) forEntity(next func(http.ResponseWriter, *http.Request, core.EntityID)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		var grants []core.Grant
		if h.grantsOf != nil {
			var known bool
			if grants, known = h.grantsOf(r); !known {
				w.Header().Set("WWW-Authenticate", "Bearer")
				h.writeJSON(ctx, w, http.StatusUnauthorized, problem{Type: "about:blank", Title: "Login or API key required"})
				return
			}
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
		if h.grantsOf != nil {
			allowed, err := core.CanRead(grants, id, h.parentOf(ctx))
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				h.logger.ErrorContext(ctx, "check access", "id", id.String(), "err", err)
				h.writeJSON(ctx, w, http.StatusInternalServerError, internalError)
				return
			}
			if !allowed {
				h.writeJSON(ctx, w, http.StatusNotFound, notFound(id))
				return
			}
		}
		next(w, r, id)
	}
}

func (h handler) parentOf(ctx context.Context) func(core.EntityID) (core.EntityID, bool, error) {
	return func(id core.EntityID) (core.EntityID, bool, error) {
		entity, err := h.entities.Get(ctx, id)
		parent, ok := entity.Relationships[core.IsPartOf]
		return parent, ok, err
	}
}

func notFound(id core.EntityID) problem {
	return problem{Type: problemTypeBase + "ResourceNotFound", Title: "Entity not found", Detail: id.String()}
}

func (h handler) getEntity(w http.ResponseWriter, r *http.Request, id core.EntityID) {
	ctx := r.Context()
	entity, err := h.entities.Get(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		h.writeJSON(ctx, w, http.StatusNotFound, notFound(id))
	case err != nil:
		h.logger.ErrorContext(ctx, "get entity", "id", id.String(), "err", err)
		h.writeJSON(ctx, w, http.StatusInternalServerError, internalError)
	default:
		h.writeJSON(ctx, w, http.StatusOK, normalized(entity))
	}
}

func normalized(e core.Entity) map[string]any {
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
		h.logger.ErrorContext(ctx, "encode response", "err", err)
		status = http.StatusInternalServerError
		body, _ = json.Marshal(internalError)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// What one person may read must not reach another through a shared cache.
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if _, err := w.Write(body); err != nil {
		h.logger.ErrorContext(ctx, "write response", "err", err)
	}
}
