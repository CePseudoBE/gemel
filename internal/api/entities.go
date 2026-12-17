package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/CePseudoBE/gemel/core"
)

func (h handler) queryEntities(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	grants, ok := h.identify(w, r)
	if !ok {
		return
	}
	values, err := parseQueryString(r)
	if err != nil {
		h.refuseQuery(ctx, w, err)
		return
	}
	q, err := parseEntityQuery(values)
	if err != nil {
		h.refuseQuery(ctx, w, err)
		return
	}
	matches, ok := h.readableEntities(ctx, w, grants, q)
	if !ok {
		return
	}
	if q.count {
		w.Header().Set("NGSILD-Results-Count", strconv.Itoa(len(matches)))
	}
	start := min(q.offset, len(matches))
	end := min(start+q.limit, len(matches))
	page := make([]map[string]any, 0, end-start)
	for _, e := range matches[start:end] {
		page = append(page, Normalized(e))
	}
	h.writeJSON(ctx, w, http.StatusOK, page)
}

// readableEntities returns the entities that match q and that grants cover, or answers the request and returns false.
//
// shortcut: filtering the whole twin here suits tens of thousands of entities, push the filters into the stores beyond that.
func (h handler) readableEntities(ctx context.Context, w http.ResponseWriter, grants []core.Grant, q entityQuery) ([]core.Entity, bool) {
	entities, err := h.listEntities(ctx)
	if errors.Is(err, errBusy) {
		h.writeBusy(ctx, w, "Too many entity queries")
		return nil, false
	}
	if err != nil {
		if ctx.Err() == nil {
			h.Logger.ErrorContext(ctx, "list entities", "err", err)
		}
		h.writeJSON(ctx, w, http.StatusInternalServerError, internalError)
		return nil, false
	}
	matches, err := h.filter(entities, grants, q)
	if err != nil {
		h.Logger.ErrorContext(ctx, "check access", "err", err)
		h.writeJSON(ctx, w, http.StatusInternalServerError, internalError)
		return nil, false
	}
	return matches, true
}

// parseQueryString fails where r.URL.Query would silently drop a parameter, and with it a filter.
func parseQueryString(r *http.Request) (url.Values, error) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, errors.New("the query string is malformed; write ; as %3B and % as %25")
	}
	return values, nil
}

var errBusy = errors.New("too many queries")

// listEntities frees the slot before the answer is written, so that a slow reader blocks nobody.
func (h handler) listEntities(ctx context.Context) ([]core.Entity, error) {
	waiting, stopWaiting := context.WithTimeout(ctx, queryTimeout)
	defer stopWaiting()
	select {
	case h.listSlot <- struct{}{}:
		defer func() { <-h.listSlot }()
	case <-waiting.Done():
		return nil, errBusy
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	return h.Entities.List(ctx)
}

func (h handler) filter(entities []core.Entity, grants []core.Grant, q entityQuery) ([]core.Entity, error) {
	byID := make(map[core.EntityID]core.Entity, len(entities))
	for _, e := range entities {
		byID[e.ID] = e
	}
	readable := func(id core.EntityID) (bool, error) {
		if h.GrantsOf == nil {
			return true, nil
		}
		return core.CanRead(grants, id, func(id core.EntityID) (core.EntityID, bool, error) {
			parent, ok := byID[id].Relationships[core.IsPartOf]
			return parent, ok, nil
		})
	}
	// Placing an entity from the anchor of a hidden ancestor would let area queries find that anchor.
	readableParentOf := func(e core.Entity) (core.Entity, bool) {
		parent, ok := byID[e.Relationships[core.IsPartOf]]
		if !ok {
			return core.Entity{}, false
		}
		allowed, err := readable(parent.ID)
		return parent, allowed && err == nil
	}
	var matches []core.Entity
	for _, e := range entities {
		allowed, err := readable(e.ID)
		if err != nil {
			return nil, err
		}
		if allowed && q.matches(e, readableParentOf) {
			matches = append(matches, e)
		}
	}
	return matches, nil
}

// refuseQuery answers 501 to what NGSI-LD allows and Gemel does not support, and 400 to the rest.
func (h handler) refuseQuery(ctx context.Context, w http.ResponseWriter, err error) {
	if errors.Is(err, errUnsupported) {
		h.writeJSON(ctx, w, http.StatusNotImplemented, notSupported(err.Error()))
		return
	}
	h.writeJSON(ctx, w, http.StatusBadRequest, badRequest(err.Error()))
}

func notSupported(detail string) problem {
	return problem{Type: problemTypeBase + "OperationNotSupported", Title: "Not implemented", Detail: detail}
}

// notImplemented answers for every NGSI-LD route that no other pattern matches.
func (h handler) notImplemented(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.identify(w, r); !ok {
		return
	}
	h.writeJSON(r.Context(), w, http.StatusNotImplemented, notSupported(r.Method+" on this path; see docs/api.md"))
}

func (h handler) writeBusy(ctx context.Context, w http.ResponseWriter, title string) {
	w.Header().Set("Retry-After", "1")
	h.writeJSON(ctx, w, http.StatusServiceUnavailable, problem{Type: "about:blank", Title: title, Detail: "retry in a moment"})
}
