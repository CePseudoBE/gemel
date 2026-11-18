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
	Type       string  `json:"type"`
	Value      float64 `json:"value"`
	UnitCode   string  `json:"unitCode,omitempty"`
	ObservedAt string  `json:"observedAt"`
}

type problem struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
}

type handler struct {
	entities store.EntityStore
	logger   *slog.Logger
}

// New returns a handler for the NGSI-LD routes backed by entities.
func New(entities store.EntityStore, logger *slog.Logger) http.Handler {
	h := handler{entities: entities, logger: logger}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ngsi-ld/v1/entities/{id}", h.getEntity)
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
	body := make(map[string]any, len(e.Properties)+2)
	for name, p := range e.Properties {
		// shortcut: text and boolean values render as 0 until task 7 of M1 renders each kind; no source produces them yet.
		value, _ := p.Value.Number()
		body[name] = property{
			Type:       "Property",
			Value:      value,
			UnitCode:   p.Unit,
			ObservedAt: p.ObservedAt.UTC().Format(time.RFC3339Nano),
		}
	}
	body["id"] = e.ID.String()
	body["type"] = e.ID.Type()
	return body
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
