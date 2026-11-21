package ingest_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/internal/ingest"
)

type pullHarness struct {
	store *fakeStore
	log   *recorder
	ticks chan time.Time
	waits chan time.Duration
}

func pullConfig(t *testing.T, url string, h *pullHarness) ingest.PullConfig {
	t.Helper()
	room := mustParseID(t, "urn:ngsi-ld:Room:K2.05")
	return ingest.PullConfig{
		Name:     "weather",
		URL:      url,
		Interval: 10 * time.Second,
		Timeout:  time.Second,
		Source: ingest.Source{Readings: []ingest.Reading{
			{EntityID: room, Property: "outside", Unit: "CEL", Value: mustParsePath(t, "current.t")},
		}},
		Store:   h.store,
		History: &fakeHistory{},
		Now:     func() time.Time { return fixedNow },
		After: func(d time.Duration) <-chan time.Time {
			h.waits <- d
			return h.ticks
		},
		Logger: slog.New(h.log),
	}
}

func newPullHarness() *pullHarness {
	return &pullHarness{store: newFakeStore(), log: newRecorder(), ticks: make(chan time.Time), waits: make(chan time.Duration, 16)}
}

func startPoll(t *testing.T, cfg ingest.PullConfig) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ingest.Poll(ctx, cfg) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Poll() after cancel = %v, want nil", err)
			}
		case <-time.After(testDeadline):
			t.Error("Poll did not return after ctx cancellation")
		}
	})
}

func (h *pullHarness) nextWait(t *testing.T) time.Duration {
	t.Helper()
	select {
	case d := <-h.waits:
		return d
	case <-time.After(testDeadline):
		t.Fatal("timed out waiting for the poll to wait for its next tick")
		return 0
	}
}

func (h *pullHarness) tick(t *testing.T) {
	t.Helper()
	select {
	case h.ticks <- fixedNow:
	case <-time.After(testDeadline):
		t.Fatal("timed out sending a tick")
	}
}

func jsonHandler(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(body))
	}
}

func TestPollStoresEachResponseOnEveryTick(t *testing.T) {
	var mu sync.Mutex
	values := []string{`{"current": {"t": 4.5}}`, `{"current": {"t": 5}}`}
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		gotAuth = r.Header.Get("Authorization")
		if len(values) == 0 {
			http.Error(w, "no more values", http.StatusInternalServerError)
			return
		}
		jsonHandler(values[0])(w, r)
		values = values[1:]
	}))
	t.Cleanup(srv.Close)
	h := newPullHarness()
	cfg := pullConfig(t, srv.URL, h)
	cfg.Headers = http.Header{"Authorization": {"Bearer secret"}}
	startPoll(t, cfg)

	if value, _ := h.store.next(t).Property.Value.Number(); value != 4.5 {
		t.Errorf("first value = %v, want 4.5", value)
	}
	if d := h.nextWait(t); d != 10*time.Second {
		t.Errorf("wait = %s, want the 10s interval", d)
	}
	h.tick(t)
	if value, _ := h.store.next(t).Property.Value.Number(); value != 5 {
		t.Errorf("second value = %v, want 5", value)
	}
	mu.Lock()
	defer mu.Unlock()
	if gotAuth != "Bearer secret" {
		t.Errorf("Authorization = %q, want the configured header", gotAuth)
	}
}

func TestPollKeepsGoingAfterABadResponse(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{name: "server error", handler: func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "boom", http.StatusInternalServerError) }},
		{name: "not JSON", handler: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`{"current": {"t": 1}}`))
		}},
		{name: "body over the limit", handler: jsonHandler(`{"current": {"t": 1}, "pad": "` + strings.Repeat("a", 1<<20) + `"}`)},
		{name: "timeout", handler: func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }},
		{name: "invalid payload", handler: jsonHandler(`{"current": {}}`)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var mu sync.Mutex
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				calls++
				first := calls == 1
				mu.Unlock()
				if first {
					tt.handler(w, r)
					return
				}
				jsonHandler(`{"current": {"t": 7}}`)(w, r)
			}))
			t.Cleanup(srv.Close)
			h := newPullHarness()
			cfg := pullConfig(t, srv.URL+"/data?key=s3cret", h)
			cfg.Timeout = 100 * time.Millisecond
			startPoll(t, cfg)

			h.nextWait(t)
			if !h.log.hasLevel(slog.LevelWarn) {
				t.Error("no warning logged for the bad response")
			}
			if logs := h.log.all(); strings.Contains(logs, "s3cret") || strings.Contains(logs, "/data") {
				t.Errorf("a log record holds the URL path or query:\n%s", logs)
			}
			if !strings.Contains(h.log.all(), "weather") {
				t.Error("no log record names the source")
			}
			h.tick(t)
			if value, _ := h.store.next(t).Property.Value.Number(); value != 7 {
				t.Errorf("value after the bad response = %v, want 7", value)
			}
		})
	}
}

func TestPollRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name   string
		modify func(*ingest.PullConfig)
	}{
		{name: "no name", modify: func(c *ingest.PullConfig) { c.Name = "" }},
		{name: "no URL", modify: func(c *ingest.PullConfig) { c.URL = "" }},
		{name: "URL with only a port", modify: func(c *ingest.PullConfig) { c.URL = "http://:80/x" }},
		{name: "URL with credentials", modify: func(c *ingest.PullConfig) { c.URL = "https://user:pass@example.test/api" }},
		{name: "empty header name", modify: func(c *ingest.PullConfig) { c.Headers = http.Header{"": {"v"}} }},
		{name: "Host header", modify: func(c *ingest.PullConfig) { c.Headers = http.Header{"host": {"other.test"}} }},
		{name: "negative apply timeout", modify: func(c *ingest.PullConfig) { c.ApplyTimeout = -time.Second }},
		{name: "file URL", modify: func(c *ingest.PullConfig) { c.URL = "file:///etc/passwd" }},
		{name: "URL without a host", modify: func(c *ingest.PullConfig) { c.URL = "http:///x" }},
		{name: "interval under 10s", modify: func(c *ingest.PullConfig) { c.Interval = 9 * time.Second }},
		{name: "interval over a day", modify: func(c *ingest.PullConfig) { c.Interval = 25 * time.Hour }},
		{name: "negative timeout", modify: func(c *ingest.PullConfig) { c.Timeout = -time.Second }},
		{name: "timeout over the interval", modify: func(c *ingest.PullConfig) { c.Timeout = time.Minute }},
		{name: "header name with a space", modify: func(c *ingest.PullConfig) { c.Headers = http.Header{"X Key": {"v"}} }},
		{name: "header value with a newline", modify: func(c *ingest.PullConfig) { c.Headers = http.Header{"X-Key": {"a\nb"}} }},
		{name: "no readings", modify: func(c *ingest.PullConfig) { c.Source = ingest.Source{} }},
		{name: "no store", modify: func(c *ingest.PullConfig) { c.Store = nil }},
		{name: "no history", modify: func(c *ingest.PullConfig) { c.History = nil }},
		{name: "no clock", modify: func(c *ingest.PullConfig) { c.Now = nil }},
		{name: "no logger", modify: func(c *ingest.PullConfig) { c.Logger = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := pullConfig(t, "https://example.test/api", newPullHarness())
			tt.modify(&cfg)
			if err := ingest.Poll(t.Context(), cfg); !errors.Is(err, ingest.ErrInvalidConfig) {
				t.Errorf("Poll() = %v, want ErrInvalidConfig", err)
			}
		})
	}
}

func TestPollStoreErrorIsLoggedAndTheNextPollRuns(t *testing.T) {
	srv := httptest.NewServer(jsonHandler(`{"current": {"t": 3}}`))
	t.Cleanup(srv.Close)
	h := newPullHarness()
	h.store = newFakeStore(errors.New("disk on fire"))
	startPoll(t, pullConfig(t, srv.URL, h))

	h.store.next(t)
	h.nextWait(t)
	if !h.log.hasLevel(slog.LevelError) {
		t.Error("no error logged for the store failure")
	}
	h.tick(t)
	if got := h.store.next(t); got.Name != "outside" {
		t.Errorf("Name = %q, want outside", got.Name)
	}
}

func TestPollFollowsAtMostThreeRedirects(t *testing.T) {
	var mu sync.Mutex
	hits := 0
	looping := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if looping {
			hits++
			http.Redirect(w, r, r.URL.Path, http.StatusFound)
			return
		}
		jsonHandler(`{"current": {"t": 7}}`)(w, r)
	}))
	t.Cleanup(srv.Close)
	h := newPullHarness()
	startPoll(t, pullConfig(t, srv.URL+"/loop", h))

	h.nextWait(t)
	mu.Lock()
	if hits != 4 {
		t.Errorf("requests = %d, want the first one and 3 redirects", hits)
	}
	looping = false
	mu.Unlock()
	h.tick(t)
	if value, _ := h.store.next(t).Property.Value.Number(); value != 7 {
		t.Errorf("value after the redirect loop = %v, want 7", value)
	}
}

func TestPollDoesNotFollowARedirectToAnotherHost(t *testing.T) {
	var mu sync.Mutex
	var leaked string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		leaked = r.Header.Get("X-Api-Key") + "|called"
		mu.Unlock()
		jsonHandler(`{"current": {"t": 1}}`)(w, r)
	}))
	t.Cleanup(other.Close)
	srv := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusFound))
	t.Cleanup(srv.Close)
	h := newPullHarness()
	cfg := pullConfig(t, srv.URL, h)
	cfg.Headers = http.Header{"X-Api-Key": {"s3cret"}}
	startPoll(t, cfg)

	h.nextWait(t)
	if !h.log.hasLevel(slog.LevelWarn) {
		t.Error("no warning logged for the refused redirect")
	}
	mu.Lock()
	defer mu.Unlock()
	if leaked != "" {
		t.Errorf("the other host was called (header %q)", leaked)
	}
}
