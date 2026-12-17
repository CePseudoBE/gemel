package ingest_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/ingest"
	"github.com/CePseudoBE/gemel/store"
)

func statusReports(t *testing.T, statuses ...*ingest.Status) (string, []ingest.StatusReport) {
	t.Helper()
	rec := httptest.NewRecorder()
	ingest.StatusHandler(statuses).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/sources", http.NoBody))
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
	var reports []ingest.StatusReport
	if err := json.Unmarshal(rec.Body.Bytes(), &reports); err != nil {
		t.Fatalf("decode %q: %v", rec.Body, err)
	}
	return rec.Body.String(), reports
}

func TestStatusAfterAGoodAndABadPoll(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			jsonHandler(`{"current": {"t": 4.5}}`)(w, r)
			return
		}
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	h := newPullHarness()
	cfg := pullConfig(t, srv.URL+"/v1?key=s3cret-query", h)
	cfg.Headers = http.Header{"X-Api-Key": {"s3cret-header"}}
	cfg.Status = ingest.NewStatus("weather", "pull")
	startPoll(t, cfg)

	h.store.next(t)
	h.nextWait(t)
	h.tick(t)
	h.nextWait(t)

	body, reports := statusReports(t, cfg.Status)
	if len(reports) != 1 {
		t.Fatalf("reports = %+v, want one", reports)
	}
	got := reports[0]
	switch {
	case got.Name != "weather" || got.Kind != "pull":
		t.Errorf("name, kind = %q, %q", got.Name, got.Kind)
	case got.Stored != 1 || got.Skipped != 0:
		t.Errorf("stored, skipped = %d, %d, want 1, 0", got.Stored, got.Skipped)
	case !got.LastSuccess.Equal(fixedNow) || !got.LastErrorAt.Equal(fixedNow):
		t.Errorf("lastSuccess, lastErrorAt = %s, %s, want both at %s", got.LastSuccess, got.LastErrorAt, fixedNow)
	case !strings.Contains(got.LastError, "500"):
		t.Errorf("lastError = %q, want the status code", got.LastError)
	}
	if strings.Contains(body, "s3cret") || strings.Contains(body, "/v1") {
		t.Errorf("status output holds a secret or the URL: %s", body)
	}
}

func TestStatusCountsPushedReadings(t *testing.T) {
	tests := []struct {
		name        string
		storeErrs   []error
		bodies      []string
		contentType string
		wantStored  int
		wantSkipped int
	}{
		{name: "stored and partly invalid", bodies: []string{`{"p": 3.2, "s": "on"}`, `{"p": 3.2}`}, wantStored: 3, wantSkipped: 1},
		{name: "rejected by the store", storeErrs: []error{store.ErrNotFound}, bodies: []string{`{"p": 3.2}`}, wantSkipped: 2},
		{name: "store failure then a retry", storeErrs: []error{errors.New("disk on fire")}, bodies: []string{`{"p": 3.2}`, `{"p": 3.2}`}, wantStored: 1, wantSkipped: 1},
		{name: "wrong content type", bodies: []string{`{"p": 3.2}`}, contentType: "text/plain", wantSkipped: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := pushConfig(t, newFakeStore(tt.storeErrs...), newRecorder())
			status := ingest.NewStatus("meter", "push")
			meter := cfg.Sources["meter"]
			meter.Status = status
			cfg.Sources["meter"] = meter
			handler := mustPushHandler(t, cfg)
			contentType := tt.contentType
			if contentType == "" {
				contentType = "application/json"
			}
			for _, body := range tt.bodies {
				push(t, handler, "meter", pushToken, contentType, body)
			}
			got := status.Report()
			if got.Stored != tt.wantStored || got.Skipped != tt.wantSkipped || got.LastError == "" {
				t.Errorf("report = %+v, want %d stored, %d skipped and the last error", got, tt.wantStored, tt.wantSkipped)
			}
		})
	}
}

func TestStatusIgnoresUnauthorizedPushes(t *testing.T) {
	cfg := pushConfig(t, newFakeStore(), newRecorder())
	status := ingest.NewStatus("meter", "push")
	meter := cfg.Sources["meter"]
	meter.Status = status
	cfg.Sources["meter"] = meter
	handler := mustPushHandler(t, cfg)

	push(t, handler, "meter", pushToken+"x", "text/plain", `{"p": 3.2}`)

	if got := status.Report(); got != (ingest.StatusReport{Name: "meter", Kind: "push"}) {
		t.Errorf("report = %+v, want nothing recorded", got)
	}
}

func TestStatusGivesAFixedMessageForACollectorCrash(t *testing.T) {
	h := newCollectorHarness()
	cfg := h.config(func(context.Context, ingest.EmitFunc) error {
		return errors.New("GET https://api.test/v1?apikey=s3cret: refused")
	})
	cfg.Status = ingest.NewStatus("meter", "collector")
	startCollector(t, cfg)

	h.nextWait(t)
	if got := cfg.Status.Report().LastError; got == "" || strings.Contains(got, "s3cret") {
		t.Errorf("lastError = %q, want a fixed message without the collector's error text", got)
	}
}

func TestStatusCountsMQTTReadings(t *testing.T) {
	srv, url := startBroker(t)
	st := newFakeStore()
	cfg := testConfig(url, st, slog.New(newRecorder()), mustParseID(t, "urn:ngsi-ld:Room:K2.05"))
	status := ingest.NewStatus("mappings", "mqtt")
	cfg.Statuses = map[string]*ingest.Status{testTopic: status}
	startRun(t, cfg)
	waitSubscribed(t, srv, testTopic)

	publish(t, srv, testTopic, `not json`)
	publish(t, srv, testTopic, `{"value": 1}`)
	st.next(t)
	poll(t, testDeadline, "the status to count the stored reading", func() bool { return status.Report().Stored == 1 })

	if got := status.Report(); got.Skipped != 1 || got.LastError == "" {
		t.Errorf("report = %+v, want 1 skipped and the last error", got)
	}
}

func TestStatusShowsALostBrokerConnection(t *testing.T) {
	srv, url := startBroker(t)
	logs := newRecorder()
	cfg := testConfig(url, newFakeStore(), slog.New(logs), mustParseID(t, "urn:ngsi-ld:Room:K2.05"))
	status := ingest.NewStatus("mappings", "mqtt")
	cfg.Statuses = map[string]*ingest.Status{testTopic: status}
	startRun(t, cfg)
	waitSubscribed(t, srv, testTopic)

	for _, client := range srv.Clients.GetAll() {
		if !client.Net.Inline {
			client.Stop(errors.New("dropped by the test"))
		}
	}

	poll(t, testDeadline, "the status to show the lost connection", func() bool { return status.Report().LastError != "" })
	if got := status.Report(); got.Skipped != 0 || got.LastErrorAt.IsZero() {
		t.Errorf("report = %+v, want a dated error and nothing skipped", got)
	}
	if !logs.hasMessage(slog.LevelWarn, "connection to the MQTT broker lost, reconnecting") {
		t.Errorf("logs = %s, want a warning about the lost connection", logs.all())
	}
	poll(t, reconnectWindow, "the new connection to be logged", func() bool {
		return strings.Count(logs.all(), "connected to the MQTT broker") == 2
	})
}

func TestStatusCountsCollectorEmits(t *testing.T) {
	h := newCollectorHarness()
	cfg := h.config(func(ctx context.Context, emit ingest.EmitFunc) error {
		_ = emit(ctx, []core.Change{reading(t, 1, fixedNow)})
		_ = emit(ctx, []core.Change{reading(t, 1, fixedNow.Add(time.Hour))})
		<-ctx.Done()
		return nil
	})
	cfg.Status = ingest.NewStatus("meter", "collector")
	startCollector(t, cfg)

	h.store.next(t)
	poll(t, testDeadline, "the status to record the rejected emit", func() bool { return cfg.Status.Report().Skipped == 1 })
	if got := cfg.Status.Report(); got.Stored != 1 || !strings.Contains(got.LastError, "future") {
		t.Errorf("report = %+v, want 1 stored and a future-time error", got)
	}
}

func TestStatusReportsAreSortedByName(t *testing.T) {
	_, reports := statusReports(t, ingest.NewStatus("weather", "pull"), ingest.NewStatus("air", "mqtt"))
	if len(reports) != 2 || reports[0].Name != "air" || reports[1].Name != "weather" {
		t.Errorf("reports = %+v, want air then weather", reports)
	}
}
