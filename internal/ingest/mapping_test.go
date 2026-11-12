package ingest_test

import (
	"errors"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/ingest"
)

func mustParseID(t *testing.T, s string) core.EntityID {
	t.Helper()
	id, err := core.ParseEntityID(s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestMappingChange(t *testing.T) {
	room := mustParseID(t, "urn:ngsi-ld:Room:K2.05")
	receivedAt := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	mapping := ingest.Mapping{EntityID: room, Property: "temperature", Unit: "celsius"}

	tests := []struct {
		name      string
		payload   string
		wantValue float64
		wantAt    time.Time
		wantErr   error
	}{
		{
			name:      "value and observedAt",
			payload:   `{"value": 21.5, "observedAt": "2026-01-01T09:59:30Z"}`,
			wantValue: 21.5,
			wantAt:    receivedAt.Add(-30 * time.Second),
		},
		{
			name:      "missing observedAt defaults to receivedAt",
			payload:   `{"value": 21.5}`,
			wantValue: 21.5,
			wantAt:    receivedAt,
		},
		{
			name:      "null observedAt defaults to receivedAt",
			payload:   `{"value": 21.5, "observedAt": null}`,
			wantValue: 21.5,
			wantAt:    receivedAt,
		},
		{
			name:      "zero value is valid",
			payload:   `{"value": 0}`,
			wantValue: 0,
			wantAt:    receivedAt,
		},
		{
			name:      "observedAt in the near future is clamped to receivedAt",
			payload:   `{"value": 1, "observedAt": "2026-01-01T10:01:00Z"}`,
			wantValue: 1,
			wantAt:    receivedAt,
		},
		{
			name:      "observedAt at the future tolerance limit",
			payload:   `{"value": 1, "observedAt": "2026-01-01T10:05:00Z"}`,
			wantValue: 1,
			wantAt:    receivedAt,
		},
		{
			name:    "observedAt one second past the future tolerance",
			payload: `{"value": 1, "observedAt": "2026-01-01T10:05:01Z"}`,
			wantErr: ingest.ErrObservedAtInFuture,
		},
		{
			name:      "observedAt in the past",
			payload:   `{"value": 1, "observedAt": "2026-01-01T09:00:00Z"}`,
			wantValue: 1,
			wantAt:    receivedAt.Add(-time.Hour),
		},
		{
			name:      "offset observedAt at the future tolerance limit",
			payload:   `{"value": 1, "observedAt": "2026-01-01T11:05:00+01:00"}`,
			wantValue: 1,
			wantAt:    receivedAt,
		},
		{
			name:    "offset observedAt one second past the future tolerance",
			payload: `{"value": 1, "observedAt": "2026-01-01T11:05:01+01:00"}`,
			wantErr: ingest.ErrObservedAtInFuture,
		},
		{name: "null payload", payload: `null`, wantErr: ingest.ErrInvalidPayload},
		{name: "invalid JSON", payload: `{"value": `, wantErr: ingest.ErrInvalidPayload},
		{name: "empty payload", payload: ``, wantErr: ingest.ErrInvalidPayload},
		{name: "missing value", payload: `{"observedAt": "2026-01-01T09:59:30Z"}`, wantErr: ingest.ErrInvalidPayload},
		{name: "null value", payload: `{"value": null}`, wantErr: ingest.ErrInvalidPayload},
		{name: "string value", payload: `{"value": "21.5"}`, wantErr: ingest.ErrInvalidPayload},
		{name: "value out of float64 range", payload: `{"value": 1e400}`, wantErr: ingest.ErrInvalidPayload},
		{name: "malformed observedAt", payload: `{"value": 1, "observedAt": "yesterday"}`, wantErr: ingest.ErrInvalidPayload},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := mapping.Change([]byte(tt.payload), receivedAt)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Errorf("Change() error = %v, want %v", err, tt.wantErr)
				}
				if !errors.Is(err, ingest.ErrInvalidPayload) {
					t.Errorf("Change() error = %v, want ErrInvalidPayload", err)
				}
				if got != (core.Change{}) {
					t.Errorf("Change() = %+v, want zero Change", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("Change() unexpected error: %v", err)
			}
			if got.EntityID != room {
				t.Errorf("EntityID = %v, want %v", got.EntityID, room)
			}
			if got.Name != mapping.Property {
				t.Errorf("Name = %q, want %q", got.Name, mapping.Property)
			}
			if value, ok := got.Property.Value.Number(); !ok || value != tt.wantValue {
				t.Errorf("Value = %v, want number %v", got.Property.Value, tt.wantValue)
			}
			if got.Property.Unit != mapping.Unit {
				t.Errorf("Unit = %q, want %q", got.Property.Unit, mapping.Unit)
			}
			if !got.Property.ObservedAt.Equal(tt.wantAt) {
				t.Errorf("ObservedAt = %v, want %v", got.Property.ObservedAt, tt.wantAt)
			}
		})
	}
}
