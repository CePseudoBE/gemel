package api_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/api"
)

// brokenParent fails to read one entity, as a database does when its connection drops.
type brokenParent struct {
	fakeStore
	broken core.EntityID
}

func (b *brokenParent) Get(ctx context.Context, id core.EntityID) (core.Entity, error) {
	if id == b.broken {
		return core.Entity{}, errors.New("disk on fire")
	}
	return b.fakeStore.Get(ctx, id)
}

func TestAccess(t *testing.T) {
	building := mustParseID(t, "urn:ngsi-ld:Building:K")
	floor1, floor2 := mustParseID(t, "urn:ngsi-ld:Floor:1"), mustParseID(t, "urn:ngsi-ld:Floor:2")
	room1, room2 := mustParseID(t, "urn:ngsi-ld:Room:1"), mustParseID(t, "urn:ngsi-ld:Room:2")
	brokenFloor, brokenRoom := mustParseID(t, "urn:ngsi-ld:Floor:broken"), mustParseID(t, "urn:ngsi-ld:Room:broken")
	missing := mustParseID(t, "urn:ngsi-ld:Room:missing")
	parents := map[core.EntityID]core.EntityID{
		floor1: building, floor2: building, room1: floor1, room2: floor2, brokenRoom: brokenFloor,
	}
	entities := &brokenParent{fakeStore: fakeStore{entities: map[core.EntityID]core.Entity{building: {ID: building}}}, broken: brokenFloor}
	for id, parent := range parents {
		entities.entities[id] = core.Entity{ID: id, Relationships: map[string]core.EntityID{core.IsPartOf: parent}}
	}

	onFloor1 := []core.Grant{{Role: core.RoleViewer, Under: floor1}}
	everywhere := []core.Grant{{Role: core.RoleViewer}}
	tests := []struct {
		name    string
		grants  []core.Grant
		unknown bool
		id      string
		want    int
	}{
		{name: "nobody", unknown: true, id: room1.String(), want: http.StatusUnauthorized},
		{name: "nobody with an invalid ID", unknown: true, id: "room", want: http.StatusUnauthorized},
		{name: "no grant", id: room1.String(), want: http.StatusNotFound},
		{name: "root of the subtree", grants: onFloor1, id: floor1.String(), want: http.StatusOK},
		{name: "inside the subtree", grants: onFloor1, id: room1.String(), want: http.StatusOK},
		{name: "outside the subtree", grants: onFloor1, id: room2.String(), want: http.StatusNotFound},
		{name: "above the subtree", grants: onFloor1, id: building.String(), want: http.StatusNotFound},
		{name: "missing entity", grants: onFloor1, id: missing.String(), want: http.StatusNotFound},
		{name: "parent not readable", grants: onFloor1, id: brokenRoom.String(), want: http.StatusInternalServerError},
		{name: "whole twin", grants: everywhere, id: room2.String(), want: http.StatusOK},
	}
	routes := map[string]func(id string) string{
		"entity": func(id string) string { return "/ngsi-ld/v1/entities/" + id },
		"history": func(id string) string {
			return "/ngsi-ld/v1/temporal/entities/" + id + "?timerel=between&timeAt=2026-01-01T10:00:00Z&endTimeAt=2026-01-01T13:00:00Z&attrs=co2"
		},
	}
	for route, path := range routes {
		for _, tt := range tests {
			t.Run(route+"/"+tt.name, func(t *testing.T) {
				grantsOf := func(*http.Request) ([]core.Grant, bool) { return tt.grants, !tt.unknown }
				handler := api.New(api.Config{Entities: entities, History: &fakeHistory{}, GrantsOf: grantsOf, Logger: slog.New(slog.DiscardHandler)})
				recorder := httptest.NewRecorder()
				handler.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path(tt.id), http.NoBody))
				if recorder.Code != tt.want {
					t.Errorf("status = %d, want %d; body %s", recorder.Code, tt.want, recorder.Body)
				}
				if recorder.Header().Get("Cache-Control") != "no-store" {
					t.Error("the answer may be cached")
				}
			})
		}
	}
}

func TestOutsideLooksMissing(t *testing.T) {
	floor, outside := mustParseID(t, "urn:ngsi-ld:Floor:1"), mustParseID(t, "urn:ngsi-ld:Room:2")
	answer := func(path string, entities map[core.EntityID]core.Entity) string {
		grantsOf := func(*http.Request) ([]core.Grant, bool) {
			return []core.Grant{{Role: core.RoleViewer, Under: floor}}, true
		}
		recorder := httptest.NewRecorder()
		api.New(api.Config{Entities: &fakeStore{entities: entities}, History: &fakeHistory{}, GrantsOf: grantsOf, Logger: slog.New(slog.DiscardHandler)}).
			ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, http.NoBody))
		return fmt.Sprint(recorder.Code, recorder.Header(), recorder.Body)
	}
	for _, path := range []string{
		"/ngsi-ld/v1/entities/" + outside.String(),
		"/ngsi-ld/v1/temporal/entities/" + outside.String() + "?timerel=between&timeAt=2026-01-01T10:00:00Z&endTimeAt=2026-01-01T13:00:00Z&attrs=co2",
		"/ngsi-ld/v1/temporal/entities/" + outside.String() + "?timerel=nonsense",
	} {
		if hidden, missing := answer(path, map[core.EntityID]core.Entity{outside: {ID: outside}}), answer(path, nil); hidden != missing {
			t.Errorf("GET %s: a hidden entity answers %s, a missing one %s", path, hidden, missing)
		}
	}
}
