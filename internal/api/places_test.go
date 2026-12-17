package api_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/api"
)

type fakeFiles struct{ api.Files }

func (fakeFiles) SignedURL(_ context.Context, key string, ttl time.Duration) (string, error) {
	return "/files/" + key + "?for=" + ttl.String(), nil
}

func TestPlaces(t *testing.T) {
	const floor, room, desk, odd, bare = "urn:ngsi-ld:Floor:1", "urn:ngsi-ld:Room:1", "urn:ngsi-ld:Desk:1", "urn:ngsi-ld:Odd:1", "urn:ngsi-ld:Bare:1"
	onFloor := map[string]core.EntityID{core.IsPartOf: mustParseID(t, floor)}
	entities := &fakeStore{entities: map[core.EntityID]core.Entity{
		mustParseID(t, floor): {ID: mustParseID(t, floor), Place: core.Place{Kind: core.PlaceModelNode, Node: core.ModelNode{Asset: "k/building.glb", Node: "Floor_1"}}},
		mustParseID(t, room):  {ID: mustParseID(t, room), Relationships: onFloor, Place: core.Place{Kind: core.PlaceLocal, Local: core.Local{X: 12.5, Y: 4, Floor: 2}}},
		mustParseID(t, desk):  {ID: mustParseID(t, desk), Place: core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: 50.8, Lon: 4.4, Alt: 80}}},
		mustParseID(t, odd):   {ID: mustParseID(t, odd), Place: core.Place{Kind: core.PlaceModelNode, Node: core.ModelNode{Asset: "../my plan.glb", Node: "A"}}},
		mustParseID(t, bare):  {ID: mustParseID(t, bare)},
	}}
	onRoom := func(*http.Request) ([]core.Grant, bool) {
		return []core.Grant{{Role: core.RoleViewer, Under: mustParseID(t, room)}}, true
	}
	nobody := func(*http.Request) ([]core.Grant, bool) { return nil, false }
	tests := []struct {
		name, path string
		files      api.Files
		grantsOf   api.GrantsFunc
		want       int
		contains   string
	}{
		{"node", floor, fakeFiles{}, nil, http.StatusOK, `{"node":{"asset":"k/building.glb","node":"Floor_1","hasFile":true}}`},
		{"node without files", floor, nil, nil, http.StatusOK, `"hasFile":false`},
		{"node with a name no store keeps", odd, fakeFiles{}, nil, http.StatusOK, `"hasFile":false`},
		{"local", room, fakeFiles{}, nil, http.StatusOK, `{"local":{"x":12.5,"y":4,"z":0,"floor":2}}`},
		{"gps", desk, fakeFiles{}, nil, http.StatusOK, `{"gps":{"lat":50.8,"lon":4.4,"alt":80}}`},
		{"no place", bare, fakeFiles{}, nil, http.StatusOK, `{}`},
		{"missing", "urn:ngsi-ld:Room:9", fakeFiles{}, nil, http.StatusNotFound, "Entity not found"},
		{"file", floor + "/file", fakeFiles{}, nil, http.StatusFound, ""},
		{"file without files", floor + "/file", nil, nil, http.StatusNotFound, "no 3D file"},
		{"file with a name no store keeps", odd + "/file", fakeFiles{}, nil, http.StatusNotFound, "no 3D file"},
		{"file of a local place", room + "/file", fakeFiles{}, nil, http.StatusNotFound, "no 3D file"},
		{"readable", room, fakeFiles{}, onRoom, http.StatusOK, "local"},
		{"outside the grant", floor, fakeFiles{}, onRoom, http.StatusNotFound, "Entity not found"},
		{"file outside the grant", floor + "/file", fakeFiles{}, onRoom, http.StatusNotFound, "Entity not found"},
		{"file for nobody", floor + "/file", fakeFiles{}, nobody, http.StatusUnauthorized, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := api.New(api.Config{Entities: entities, History: &fakeHistory{}, Files: tt.files, GrantsOf: tt.grantsOf, Logger: slog.New(slog.DiscardHandler)})
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/places/"+tt.path, http.NoBody))
			if recorder.Code != tt.want || !strings.Contains(recorder.Body.String(), tt.contains) {
				t.Errorf("answer = %d %s, want %d with %s", recorder.Code, recorder.Body, tt.want, tt.contains)
			}
			if location := recorder.Header().Get("Location"); (location == "/files/k/building.glb?for=1m0s") != (tt.want == http.StatusFound) {
				t.Errorf("Location = %q", location)
			}
		})
	}
}
