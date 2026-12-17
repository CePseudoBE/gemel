package ingest_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/ingest"
	"github.com/CePseudoBE/gemel/store"
)

const pushToken = "pushpushpushpushpush"

func pushConfig(t *testing.T, st *fakeStore, log *recorder) ingest.PushConfig {
	t.Helper()
	room := mustParseID(t, "urn:ngsi-ld:Room:K2.05")
	return ingest.PushConfig{
		Sources: map[string]ingest.PushSource{"meter": {Token: pushToken, Source: ingest.Source{Readings: []ingest.Reading{
			{EntityID: room, Property: "power", Unit: "KWT", Value: mustParsePath(t, "p")},
			{EntityID: room, Property: "state", Kind: ingest.KindText, Value: mustParsePath(t, "s")},
		}}}},
		Store:   st,
		History: &fakeHistory{},
		Now:     func() time.Time { return fixedNow },
		Logger:  slog.New(log),
	}
}

func push(t *testing.T, handler http.Handler, source, token, contentType, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/ingest/"+source, strings.NewReader(body))
	req.SetPathValue("source", source)
	switch lower, ok := strings.CutPrefix(token, "lower:"); {
	case ok:
		req.Header.Set("Authorization", "bearer "+lower)
	case token != "":
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func mustPushHandler(t *testing.T, cfg ingest.PushConfig) http.Handler {
	t.Helper()
	handler, err := ingest.NewPushHandler(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func TestPushStoresTheReadingsOfAPayload(t *testing.T) {
	st := newFakeStore()
	calls := &callLog{}
	st.log = calls
	cfg := pushConfig(t, st, newRecorder())
	cfg.History = &fakeHistory{log: calls}
	handler := mustPushHandler(t, cfg)

	rec := push(t, handler, "meter", pushToken, "application/json", `{"p": 3.2, "s": "on"}`)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body %q", rec.Code, rec.Body)
	}
	select {
	case changes := <-st.applied:
		if len(changes) != 2 {
			t.Errorf("applied %d changes, want 2", len(changes))
		}
	default:
		t.Fatal("nothing applied")
	}
	if got, want := calls.get(), []string{"append 2", "apply 2"}; !slices.Equal(got, want) {
		t.Errorf("calls = %v, want %v", got, want)
	}
}

// slowStore takes a while to find each entity.
type slowStore struct {
	*fakeStore
	delay time.Duration
}

func (s slowStore) Get(ctx context.Context, id core.EntityID) (core.Entity, error) {
	select {
	case <-ctx.Done():
		return core.Entity{}, ctx.Err()
	case <-time.After(s.delay):
		return core.Entity{ID: id}, nil
	}
}

func TestPushOfManyEntitiesOutlastsOneApplyTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := pushConfig(t, nil, newRecorder())
		cfg.Store = slowStore{newFakeStore(), 2 * time.Second}
		cfg.Sources = map[string]ingest.PushSource{"sparc": {Token: pushToken, Source: sparcSource(t)}}
		var elements []string
		for _, id := range []string{"a", "b", "c", "d"} {
			elements = append(elements, `{"device_id": "urn:ngsi-ld:Device:`+id+`", "time": "2026-01-01T00:00:00Z", "measurements": {"t": {"value": 1, "unit": "CEL"}}}`)
		}

		rec := push(t, mustPushHandler(t, cfg), "sparc", pushToken, "application/json", "["+strings.Join(elements, ",")+"]")

		if rec.Code != http.StatusAccepted {
			t.Errorf("status = %d, want 202; body %q", rec.Code, rec.Body)
		}
	})
}

func TestPushAnswersAfterTheServerWriteTimeout(t *testing.T) {
	cfg := pushConfig(t, nil, newRecorder())
	cfg.Store = slowStore{newFakeStore(), 300 * time.Millisecond}
	cfg.Sources = map[string]ingest.PushSource{"sparc": {Token: pushToken, Source: sparcSource(t)}}
	mux := http.NewServeMux()
	mux.Handle("POST /ingest/{source}", mustPushHandler(t, cfg))
	server := httptest.NewUnstartedServer(mux)
	server.Config.WriteTimeout = 100 * time.Millisecond
	server.Start()
	defer server.Close()
	body := `[{"device_id": "urn:ngsi-ld:Device:a", "time": "2026-01-01T00:00:00Z", "measurements": {"t": {"value": 1, "unit": "CEL"}}}]`
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/ingest/sparc", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+pushToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatalf("no answer after a slow write: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Errorf("status = %d, want 202", resp.StatusCode)
	}
}

func TestPushStatuses(t *testing.T) {
	tests := []struct {
		name        string
		source      string
		token       string
		contentType string
		body        string
		storeErr    error
		want        int
	}{
		{name: "JSON with a charset", source: "meter", token: pushToken, contentType: "application/json; charset=utf-8", body: `{"p": 1}`, want: http.StatusAccepted},
		{name: "body at the limit", source: "meter", token: pushToken, contentType: "application/json", body: `{"p": 1, "pad": "` + strings.Repeat("a", 64<<10-19) + `"}`, want: http.StatusAccepted},
		{name: "some readings invalid", source: "meter", token: pushToken, contentType: "application/json", body: `{"p": 3.2}`, want: http.StatusAccepted},
		{name: "every reading invalid", source: "meter", token: pushToken, contentType: "application/json", body: `{"x": 1}`, want: http.StatusBadRequest},
		{name: "not JSON", source: "meter", token: pushToken, contentType: "application/json", body: `{"p":`, want: http.StatusBadRequest},
		{name: "wrong content type", source: "meter", token: pushToken, contentType: "text/plain", body: `{"p": 1}`, want: http.StatusUnsupportedMediaType},
		{name: "body over the limit", source: "meter", token: pushToken, contentType: "application/json", body: `{"p": 1, "pad": "` + strings.Repeat("a", 64<<10) + `"}`, want: http.StatusRequestEntityTooLarge},
		{name: "lowercase scheme", source: "meter", token: "lower:" + pushToken, contentType: "application/json", body: `{"p": 1}`, want: http.StatusAccepted},
		{name: "no token", source: "meter", contentType: "application/json", body: `{"p": 1}`, want: http.StatusUnauthorized},
		{name: "wrong token", source: "meter", token: pushToken + "x", contentType: "application/json", body: `{"p": 1}`, want: http.StatusUnauthorized},
		{name: "unknown source", source: "other", token: pushToken, contentType: "application/json", body: `{"p": 1}`, want: http.StatusUnauthorized},
		{name: "store failure", source: "meter", token: pushToken, contentType: "application/json", body: `{"p": 1}`, storeErr: errors.New("disk on fire"), want: http.StatusServiceUnavailable},
		{name: "change rejected by the store", source: "meter", token: pushToken, contentType: "application/json", body: `{"p": 1}`, storeErr: store.ErrNotFound, want: http.StatusBadRequest},
		{name: "invalid change", source: "meter", token: pushToken, contentType: "application/json", body: `{"p": 1}`, storeErr: core.ErrNameClash, want: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := newFakeStore(tt.storeErr)
			handler := mustPushHandler(t, pushConfig(t, st, newRecorder()))
			rec := push(t, handler, tt.source, tt.token, tt.contentType, tt.body)
			if rec.Code != tt.want {
				t.Errorf("status = %d, want %d; body %q", rec.Code, tt.want, rec.Body)
			}
		})
	}
}

func TestPushRefusalsLookTheSame(t *testing.T) {
	handler := mustPushHandler(t, pushConfig(t, newFakeStore(), newRecorder()))
	wrongToken := push(t, handler, "meter", pushToken+"x", "application/json", `{"p": 1}`)
	unknown := push(t, handler, "other", pushToken, "application/json", `{"p": 1}`)
	if wrongToken.Header().Get("WWW-Authenticate") != "Bearer" {
		t.Errorf("WWW-Authenticate = %q, want Bearer", wrongToken.Header().Get("WWW-Authenticate"))
	}
	if wrongToken.Code != unknown.Code || wrongToken.Body.String() != unknown.Body.String() {
		t.Errorf("wrong token gave %d %q, unknown source gave %d %q; want the same answer",
			wrongToken.Code, wrongToken.Body, unknown.Code, unknown.Body)
	}
}

func TestPushDoesNotLogTheToken(t *testing.T) {
	log := newRecorder()
	handler := mustPushHandler(t, pushConfig(t, newFakeStore(), log))
	push(t, handler, "meter", pushToken+"x", "application/json", `{"p": 1}`)
	push(t, handler, "meter", pushToken, "application/json", `{"x": 1}`)
	if strings.Contains(log.all(), pushToken) {
		t.Error("a log record holds the push token")
	}
}

func TestNewPushHandlerRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name   string
		modify func(*ingest.PushConfig)
	}{
		{name: "no sources", modify: func(c *ingest.PushConfig) { c.Sources = nil }},
		{name: "short token", modify: func(c *ingest.PushConfig) {
			s := c.Sources["meter"]
			s.Token = "short"
			c.Sources["meter"] = s
		}},
		{name: "token with a space", modify: func(c *ingest.PushConfig) {
			s := c.Sources["meter"]
			s.Token = "0123456789 abcdef"
			c.Sources["meter"] = s
		}},
		{name: "source with no readings", modify: func(c *ingest.PushConfig) {
			c.Sources["meter"] = ingest.PushSource{Token: pushToken}
		}},
		{name: "no store", modify: func(c *ingest.PushConfig) { c.Store = nil }},
		{name: "no history", modify: func(c *ingest.PushConfig) { c.History = nil }},
		{name: "no clock", modify: func(c *ingest.PushConfig) { c.Now = nil }},
		{name: "no logger", modify: func(c *ingest.PushConfig) { c.Logger = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := pushConfig(t, newFakeStore(), newRecorder())
			tt.modify(&cfg)
			if _, err := ingest.NewPushHandler(cfg); !errors.Is(err, ingest.ErrInvalidConfig) {
				t.Errorf("NewPushHandler() error = %v, want ErrInvalidConfig", err)
			}
		})
	}
}
