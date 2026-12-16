package api_test

import (
	"bufio"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/CePseudoBE/gemel/bus"
	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/api"
)

// oneStream is a bus with a single subscriber that the test feeds.
type oneStream chan bus.Event

func (s oneStream) Publish(context.Context, bus.Event) error { return nil }

func (s oneStream) Subscribe(context.Context) (<-chan bus.Event, error) { return s, nil }

func reading(t *testing.T, id string) core.Change {
	t.Helper()
	at := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	return core.Change{EntityID: mustParseID(t, id), Name: "co2", Property: core.Property{Value: core.NumberValue(900), Unit: "ppm", ObservedAt: at}}
}

// listen returns the data lines of the stream at path, ended when the server closes it.
func listen(t *testing.T, cfg api.Config, path string) (int, <-chan string) {
	t.Helper()
	cfg.History, cfg.Logger = &fakeHistory{}, slog.New(slog.DiscardHandler)
	server := httptest.NewUnstartedServer(api.New(cfg))
	server.Config.ReadTimeout, server.Config.WriteTimeout = 200*time.Millisecond, 200*time.Millisecond
	server.Start()
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+path, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	lines := make(chan string, 100)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			if data, ok := strings.CutPrefix(scanner.Text(), "data: "); ok {
				lines <- data
			}
		}
	}()
	return resp.StatusCode, lines
}

func TestStreamSendsOnlyWhatMayBeRead(t *testing.T) {
	floor1 := mustParseID(t, "urn:ngsi-ld:Floor:1")
	everywhere, onFloor1 := []core.Grant{{Role: core.RoleViewer}}, []core.Grant{{Role: core.RoleViewer, Under: floor1}}
	tests := []struct {
		name   string
		open   bool
		grants []core.Grant
		path   string
		want   []string
	}{
		{name: "open", open: true, path: "/api/stream", want: []string{"Room:1", "Room:2"}},
		{name: "open, one floor", open: true, path: "/api/stream?under=urn:ngsi-ld:Floor:2", want: []string{"Room:2"}},
		{name: "whole twin", grants: everywhere, path: "/api/stream", want: []string{"Room:1", "Room:2"}},
		{name: "one floor granted", grants: onFloor1, path: "/api/stream", want: []string{"Room:1"}},
		{name: "no grant", path: "/api/stream"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events := make(oneStream, 2)
			cfg := api.Config{Entities: queryTwin(t), Events: events}
			if !tt.open {
				cfg.GrantsOf = func(*http.Request) ([]core.Grant, bool) { return tt.grants, true }
			}
			status, lines := listen(t, cfg, tt.path)
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200", status)
			}
			events <- bus.Event{Changes: []core.Change{reading(t, "urn:ngsi-ld:Room:1"), reading(t, "urn:ngsi-ld:Room:2")}}
			close(events)
			var got []string
			for line := range lines {
				got = append(got, line)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("events = %v, want those of %v", got, tt.want)
			}
			for i, id := range tt.want {
				want := `{"co2":{"type":"Property","value":900,"unitCode":"ppm","observedAt":"2026-01-01T10:00:00Z"},"id":"urn:ngsi-ld:` + id + `","type":"Room"}`
				if got[i] != want {
					t.Errorf("event %d = %s, want %s", i, got[i], want)
				}
			}
		})
	}
}

func TestStreamRefuses(t *testing.T) {
	onFloor1 := func(*http.Request) ([]core.Grant, bool) {
		return []core.Grant{{Role: core.RoleViewer, Under: mustParseID(t, "urn:ngsi-ld:Floor:1")}}, true
	}
	nobody := func(*http.Request) ([]core.Grant, bool) { return nil, false }
	tests := []struct {
		name     string
		grantsOf api.GrantsFunc
		path     string
		want     int
	}{
		{"nobody", nobody, "/api/stream", http.StatusUnauthorized},
		{"outside the grant", onFloor1, "/api/stream?under=urn:ngsi-ld:Floor:2", http.StatusNotFound},
		{"above the grant", onFloor1, "/api/stream?under=urn:ngsi-ld:Building:K", http.StatusNotFound},
		{"missing", onFloor1, "/api/stream?under=urn:ngsi-ld:Floor:9", http.StatusNotFound},
		{"missing while open", nil, "/api/stream?under=urn:ngsi-ld:Floor:9", http.StatusNotFound},
		{"invalid", onFloor1, "/api/stream?under=floor", http.StatusBadRequest},
		{"empty", onFloor1, "/api/stream?under=", http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if status, _ := listen(t, api.Config{Entities: queryTwin(t), Events: make(oneStream), GrantsOf: tt.grantsOf}, tt.path); status != tt.want {
				t.Errorf("status = %d, want %d", status, tt.want)
			}
		})
	}
}

func TestStreamRefusesWhatWouldNeverEnd(t *testing.T) {
	handler := api.New(api.Config{Entities: queryTwin(t), Events: make(oneStream), History: &fakeHistory{}, Logger: slog.New(slog.DiscardHandler)})
	for name, request := range map[string]*http.Request{
		"HEAD":          httptest.NewRequestWithContext(t.Context(), http.MethodHead, "/api/stream", http.NoBody),
		"body":          httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/stream", strings.NewReader("late")),
		"typo":          httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/stream?udner=urn:ngsi-ld:Floor:1", http.NoBody),
		"two subtrees":  httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/stream?under=urn:ngsi-ld:Floor:1&under=urn:ngsi-ld:Floor:2", http.NoBody),
		"raw semicolon": httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/stream?under=urn:ngsi-ld:Floor:1;x", http.NoBody),
	} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusBadRequest && recorder.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s = %d, want 400 or 405", name, recorder.Code)
		}
	}
}

func TestStreamEndsRatherThanLoseAChange(t *testing.T) {
	events := make(oneStream, 1)
	entities := &brokenParent{fakeStore: *queryTwin(t), broken: mustParseID(t, "urn:ngsi-ld:Room:1")}
	onFloor1 := func(*http.Request) ([]core.Grant, bool) {
		return []core.Grant{{Role: core.RoleViewer, Under: mustParseID(t, "urn:ngsi-ld:Floor:1")}}, true
	}
	_, lines := listen(t, api.Config{Entities: entities, Events: events, GrantsOf: onFloor1}, "/api/stream")
	events <- bus.Event{Changes: []core.Change{reading(t, "urn:ngsi-ld:Room:1")}}
	if line, open := <-lines; open {
		t.Errorf("got %q, want the end of the stream", line)
	}
}

func TestStreamsAreLimited(t *testing.T) {
	stop := make(chan struct{})
	handler := api.New(api.Config{Entities: queryTwin(t), Events: make(oneStream), Stop: stop, History: &fakeHistory{}, Logger: slog.New(slog.DiscardHandler)})
	open := func() int {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(deadlineRecorder{recorder}, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/stream", http.NoBody))
		return recorder.Code
	}
	codes := make(chan int, 101)
	for range 101 {
		go func() { codes <- open() }()
	}
	if code := <-codes; code != http.StatusServiceUnavailable {
		t.Errorf("first answer = %d, want 503 for the one stream too many", code)
	}
	close(stop)
	for range 100 {
		if code := <-codes; code != http.StatusOK {
			t.Errorf("stream = %d, want 200", code)
		}
	}
}

func TestStreamOutlivesTheServerTimeouts(t *testing.T) {
	events, stop := make(oneStream), make(chan struct{})
	_, lines := listen(t, api.Config{Entities: queryTwin(t), Events: events, Stop: stop}, "/api/stream")
	select {
	case line, open := <-lines:
		t.Fatalf("got %q, open %v, want silence past the timeouts", line, open)
	case <-time.After(time.Second):
	}
	events <- bus.Event{Changes: []core.Change{reading(t, "urn:ngsi-ld:Room:1")}}
	if line := <-lines; !strings.Contains(line, "Room:1") {
		t.Errorf("event = %q, want the reading", line)
	}
	close(stop)
	if line, open := <-lines; open {
		t.Errorf("got %q after the stop, want the end", line)
	}
}

// deadlineRecorder accepts the deadlines that httptest.ResponseRecorder does not know.
type deadlineRecorder struct {
	*httptest.ResponseRecorder
}

func (deadlineRecorder) SetReadDeadline(time.Time) error  { return nil }
func (deadlineRecorder) SetWriteDeadline(time.Time) error { return nil }

func TestStreamEndsAfterLogout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var loggedOut atomic.Bool
		handler := api.New(api.Config{
			Entities: queryTwin(t), History: &fakeHistory{}, Events: make(oneStream), Logger: slog.New(slog.DiscardHandler),
			GrantsOf: func(*http.Request) ([]core.Grant, bool) {
				return []core.Grant{{Role: core.RoleViewer}}, !loggedOut.Load()
			},
		})
		start, ended := time.Now(), make(chan time.Duration, 1)
		go func() {
			handler.ServeHTTP(deadlineRecorder{httptest.NewRecorder()}, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/stream", http.NoBody))
			ended <- time.Since(start)
		}()
		time.Sleep(time.Minute + time.Second)
		synctest.Wait()
		if len(ended) > 0 {
			t.Fatal("the stream ended before the logout")
		}
		loggedOut.Store(true)
		if lasted := <-ended; lasted > time.Minute+16*time.Second {
			t.Errorf("the stream ended %s after the start, want within 15 s of the logout", lasted)
		}
	})
}
