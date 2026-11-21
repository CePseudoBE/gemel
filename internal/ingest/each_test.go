package ingest_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/ingest"
	"github.com/CePseudoBE/gemel/store"
)

func sparcSource(t *testing.T) ingest.Source {
	t.Helper()
	return ingest.Source{Each: &ingest.Each{
		Type:         "Device",
		EntityID:     mustParsePath(t, "device_id"),
		ObservedAt:   mustParsePath(t, "time"),
		Measurements: mustParsePath(t, "measurements"),
	}}
}

func TestEachReadsTheSPARCFixture(t *testing.T) {
	payload, err := os.ReadFile(filepath.Join("testdata", "sparc_latest.json"))
	if err != nil {
		t.Fatal(err)
	}
	receivedAt := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)

	changes, errs := sparcSource(t).Changes(payload, receivedAt)

	if len(errs) != 0 {
		t.Fatalf("errors = %v, want none", errs)
	}
	want := []string{
		"urn:ngsi-ld:Device:test-001 atmosphericPressure 1003.7 A97 2026-11-21T10:00:00Z",
		"urn:ngsi-ld:Device:test-001 batteryVoltage 3.612 VLT 2026-11-21T10:00:00Z",
		"urn:ngsi-ld:Device:test-001 co2 413 59 2026-11-21T10:00:00Z",
		"urn:ngsi-ld:Device:test-001 relativeHumidity 39.3 P1 2026-11-21T10:00:00Z",
		"urn:ngsi-ld:Device:test-001 temperature 17.74 CEL 2026-11-21T10:00:00Z",
		"urn:ngsi-ld:Device:test-002 atmosphericPressure 1003.5 A97 2026-11-21T10:05:00Z",
		"urn:ngsi-ld:Device:test-002 batteryVoltage 3.587 VLT 2026-11-21T10:05:00Z",
		"urn:ngsi-ld:Device:test-002 relativeHumidity 41.2 P1 2026-11-21T10:05:00Z",
		"urn:ngsi-ld:Device:test-002 temperature 18.1 CEL 2026-11-21T10:05:00Z",
	}
	if len(changes) != len(want) {
		t.Fatalf("changes = %+v, want %d", changes, len(want))
	}
	for i, c := range changes {
		value, _ := c.Property.Value.Number()
		got := c.EntityID.String() + " " + c.Name + " " + trimFloat(value) + " " + c.Property.Unit + " " + c.Property.ObservedAt.UTC().Format(time.RFC3339)
		if got != want[i] {
			t.Errorf("change %d = %q, want %q", i, got, want[i])
		}
	}
}

func trimFloat(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func TestEachSkipsBadElementsAndKeepsTheRest(t *testing.T) {
	receivedAt := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	payload := `[
		{"device_id": "urn:ngsi-ld:Device:a", "time": "2026-11-21T10:00:00Z", "measurements": {
			"t": {"value": 1, "unit": "CEL"},
			"type": {"value": 2},
			"label": {"value": "on"},
			"bad unit": {"value": 3, "unit": "C\u0000"}
		}},
		{"device_id": "not a urn", "time": "2026-11-21T10:00:00Z", "measurements": {"t": {"value": 1}}},
		{"device_id": "urn:ngsi-ld:Room:k105", "time": "2026-11-21T10:00:00Z", "measurements": {"area": {"value": 0}}},
		{"device_id": "urn:ngsi-ld:Device:` + strings.Repeat("x", 300) + `", "time": "2026-11-21T10:00:00Z", "measurements": {"t": {"value": 1}}},
		{"device_id": "urn:ngsi-ld:Device:e", "time": "2026-11-21T10:00:00Z", "measurements": {"t": {"value": 1, "unit": 5}}},
		{"device_id": "urn:ngsi-ld:Device:b", "time": "2026-11-21T13:00:00Z", "measurements": {"t": {"value": 1}}},
		{"device_id": "urn:ngsi-ld:Device:c", "time": "2026-11-21T10:00:00Z", "measurements": []},
		{"device_id": "urn:ngsi-ld:Device:d", "time": "2026-11-21T10:00:00Z", "measurements": {"t": {"value": 4}}}
	]`

	changes, errs := sparcSource(t).Changes([]byte(payload), receivedAt)

	if len(changes) != 2 || changes[0].EntityID.String() != "urn:ngsi-ld:Device:a" || changes[1].EntityID.String() != "urn:ngsi-ld:Device:d" {
		t.Errorf("changes = %+v, want a.t and d.t", changes)
	}
	if len(errs) != 9 {
		t.Errorf("errors = %v, want 9 (reserved name, text value, bad unit, bad ID, other type, ID too long, unit not text, future time, measurements not a map)", errs)
	}
	for _, c := range changes {
		if c.Name != "t" {
			t.Errorf("change %+v, want only t properties", c)
		}
	}
	for _, err := range errs {
		if !errors.Is(err, ingest.ErrInvalidPayload) {
			t.Errorf("error %v does not wrap ErrInvalidPayload", err)
		}
	}
}

func TestEachRejectsAPayloadThatIsNotAnArray(t *testing.T) {
	changes, errs := sparcSource(t).Changes([]byte(`{"device_id": "urn:ngsi-ld:Device:a"}`), time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC))
	if len(changes) != 0 || len(errs) != 1 || !errors.Is(errs[0], ingest.ErrInvalidPayload) {
		t.Errorf("Changes() = %v, %v, want one ErrInvalidPayload", changes, errs)
	}
}

func TestEachRejectsTooManyElements(t *testing.T) {
	payload := "[" + repeatJoin(`{"device_id": "urn:ngsi-ld:Device:a", "time": "2026-11-21T10:00:00Z", "measurements": {}}`, ingest.MaxEachElements+1) + "]"
	changes, errs := sparcSource(t).Changes([]byte(payload), time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC))
	if len(changes) != 0 || len(errs) != 1 || !errors.Is(errs[0], ingest.ErrInvalidPayload) {
		t.Errorf("Changes() = %d changes, %v, want one ErrInvalidPayload", len(changes), errs)
	}
}

func repeatJoin(s string, n int) string {
	return strings.Repeat(s+",", n-1) + s
}

func TestSourceValidateWithEach(t *testing.T) {
	tests := []struct {
		name   string
		source func(t *testing.T) ingest.Source
	}{
		{name: "each and readings", source: func(t *testing.T) ingest.Source {
			t.Helper()
			s := sparcSource(t)
			s.Readings = []ingest.Reading{{EntityID: mustParseID(t, "urn:ngsi-ld:Room:a"), Property: "t", Value: mustParsePath(t, "t")}}
			return s
		}},
		{name: "no type", source: func(t *testing.T) ingest.Source {
			t.Helper()
			s := sparcSource(t)
			s.Each.Type = ""
			return s
		}},
		{name: "type that is not a URN segment", source: func(t *testing.T) ingest.Source {
			t.Helper()
			s := sparcSource(t)
			s.Each.Type = "a:b"
			return s
		}},
		{name: "no entity path", source: func(t *testing.T) ingest.Source {
			t.Helper()
			s := sparcSource(t)
			s.Each.EntityID = nil
			return s
		}},
		{name: "no measurements path", source: func(t *testing.T) ingest.Source {
			t.Helper()
			s := sparcSource(t)
			s.Each.Measurements = nil
			return s
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.source(t).Validate(); !errors.Is(err, ingest.ErrInvalidConfig) {
				t.Errorf("Validate() = %v, want ErrInvalidConfig", err)
			}
		})
	}
	if err := sparcSource(t).Validate(); err != nil {
		t.Errorf("Validate() of the SPARC source = %v, want nil", err)
	}
}

type creatingStore struct {
	*fakeStore
	mu        sync.Mutex
	created   []string
	stored    map[string]core.Entity
	getErr    error
	createErr error
}

func (s *creatingStore) Get(_ context.Context, id core.EntityID) (core.Entity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.stored[id.String()]; ok {
		return e, nil
	}
	switch {
	case s.getErr != nil:
		return core.Entity{}, s.getErr
	case slices.Contains(s.created, id.String()):
		return core.Entity{ID: id}, nil
	}
	return core.Entity{}, store.ErrNotFound
}

func (s *creatingStore) Create(_ context.Context, e core.Entity) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.created = append(s.created, e.ID.String())
	return s.createErr
}

func TestPushCreatesEntitiesAndSkipsChangesTheirEntityCannotTake(t *testing.T) {
	tests := []struct {
		name        string
		store       func(*fakeStore) *creatingStore
		body        string
		wantCode    int
		wantApplied int
	}{
		{
			name: "new devices", store: func(f *fakeStore) *creatingStore { return &creatingStore{fakeStore: f} },
			body: `[{"device_id": "urn:ngsi-ld:Device:a", "time": "2026-01-01T10:00:00Z", "measurements": {"t": {"value": 1}}},
				{"device_id": "urn:ngsi-ld:Device:b", "time": "2026-01-01T10:00:00Z", "measurements": {"t": {"value": 2}}}]`,
			wantCode: http.StatusAccepted, wantApplied: 2,
		},
		{
			name: "created meanwhile by another write", store: func(f *fakeStore) *creatingStore {
				return &creatingStore{fakeStore: f, createErr: store.ErrAlreadyExists}
			}, body: `[{"device_id": "urn:ngsi-ld:Device:a", "time": "2026-01-01T10:00:00Z", "measurements": {"t": {"value": 1}}}]`,
			wantCode: http.StatusAccepted, wantApplied: 1,
		},
		{
			name: "name of a relationship of the stored entity", store: func(f *fakeStore) *creatingStore {
				parent := core.Entity{ID: mustParseIDNoT("urn:ngsi-ld:Room:k105")}
				device := core.Entity{ID: mustParseIDNoT("urn:ngsi-ld:Device:a"), Relationships: map[string]core.EntityID{core.IsPartOf: parent.ID}}
				return &creatingStore{fakeStore: f, stored: map[string]core.Entity{device.ID.String(): device}}
			}, body: `[{"device_id": "urn:ngsi-ld:Device:a", "time": "2026-01-01T10:00:00Z", "measurements": {"isPartOf": {"value": 1}, "t": {"value": 3}}}]`,
			wantCode: http.StatusAccepted, wantApplied: 1,
		},
		{
			name: "store unreachable", store: func(f *fakeStore) *creatingStore {
				return &creatingStore{fakeStore: f, getErr: errors.New("disk on fire")}
			}, body: `[{"device_id": "urn:ngsi-ld:Device:a", "time": "2026-01-01T10:00:00Z", "measurements": {"t": {"value": 1}}}]`,
			wantCode: http.StatusServiceUnavailable,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := tt.store(newFakeStore())
			cfg := pushConfig(t, st.fakeStore, newRecorder())
			cfg.Store = st
			cfg.Sources = map[string]ingest.PushSource{"meter": {Token: pushToken, Source: sparcSource(t)}}
			rec := push(t, mustPushHandler(t, cfg), "meter", pushToken, "application/json", tt.body)
			if rec.Code != tt.wantCode {
				t.Fatalf("status = %d, want %d; body %q", rec.Code, tt.wantCode, rec.Body)
			}
			if tt.wantApplied == 0 {
				return
			}
			select {
			case changes := <-st.applied:
				if len(changes) != tt.wantApplied {
					t.Errorf("applied %+v, want %d changes", changes, tt.wantApplied)
				}
			default:
				t.Fatal("nothing applied")
			}
		})
	}
}

func mustParseIDNoT(s string) core.EntityID {
	id, err := core.ParseEntityID(s)
	if err != nil {
		panic(err)
	}
	return id
}

func TestPollCreatesTheEntitiesOfAnEachSource(t *testing.T) {
	payload, err := os.ReadFile(filepath.Join("testdata", "sparc_latest.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(jsonHandler(string(payload)))
	t.Cleanup(srv.Close)
	h := newPullHarness()
	st := &creatingStore{fakeStore: h.store}
	cfg := pullConfig(t, srv.URL, h)
	cfg.Source = sparcSource(t)
	cfg.Store = st
	cfg.Now = func() time.Time { return time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC) }
	startPoll(t, cfg)

	select {
	case changes := <-h.store.applied:
		if len(changes) != 9 {
			t.Errorf("applied %d changes, want 9", len(changes))
		}
	case <-time.After(testDeadline):
		t.Fatal("nothing applied")
	}
	h.nextWait(t)
	h.tick(t)
	select {
	case <-h.store.applied:
	case <-time.After(testDeadline):
		t.Fatal("the second poll applied nothing")
	}
	h.nextWait(t)
	st.mu.Lock()
	defer st.mu.Unlock()
	if want := []string{"urn:ngsi-ld:Device:test-001", "urn:ngsi-ld:Device:test-002"}; !slices.Equal(st.created, want) {
		t.Errorf("created = %v, want each device once over two polls", st.created)
	}
}
