package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/objectstore"
	"github.com/CePseudoBE/gemel/store"
)

// fileLinkTTL only has to outlive the redirect, because a download that has started runs to its end.
const fileLinkTTL = time.Minute

// Files hands out temporary links to the 3D files that places name.
type Files interface {
	SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error)
}

// place has the members of the building model file: one of gps, local and node, or none.
type place struct {
	GPS   *gpsPlace   `json:"gps,omitempty"`
	Local *localPlace `json:"local,omitempty"`
	Node  *nodePlace  `json:"node,omitempty"`
}

type gpsPlace struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
	Alt float64 `json:"alt"`
}

type localPlace struct {
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	Z     float64 `json:"z"`
	Floor int     `json:"floor"`
}

type nodePlace struct {
	Asset string `json:"asset"`
	Node  string `json:"node"`
	// HasFile means that /api/places/{id}/file leads to the asset, once someone uploaded it.
	HasFile bool `json:"hasFile"`
}

func (h handler) getPlace(w http.ResponseWriter, r *http.Request, id core.EntityID) {
	ctx := r.Context()
	p, ok := h.placeOf(ctx, w, id)
	if !ok {
		return
	}
	var body place
	switch p.Kind {
	case core.PlaceNone:
	case core.PlaceGPS:
		body.GPS = &gpsPlace{Lat: p.GPS.Lat, Lon: p.GPS.Lon, Alt: p.GPS.Alt}
	case core.PlaceLocal:
		body.Local = &localPlace{X: p.Local.X, Y: p.Local.Y, Z: p.Local.Z, Floor: p.Local.Floor}
	case core.PlaceModelNode:
		body.Node = &nodePlace{Asset: p.Node.Asset, Node: p.Node.Node, HasFile: h.hasFile(p)}
	}
	h.writeJSON(ctx, w, http.StatusOK, body)
}

// getPlaceFile redirects to a fresh link, so that a page left open never holds an expired one.
func (h handler) getPlaceFile(w http.ResponseWriter, r *http.Request, id core.EntityID) {
	ctx := r.Context()
	p, ok := h.placeOf(ctx, w, id)
	if !ok {
		return
	}
	if !h.hasFile(p) {
		h.writeJSON(ctx, w, http.StatusNotFound, problem{Type: "about:blank", Title: "This entity has no 3D file"})
		return
	}
	link, err := h.Files.SignedURL(ctx, p.Node.Asset, fileLinkTTL)
	if err != nil {
		h.Logger.ErrorContext(ctx, "sign file link", "id", id.String(), "err", err)
		h.writeJSON(ctx, w, http.StatusInternalServerError, internalError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, link, http.StatusFound)
}

// hasFile is false for an asset stored before Files was set, whose name no object store could keep.
func (h handler) hasFile(p core.Place) bool {
	return h.Files != nil && p.Kind == core.PlaceModelNode && objectstore.ValidateKey(p.Node.Asset) == nil
}

func (h handler) placeOf(ctx context.Context, w http.ResponseWriter, id core.EntityID) (core.Place, bool) {
	entity, err := h.Entities.Get(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		h.writeJSON(ctx, w, http.StatusNotFound, notFound(id))
		return core.Place{}, false
	}
	if err != nil {
		h.Logger.ErrorContext(ctx, "get place", "id", id.String(), "err", err)
		h.writeJSON(ctx, w, http.StatusInternalServerError, internalError)
		return core.Place{}, false
	}
	return entity.Place, true
}
