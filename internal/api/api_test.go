package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/api"
	"github.com/CePseudoBE/gemel/store"
)

type fakeStore struct {
	entities map[core.EntityID]core.Entity
	err      error
}

func (f *fakeStore) Get(_ context.Context, id core.EntityID) (core.Entity, error) {
	if f.err != nil {
		return core.Entity{}, f.err
	}
	if e, ok := f.entities[id]; ok {
		return e, nil
	}
	return core.Entity{}, fmt.Errorf("%w: %s", store.ErrNotFound, id)
}

func (f *fakeStore) List(context.Context) ([]core.Entity, error) {
	byID := func(a, b core.Entity) int { return strings.Compare(a.ID.String(), b.ID.String()) }
	return slices.SortedFunc(maps.Values(f.entities), byID), f.err
}

func mustParseID(t *testing.T, s string) core.EntityID {
	t.Helper()
	id, err := core.ParseEntityID(s)
	if err != nil {
		t.Fatalf("ParseEntityID(%q): %v", s, err)
	}
	return id
}

func TestGetEntity(t *testing.T) {
	const problemBase = "https://uri.etsi.org/ngsi-ld/errors/"
	roomID := mustParseID(t, "urn:ngsi-ld:Room:K2.05")
	cet := time.FixedZone("CET", 3600)
	observedAt := time.Date(2026, 1, 1, 11, 0, 0, 0, cet)

	room := core.Entity{
		ID: roomID,
		Properties: map[string]core.Property{
			"co2":         {Value: core.NumberValue(1180), Unit: "ppm", ObservedAt: observedAt},
			"temperature": {Value: core.NumberValue(21.5), ObservedAt: observedAt},
		},
	}

	tests := []struct {
		name          string
		store         *fakeStore
		path          string
		wantStatus    int
		wantBody      map[string]any
		wantErrorType string
		wantLog       string
	}{
		{
			name:       "existing entity",
			store:      &fakeStore{entities: map[core.EntityID]core.Entity{roomID: room}},
			path:       "/ngsi-ld/v1/entities/urn:ngsi-ld:Room:K2.05",
			wantStatus: http.StatusOK,
			wantBody: map[string]any{
				"id":   "urn:ngsi-ld:Room:K2.05",
				"type": "Room",
				"co2": map[string]any{
					"type":       "Property",
					"value":      1180.0,
					"unitCode":   "ppm",
					"observedAt": "2026-01-01T10:00:00Z",
				},
				"temperature": map[string]any{
					"type":       "Property",
					"value":      21.5,
					"observedAt": "2026-01-01T10:00:00Z",
				},
			},
		},
		{
			name: "text, boolean, relationships and GPS place",
			store: &fakeStore{entities: map[core.EntityID]core.Entity{roomID: {
				ID: roomID,
				Properties: map[string]core.Property{
					"name":     {Value: core.TextValue("Lab K2.05"), ObservedAt: observedAt},
					"occupied": {Value: core.BoolValue(false), ObservedAt: observedAt},
				},
				Relationships: map[string]core.EntityID{core.IsPartOf: mustParseID(t, "urn:ngsi-ld:Floor:K2")},
				Place:         core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: 50.8, Lon: 4.4}},
			}}},
			path:       "/ngsi-ld/v1/entities/urn:ngsi-ld:Room:K2.05",
			wantStatus: http.StatusOK,
			wantBody: map[string]any{
				"id":       "urn:ngsi-ld:Room:K2.05",
				"type":     "Room",
				"name":     map[string]any{"type": "Property", "value": "Lab K2.05", "observedAt": "2026-01-01T10:00:00Z"},
				"occupied": map[string]any{"type": "Property", "value": false, "observedAt": "2026-01-01T10:00:00Z"},
				"isPartOf": map[string]any{"type": "Relationship", "object": "urn:ngsi-ld:Floor:K2"},
				"location": map[string]any{
					"type":  "GeoProperty",
					"value": map[string]any{"type": "Point", "coordinates": []any{4.4, 50.8}},
				},
			},
		},
		{
			name: "GPS place with altitude",
			store: &fakeStore{entities: map[core.EntityID]core.Entity{roomID: {
				ID:    roomID,
				Place: core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: 50.8, Lon: 4.4, Alt: 92.5}},
			}}},
			path:       "/ngsi-ld/v1/entities/urn:ngsi-ld:Room:K2.05",
			wantStatus: http.StatusOK,
			wantBody: map[string]any{
				"id":   "urn:ngsi-ld:Room:K2.05",
				"type": "Room",
				"location": map[string]any{
					"type":  "GeoProperty",
					"value": map[string]any{"type": "Point", "coordinates": []any{4.4, 50.8, 92.5}},
				},
			},
		},
		{
			name: "local and model node places are not rendered",
			store: &fakeStore{entities: map[core.EntityID]core.Entity{roomID: {
				ID:     roomID,
				Place:  core.Place{Kind: core.PlaceLocal, Local: core.Local{X: 1, Y: 2}},
				Anchor: core.Anchor{Origin: core.GPS{Lat: 50, Lon: 4}, FloorHeight: 3},
			}}},
			path:       "/ngsi-ld/v1/entities/urn:ngsi-ld:Room:K2.05",
			wantStatus: http.StatusOK,
			wantBody:   map[string]any{"id": "urn:ngsi-ld:Room:K2.05", "type": "Room"},
		},
		{
			name:          "unknown entity",
			store:         &fakeStore{},
			path:          "/ngsi-ld/v1/entities/urn:ngsi-ld:Room:K9.99",
			wantStatus:    http.StatusNotFound,
			wantErrorType: problemBase + "ResourceNotFound",
		},
		{
			name:          "invalid id",
			store:         &fakeStore{err: errors.New("store must not be called")},
			path:          "/ngsi-ld/v1/entities/not-an-id",
			wantStatus:    http.StatusBadRequest,
			wantErrorType: problemBase + "BadRequestData",
		},
		{
			name:          "store failure",
			store:         &fakeStore{err: errors.New("disk on fire")},
			path:          "/ngsi-ld/v1/entities/urn:ngsi-ld:Room:K2.05",
			wantStatus:    http.StatusInternalServerError,
			wantErrorType: problemBase + "InternalError",
			wantLog:       "disk on fire",
		},
		{
			name: "value json cannot encode",
			store: &fakeStore{entities: map[core.EntityID]core.Entity{roomID: {
				ID:         roomID,
				Properties: map[string]core.Property{"co2": {Value: core.NumberValue(math.NaN()), ObservedAt: observedAt}},
			}}},
			path:          "/ngsi-ld/v1/entities/urn:ngsi-ld:Room:K2.05",
			wantStatus:    http.StatusInternalServerError,
			wantErrorType: problemBase + "InternalError",
			wantLog:       "NaN",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			handler := api.New(api.Config{Entities: tt.store, History: &fakeHistory{}, Logger: slog.New(slog.NewTextHandler(&logs, nil))})
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tt.wantStatus, rec.Body)
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
			if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
			}
			if !strings.Contains(logs.String(), tt.wantLog) {
				t.Errorf("logs = %q, want them to contain %q", logs.String(), tt.wantLog)
			}
			if strings.Contains(rec.Body.String(), "disk on fire") {
				t.Errorf("body leaks the internal error: %s", rec.Body)
			}

			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("body is not JSON: %v; body: %s", err, rec.Body)
			}

			if tt.wantErrorType == "" {
				if !reflect.DeepEqual(body, tt.wantBody) {
					t.Errorf("body = %v, want %v", body, tt.wantBody)
				}
				return
			}
			if body["type"] != tt.wantErrorType {
				t.Errorf("problem type = %v, want %q", body["type"], tt.wantErrorType)
			}
			if title, _ := body["title"].(string); title == "" {
				t.Errorf("problem title is empty; body: %s", rec.Body)
			}
		})
	}
}
