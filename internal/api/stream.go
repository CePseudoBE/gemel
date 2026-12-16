package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/CePseudoBE/gemel/bus"
	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

const (
	maxStreams = 100
	// streamCheck is the pause between keep-alives, each of which also checks that the sender may still read.
	streamCheck        = 15 * time.Second
	streamWriteTimeout = 5 * time.Second
)

// stream sends every change the sender may read as a server-sent event, until the sender leaves or logs out.
func (h handler) stream(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	grants, ok := h.identify(w, r)
	if !ok {
		return
	}
	// Without a read deadline, a body that never comes would hold the stream before it starts.
	if r.Method != http.MethodGet || r.ContentLength != 0 {
		w.Header().Set("Allow", http.MethodGet)
		h.writeJSON(ctx, w, http.StatusMethodNotAllowed, problem{Type: "about:blank", Title: "A stream needs a GET without a body"})
		return
	}
	under, ok := h.streamScope(w, r, grants)
	if !ok {
		return
	}
	select {
	case h.streamSlots <- struct{}{}:
		defer func() { <-h.streamSlots }()
	default:
		h.writeBusy(ctx, w, "Too many streams")
		return
	}
	events, err := h.Events.Subscribe(ctx)
	if err != nil {
		h.Logger.ErrorContext(ctx, "subscribe to changes", "err", err)
		h.writeJSON(ctx, w, http.StatusInternalServerError, internalError)
		return
	}
	connection := http.NewResponseController(w)
	// The server's read timeout would otherwise end the stream after a few seconds.
	if err := connection.SetReadDeadline(time.Time{}); err != nil {
		h.Logger.ErrorContext(ctx, "open stream", "err", err)
		h.writeJSON(ctx, w, http.StatusInternalServerError, internalError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	// nginx holds answers back unless told otherwise.
	w.Header().Set("X-Accel-Buffering", "no")
	h.follow(ctx, r, events, h.visibility(ctx, grants, under), func(message []byte) error {
		if err := connection.SetWriteDeadline(time.Now().Add(streamWriteTimeout)); err != nil {
			return err
		}
		if _, err := w.Write(message); err != nil {
			return err
		}
		return connection.Flush()
	})
}

// follow sends events until the reader is gone, logged out or too slow; it ends the stream rather than leave a change out.
func (h handler) follow(ctx context.Context, r *http.Request, events <-chan bus.Event, sees func(core.EntityID) (bool, error), send func([]byte) error) {
	keepAlive := []byte(":\n\n")
	checks := time.NewTicker(streamCheck)
	defer checks.Stop()
	message := keepAlive
	for {
		if len(message) > 0 && send(message) != nil {
			return
		}
		select {
		case <-h.Stop:
			return
		case <-ctx.Done():
			return
		default:
		}
		select {
		case <-h.Stop:
			return
		case <-checks.C:
			if !h.stillKnown(r) {
				return
			}
			message = keepAlive
		case event, open := <-events:
			if !open {
				return
			}
			var err error
			if message, err = messages(event.Changes, sees); err != nil {
				if ctx.Err() == nil {
					h.Logger.ErrorContext(ctx, "stream changes", "err", err)
				}
				return
			}
		}
	}
}

// streamScope returns the subtree asked for as a grant, nil for everything, or answers and returns false.
func (h handler) streamScope(w http.ResponseWriter, r *http.Request, grants []core.Grant) ([]core.Grant, bool) {
	ctx := r.Context()
	values, err := parseQueryString(r)
	if err == nil && (len(values) > 1 || len(values) == 1 && len(values["under"]) != 1) {
		err = errors.New("the only parameter is under, given once")
	}
	if err != nil {
		h.refuseQuery(ctx, w, err)
		return nil, false
	}
	if len(values) == 0 {
		return nil, true
	}
	id, err := core.ParseEntityID(values.Get("under"))
	if err != nil {
		h.writeJSON(ctx, w, http.StatusBadRequest, badRequest("under must be urn:ngsi-ld:<Type>:<id>"))
		return nil, false
	}
	return []core.Grant{{Role: core.RoleViewer, Under: id}}, h.requireReadable(ctx, w, grants, id) && h.requireStored(ctx, w, id)
}

// requireStored reports whether id exists, or answers and returns false: an open API does not look entities up on its own.
func (h handler) requireStored(ctx context.Context, w http.ResponseWriter, id core.EntityID) bool {
	_, err := h.Entities.Get(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		h.writeJSON(ctx, w, http.StatusNotFound, notFound(id))
	case err != nil:
		h.Logger.ErrorContext(ctx, "get entity", "id", id.String(), "err", err)
		h.writeJSON(ctx, w, http.StatusInternalServerError, internalError)
	}
	return err == nil
}

func (h handler) stillKnown(r *http.Request) bool {
	if h.GrantsOf == nil {
		return true
	}
	_, known := h.GrantsOf(r)
	return known
}

// visibility remembers each answer, since an entity never moves to another parent.
func (h handler) visibility(ctx context.Context, grants, under []core.Grant) func(core.EntityID) (bool, error) {
	check := func(id core.EntityID) (bool, error) {
		if h.GrantsOf != nil {
			if allowed, err := core.CanRead(grants, id, h.parentOf(ctx)); err != nil || !allowed {
				return false, err
			}
		}
		if under == nil {
			return true, nil
		}
		return core.CanRead(under, id, h.parentOf(ctx))
	}
	seen := make(map[core.EntityID]bool)
	return func(id core.EntityID) (bool, error) {
		visible, ok := seen[id]
		if ok {
			return visible, nil
		}
		visible, err := check(id)
		if err == nil {
			seen[id] = visible
		}
		return visible, err
	}
}

// messages returns one server-sent event per visible change: the entity with that one attribute.
func messages(changes []core.Change, sees func(core.EntityID) (bool, error)) ([]byte, error) {
	var messages bytes.Buffer
	for _, c := range changes {
		visible, err := sees(c.EntityID)
		if err != nil {
			return nil, err
		}
		if !visible {
			continue
		}
		body, err := json.Marshal(Normalized(core.Entity{ID: c.EntityID, Properties: map[string]core.Property{c.Name: c.Property}}))
		if err != nil {
			return nil, fmt.Errorf("encode change of %s: %w", c.EntityID, err)
		}
		messages.WriteString("data: ")
		messages.Write(body)
		messages.WriteString("\n\n")
	}
	return messages.Bytes(), nil
}
