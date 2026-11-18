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

type handler struct {
	entities store.EntityStore
	history  store.HistoryStore
	logger   *slog.Logger
	// historySlots bounds concurrent history queries, which share the store with ingest writes.
	historySlots chan struct{}
}

// New returns a handler for the NGSI-LD routes backed by entities and their history.
func New(entities store.EntityStore, history store.HistoryStore, logger *slog.Logger) http.Handler {
	h := handler{entities: entities, history: history, logger: logger, historySlots: make(chan struct{}, maxHistoryQueries)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ngsi-ld/v1/entities/{id}", h.getEntity)
	mux.HandleFunc("GET /ngsi-ld/v1/temporal/entities/{id}", h.getTemporalEntity)
	return mux
}

func (h handler) getEntity(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := core.ParseEntityID(r.PathValue("id"))
	if err != nil {
		h.writeJSON(ctx, w, http.StatusBadRequest, problem{
			Type:   problemTypeBase + "BadRequestData",
			Title:  "Invalid entity ID",
			Detail: "entity ID must be urn:ngsi-ld:<Type>:<id>",
		})
		return
	}
	entity, err := h.entities.Get(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		h.writeJSON(ctx, w, http.StatusNotFound, problem{
			Type:   problemTypeBase + "ResourceNotFound",
			Title:  "Entity not found",
			Detail: id.String(),
		})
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
	w.WriteHeader(status)
	if _, err := w.Write(body); err != nil {
		h.logger.ErrorContext(ctx, "write response", "err", err)
	}
}
