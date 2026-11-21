package ingest_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/ingest"
)

func TestParsePath(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		wantErr bool
	}{
		{name: "one key", path: "value"},
		{name: "nested keys", path: "current.temperature_2m"},
		{name: "array index", path: "items.0.value"},
		{name: "empty", path: "", wantErr: true},
		{name: "empty segment", path: "current..value", wantErr: true},
		{name: "trailing dot", path: "current.", wantErr: true},
		{name: "too many segments", path: strings.Repeat("a.", 16) + "a", wantErr: true},
		{name: "too long", path: strings.Repeat("a", 257), wantErr: true},
		{name: "control character", path: "va\nlue", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ingest.ParsePath(tt.path)
			if tt.wantErr && !errors.Is(err, ingest.ErrInvalidConfig) {
				t.Errorf("ParsePath(%q) error = %v, want ErrInvalidConfig", tt.path, err)
			}
			if !tt.wantErr && err != nil {
				t.Errorf("ParsePath(%q) error = %v", tt.path, err)
			}
		})
	}
}

func mustParsePath(t *testing.T, s string) ingest.Path {
	t.Helper()
	p, err := ingest.ParsePath(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadingChange(t *testing.T) {
	room := mustParseID(t, "urn:ngsi-ld:Room:K2.05")
	receivedAt := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name       string
		kind       ingest.Kind
		value      string
		observedAt string
		payload    string
		want       core.Property
		wantErr    error
	}{
		{
			name: "nested number with RFC 3339 time", value: "current.t", observedAt: "current.time",
			payload: `{"current": {"t": 4.5, "time": "2026-01-01T09:00:00Z"}}`,
			want:    core.Property{Value: core.NumberValue(4.5), Unit: "celsius", ObservedAt: receivedAt.Add(-time.Hour)},
		},
		{
			name: "array index with Unix seconds", value: "items.1.v", observedAt: "items.1.at",
			payload: `{"items": [{"v": 1, "at": 0}, {"v": 2, "at": 1767258000}]}`,
			want:    core.Property{Value: core.NumberValue(2), Unit: "celsius", ObservedAt: time.Unix(1767258000, 0).UTC()},
		},
		{
			name: "fractional Unix seconds", value: "v", observedAt: "at",
			payload: `{"v": 1, "at": 1767258000.5}`,
			want:    core.Property{Value: core.NumberValue(1), Unit: "celsius", ObservedAt: time.Unix(1767258000, 5e8).UTC()},
		},
		{
			name: "Unix seconds near the lower limit", value: "v", observedAt: "at",
			payload: `{"v": 1, "at": -9200000000}`,
			want:    core.Property{Value: core.NumberValue(1), Unit: "celsius", ObservedAt: time.Unix(-9200000000, 0).UTC()},
		},
		{
			name: "no observedAt path uses the receive time", value: "v",
			payload: `{"v": 1}`,
			want:    core.Property{Value: core.NumberValue(1), Unit: "celsius", ObservedAt: receivedAt},
		},
		{
			name: "digit key in an object", value: "data.0",
			payload: `{"data": {"0": 7}}`,
			want:    core.Property{Value: core.NumberValue(7), Unit: "celsius", ObservedAt: receivedAt},
		},
		{
			name: "text", kind: ingest.KindText, value: "state",
			payload: `{"state": "open"}`,
			want:    core.Property{Value: core.TextValue("open"), Unit: "celsius", ObservedAt: receivedAt},
		},
		{
			name: "bool", kind: ingest.KindBool, value: "on",
			payload: `{"on": true}`,
			want:    core.Property{Value: core.BoolValue(true), Unit: "celsius", ObservedAt: receivedAt},
		},
		{
			name: "near future time is clamped", value: "v", observedAt: "at",
			payload: `{"v": 1, "at": "2026-01-01T10:01:00Z"}`,
			want:    core.Property{Value: core.NumberValue(1), Unit: "celsius", ObservedAt: receivedAt},
		},
		{name: "missing key", value: "current.t", payload: `{"current": {}}`, wantErr: ingest.ErrInvalidPayload},
		{name: "index out of range", value: "items.2", payload: `{"items": [1, 2]}`, wantErr: ingest.ErrInvalidPayload},
		{name: "index into an object without that key", value: "items.0", payload: `{"items": {"a": 1}}`, wantErr: ingest.ErrInvalidPayload},
		{name: "negative index", value: "items.-1", payload: `{"items": [1]}`, wantErr: ingest.ErrInvalidPayload},
		{name: "key into a number", value: "v.x", payload: `{"v": 1}`, wantErr: ingest.ErrInvalidPayload},
		{name: "null value", value: "v", payload: `{"v": null}`, wantErr: ingest.ErrInvalidPayload},
		{name: "float where text is expected", kind: ingest.KindText, value: "v", payload: `{"v": 1.5}`, wantErr: ingest.ErrInvalidPayload},
		{name: "text where a number is expected", value: "v", payload: `{"v": "1.5"}`, wantErr: ingest.ErrInvalidPayload},
		{name: "number where a bool is expected", kind: ingest.KindBool, value: "v", payload: `{"v": 1}`, wantErr: ingest.ErrInvalidPayload},
		{name: "number out of float range", value: "v", payload: `{"v": 1e400}`, wantErr: ingest.ErrInvalidPayload},
		{name: "time that is not RFC 3339", value: "v", observedAt: "at", payload: `{"v": 1, "at": "01/01/2026"}`, wantErr: ingest.ErrInvalidPayload},
		{name: "time far in the future", value: "v", observedAt: "at", payload: `{"v": 1, "at": "2026-01-01T11:00:00Z"}`, wantErr: ingest.ErrObservedAtInFuture},
		{name: "RFC 3339 time in year 1000", value: "v", observedAt: "at", payload: `{"v": 1, "at": "1000-01-01T00:00:00Z"}`, wantErr: ingest.ErrInvalidPayload},
		{name: "Unix seconds before 1678", value: "v", observedAt: "at", payload: `{"v": 1, "at": -9300000000}`, wantErr: ingest.ErrInvalidPayload},
		{name: "Unix seconds past the int64 limit", value: "v", observedAt: "at", payload: `{"v": 1, "at": -1e19}`, wantErr: ingest.ErrInvalidPayload},
		{name: "index with a plus sign", value: "items.+0", payload: `{"items": [1]}`, wantErr: ingest.ErrInvalidPayload},
		{name: "index with a leading zero", value: "items.00", payload: `{"items": [1]}`, wantErr: ingest.ErrInvalidPayload},
		{name: "text over the length limit", kind: ingest.KindText, value: "v", payload: `{"v": "` + strings.Repeat("a", core.MaxTextLen+1) + `"}`, wantErr: ingest.ErrInvalidPayload},
		{name: "Unix seconds out of range", value: "v", observedAt: "at", payload: `{"v": 1, "at": 1e12}`, wantErr: ingest.ErrInvalidPayload},
		{name: "time of the wrong type", value: "v", observedAt: "at", payload: `{"v": 1, "at": true}`, wantErr: ingest.ErrInvalidPayload},
		{name: "not JSON", value: "v", payload: `{"v":`, wantErr: ingest.ErrInvalidPayload},
		{name: "trailing data", value: "v", payload: `{"v": 1} {"v": 2}`, wantErr: ingest.ErrInvalidPayload},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reading := ingest.Reading{EntityID: room, Property: "temperature", Unit: "celsius", Kind: tt.kind, Value: mustParsePath(t, tt.value)}
			if tt.observedAt != "" {
				reading.ObservedAt = mustParsePath(t, tt.observedAt)
			}
			doc, err := ingest.DecodePayload([]byte(tt.payload))
			var change core.Change
			if err == nil {
				change, err = reading.Change(doc, receivedAt)
			}
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Errorf("error = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("error = %v", err)
			}
			want := core.Change{EntityID: room, Name: "temperature", Property: tt.want}
			if !change.Property.ObservedAt.Equal(want.Property.ObservedAt) || change.Property.Value != want.Property.Value ||
				change.Property.Unit != want.Property.Unit || change.EntityID != want.EntityID || change.Name != want.Name {
				t.Errorf("Change() = %+v, want %+v", change, want)
			}
		})
	}
}

func TestSourceChanges(t *testing.T) {
	room := mustParseID(t, "urn:ngsi-ld:Room:K2.05")
	receivedAt := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	source := ingest.Source{Readings: []ingest.Reading{
		{EntityID: room, Property: "temperature", Unit: "celsius", Value: mustParsePath(t, "t")},
		{EntityID: room, Property: "humidity", Unit: "percent", Value: mustParsePath(t, "h")},
		{EntityID: room, Property: "co2", Unit: "ppm", Value: mustParsePath(t, "c")},
	}}

	changes, errs := source.Changes([]byte(`{"t": 21, "c": 400}`), receivedAt)

	if len(changes) != 2 || changes[0].Name != "temperature" || changes[1].Name != "co2" {
		t.Errorf("Changes() = %+v, want temperature and co2", changes)
	}
	if len(errs) != 1 || !errors.Is(errs[0], ingest.ErrInvalidPayload) || !strings.Contains(errs[0].Error(), "humidity") {
		t.Errorf("Changes() errors = %v, want one ErrInvalidPayload naming humidity", errs)
	}

	changes, errs = source.Changes([]byte(`not json`), receivedAt)
	if len(changes) != 0 || len(errs) != 1 || !errors.Is(errs[0], ingest.ErrInvalidPayload) {
		t.Errorf("Changes(not json) = %v, %v, want no change and one ErrInvalidPayload", changes, errs)
	}
}
