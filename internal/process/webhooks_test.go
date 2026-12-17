package process_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/CePseudoBE/gemel/bus"
	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/process"
	"github.com/CePseudoBE/gemel/store"
)

// subscriptions is a SubscriptionStore and a bus that hands each subscriber its own stream, in the order they subscribe.
type subscriptions struct {
	mu      sync.Mutex
	stored  []core.Subscription
	streams []chan bus.Event
	broken  error
}

func (f *subscriptions) ListSubscriptions(context.Context) ([]core.Subscription, error) {
	return f.stored, f.broken
}

func (f *subscriptions) CreateSubscription(_ context.Context, s core.Subscription) error {
	if f.broken != nil {
		return f.broken
	}
	f.stored = append(f.stored, s)
	return nil
}

func (f *subscriptions) DeleteSubscription(_ context.Context, id core.EntityID) error {
	if len(f.stored) == 0 || f.stored[0].ID != id {
		return store.ErrNotFound
	}
	f.stored = f.stored[1:]
	return f.broken
}

func (f *subscriptions) Publish(_ context.Context, event bus.Event) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, stream := range f.streams {
		if stream != nil {
			stream <- event
		}
	}
	return nil
}

func (f *subscriptions) Subscribe(ctx context.Context) (<-chan bus.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	stream, i := make(chan bus.Event, 10), len(f.streams)
	f.streams = append(f.streams, stream)
	context.AfterFunc(ctx, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.streams[i] = nil
		close(stream)
	})
	return stream, nil
}

func render(e core.Entity) map[string]any {
	body := map[string]any{"id": e.ID}
	for name, p := range e.Properties {
		body[name], _ = p.Value.Number()
	}
	return body
}

func mustID(t *testing.T, s string) core.EntityID {
	t.Helper()
	id, err := core.ParseEntityID(s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func subscription(t *testing.T, name, endpoint string) core.Subscription {
	t.Helper()
	return core.Subscription{
		ID: mustID(t, "urn:ngsi-ld:Subscription:"+name), Entities: []core.EntitySelector{{Type: "Room"}},
		Attributes: []string{"co2"}, Endpoint: endpoint,
	}
}

func startWebhooks(t *testing.T, f *subscriptions) *process.Webhooks {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	w, err := process.StartWebhooks(ctx, process.WebhookConfig{
		Store: f, Events: f, Render: render, Now: func() time.Time { return now }, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		w.Wait(ctx)
	})
	return w
}

// receiver answers with the next of statuses, then 200, and passes on what it received.
func receiver(t *testing.T, statuses ...int) (string, <-chan map[string]any) {
	t.Helper()
	received, answers := make(chan map[string]any, 10), make(chan int, len(statuses))
	for _, status := range statuses {
		answers <- status
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s with %q: %v", r.Method, r.Header.Get("Content-Type"), err)
		}
		select {
		case status := <-answers:
			w.Header().Set("Location", "/elsewhere")
			w.WriteHeader(status)
		default:
		}
		received <- body
	}))
	t.Cleanup(server.Close)
	return server.URL, received
}

func publish(t *testing.T, f *subscriptions, event bus.Event) {
	t.Helper()
	if err := f.Publish(t.Context(), event); err != nil {
		t.Fatal(err)
	}
}

func roomChange(t *testing.T, room, name string, value float64, at time.Time) core.Change {
	t.Helper()
	return core.Change{EntityID: mustID(t, room), Name: name, Property: core.Property{Value: core.NumberValue(value), ObservedAt: at}}
}

func nextCall(t *testing.T, received <-chan map[string]any) map[string]any {
	t.Helper()
	select {
	case body := <-received:
		return body
	case <-time.After(10 * time.Second):
		t.Fatal("no call before the deadline")
	}
	return nil
}

func TestWebhookGetsMatchingChanges(t *testing.T) {
	url, received := receiver(t)
	f := &subscriptions{stored: []core.Subscription{subscription(t, "stored", url)}}
	startWebhooks(t, f)
	const room1, room2 = "urn:ngsi-ld:Room:1", "urn:ngsi-ld:Room:2"
	publish(t, f, bus.Event{Changes: []core.Change{roomChange(t, room1, "temperature", 20, now)}})
	publish(t, f, bus.Event{Derived: true, Changes: []core.Change{
		roomChange(t, room1, "co2", 900, now),
		roomChange(t, room1, "co2", 800, now.Add(-time.Minute)),
		roomChange(t, "urn:ngsi-ld:Floor:1", "co2", 1, now),
		roomChange(t, room2, "co2", 500, now),
	}})
	body := nextCall(t, received)
	if id, _ := body["id"].(string); !strings.HasPrefix(id, "urn:ngsi-ld:Notification:") {
		t.Errorf("id = %v", body["id"])
	}
	delete(body, "id")
	want := map[string]any{
		"type": "Notification", "subscriptionId": "urn:ngsi-ld:Subscription:stored", "notifiedAt": now.Format(time.RFC3339),
		"data": []any{map[string]any{"id": room1, "co2": 900.0}, map[string]any{"id": room2, "co2": 500.0}},
	}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("notification = %v, want %v", body, want)
	}
}

func TestWebhookTriesAgainOnlyWhenItCouldHelp(t *testing.T) {
	for _, tt := range []struct {
		status int
		again  bool
	}{{http.StatusServiceUnavailable, true}, {http.StatusTooManyRequests, true}, {http.StatusGone, false}, {http.StatusTemporaryRedirect, false}} {
		t.Run(strconv.Itoa(tt.status), func(t *testing.T) {
			url, received := receiver(t, tt.status)
			f := &subscriptions{stored: []core.Subscription{subscription(t, "1", url)}}
			startWebhooks(t, f)
			for _, value := range []float64{1, 2} {
				publish(t, f, bus.Event{Changes: []core.Change{roomChange(t, "urn:ngsi-ld:Room:1", "co2", value, now)}})
			}
			first, second := nextCall(t, received), nextCall(t, received)
			if again := first["id"] == second["id"]; again != tt.again {
				t.Errorf("tried again = %v, want %v", again, tt.again)
			}
		})
	}
}

func TestWebhookGivesUpWithoutLoggingTheEndpoint(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &subscriptions{stored: []core.Subscription{subscription(t, "1", "http://127.0.0.1:1/s3cret?key=s3cret")}}
		var logs strings.Builder
		ctx, cancel := context.WithCancel(t.Context())
		w, err := process.StartWebhooks(ctx, process.WebhookConfig{
			Store: f, Events: f, Render: render, Now: func() time.Time { return now }, Logger: slog.New(slog.NewTextHandler(&logs, nil)),
		})
		if err != nil {
			t.Fatal(err)
		}
		publish(t, f, bus.Event{Changes: []core.Change{roomChange(t, "urn:ngsi-ld:Room:1", "co2", 1, now)}})
		time.Sleep(time.Minute)
		synctest.Wait()
		cancel()
		w.Wait(ctx)
		if strings.Count(logs.String(), "notification not delivered") != 1 || strings.Contains(logs.String(), "s3cret") {
			t.Errorf("logs = %s, want one failure without the endpoint", logs.String())
		}
	})
}

func TestWebhooksComeAndGo(t *testing.T) {
	url, received := receiver(t)
	f := &subscriptions{}
	w := startWebhooks(t, f)
	s := subscription(t, "new", url)
	if err := w.Create(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	publish(t, f, bus.Event{Changes: []core.Change{roomChange(t, "urn:ngsi-ld:Room:1", "co2", 1, now)}})
	nextCall(t, received)
	if err := w.Delete(t.Context(), s.ID); err != nil {
		t.Fatal(err)
	}
	if err := w.Delete(t.Context(), s.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("second Delete() = %v, want ErrNotFound", err)
	}
	f.broken = errors.New("disk on fire")
	if err := w.Create(t.Context(), s); !errors.Is(err, f.broken) {
		t.Errorf("Create() on a broken store = %v, want its error", err)
	}
	f.broken = nil
	for i := range core.MaxSubscriptions {
		if err := w.Create(t.Context(), subscription(t, strconv.Itoa(i), url)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Create(t.Context(), subscription(t, "last", url)); !errors.Is(err, core.ErrTooManySubscriptions) {
		t.Errorf("Create() past the limit = %v, want ErrTooManySubscriptions", err)
	}
}

func TestWebhooksLogWhereDataGoes(t *testing.T) {
	f := &subscriptions{}
	var logs strings.Builder
	w, stop := startFakeWebhooks(t, f, &logs, func(*http.Request) (*http.Response, error) { return accepted(), nil })
	if err := w.Create(t.Context(), subscription(t, "new", "https://new.example/s3cret?key=s3cret")); err != nil {
		t.Fatal(err)
	}
	if err := w.Delete(t.Context(), f.stored[0].ID); err != nil {
		t.Fatal(err)
	}
	stop()

	got := logs.String()
	for _, want := range []string{"webhook created", "host=new.example", "webhook deleted"} {
		if !strings.Contains(got, want) {
			t.Errorf("logs = %s, want %q", got, want)
		}
	}
	if strings.Contains(got, "s3cret") {
		t.Errorf("logs = %s, want no path or query of an endpoint", got)
	}
}

func TestDeleteTwiceStopsTheCallsOfAHalfFailedDelete(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := subscription(t, "1", "http://endpoint.test")
		f := &subscriptions{stored: []core.Subscription{s}}
		calls := 0
		w, stop := startFakeWebhooks(t, f, io.Discard, func(*http.Request) (*http.Response, error) {
			calls++
			return accepted(), nil
		})
		f.broken = errors.New("connection lost after the commit")
		if err := w.Delete(t.Context(), s.ID); !errors.Is(err, f.broken) {
			t.Errorf("Delete() = %v, want the store's error", err)
		}
		if err := w.Delete(t.Context(), s.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("second Delete() = %v, want ErrNotFound", err)
		}
		synctest.Wait()
		publish(t, f, bus.Event{Changes: []core.Change{roomChange(t, "urn:ngsi-ld:Room:1", "co2", 1, now)}})
		synctest.Wait()
		if calls != 0 {
			t.Errorf("%d calls after the second Delete, want none", calls)
		}
		stop()
	})
}

func TestWebhookErrorsDoNotQuoteTheServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &subscriptions{stored: []core.Subscription{subscription(t, "1", "http://echo.test/s3cret")}}
		var logs strings.Builder
		_, stop := startFakeWebhooks(t, f, &logs, func(*http.Request) (*http.Response, error) {
			return nil, errors.New(`malformed HTTP status code "/s3cret"`)
		})
		publish(t, f, bus.Event{Changes: []core.Change{roomChange(t, "urn:ngsi-ld:Room:1", "co2", 1, now)}})
		time.Sleep(time.Minute)
		synctest.Wait()
		if !strings.Contains(logs.String(), "not delivered") || strings.Contains(logs.String(), "s3cret") {
			t.Errorf("logs = %s, want a failure without the path", logs.String())
		}
		stop()
	})
}

func TestDeleteEndsTheCallInProgress(t *testing.T) {
	started, ended := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		// The server notices that the caller left only once the body is read.
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
		close(ended)
	}))
	defer server.Close()
	s := subscription(t, "1", server.URL)
	f := &subscriptions{stored: []core.Subscription{s}}
	w := startWebhooks(t, f)
	publish(t, f, bus.Event{Changes: []core.Change{roomChange(t, "urn:ngsi-ld:Room:1", "co2", 1, now)}})
	<-started
	if err := w.Delete(t.Context(), s.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("the call goes on after Delete")
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func startFakeWebhooks(t *testing.T, f *subscriptions, logs io.Writer, call transport) (w *process.Webhooks, stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	w, err := process.StartWebhooks(ctx, process.WebhookConfig{
		Store: f, Events: f, Render: render, Now: func() time.Time { return now }, Logger: slog.New(slog.NewTextHandler(logs, nil)), Transport: call,
	})
	if err != nil {
		t.Fatal(err)
	}
	return w, func() {
		cancel()
		w.Wait(ctx)
	}
}

func accepted() *http.Response {
	return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}
}

func TestWebhookGivesUpOnASilentEndpoint(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &subscriptions{stored: []core.Subscription{subscription(t, "1", "http://silent.test")}}
		var logs strings.Builder
		_, stop := startFakeWebhooks(t, f, &logs, func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		})
		publish(t, f, bus.Event{Changes: []core.Change{roomChange(t, "urn:ngsi-ld:Room:1", "co2", 1, now)}})
		time.Sleep(time.Minute)
		synctest.Wait()
		if !strings.Contains(logs.String(), "notification not delivered") {
			t.Errorf("logs = %q, want a failure within a minute", logs.String())
		}
		stop()
	})
}

func TestSlowWebhookKeepsTheNewestChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &subscriptions{stored: []core.Subscription{subscription(t, "1", "http://slow.test")}}
		var logs strings.Builder
		answer := make(chan struct{})
		var bodies []string
		_, stop := startFakeWebhooks(t, f, &logs, func(r *http.Request) (*http.Response, error) {
			body, err := io.ReadAll(r.Body)
			bodies = append(bodies, string(body))
			<-answer
			return accepted(), err
		})
		send := func(name string, value float64) {
			publish(t, f, bus.Event{Changes: []core.Change{roomChange(t, "urn:ngsi-ld:Room:1", name, value, now)}})
			synctest.Wait()
		}
		send("co2", 0)
		for range 1100 {
			send("temperature", 20)
		}
		for i := range 1000 {
			send("co2", float64(1+i))
		}
		if logs.Len() > 0 {
			t.Errorf("logs = %q, want nothing dropped yet", logs.String())
		}
		send("co2", 1001)
		if strings.Count(logs.String(), "too slow") != 1 {
			t.Errorf("logs = %q, want one dropped notification", logs.String())
		}
		close(answer)
		synctest.Wait()
		if len(bodies) != 1001 || !strings.Contains(bodies[1], `"co2":2,`) || !strings.Contains(bodies[1000], `"co2":1001,`) {
			t.Errorf("%d calls, the second %s and the last %s; want 1001 without the value 1", len(bodies), bodies[1], bodies[len(bodies)-1])
		}
		stop()
	})
}

func TestWaitReturnsAfterTheLastCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &subscriptions{stored: []core.Subscription{subscription(t, "1", "http://slow.test")}}
		answer, stopped := make(chan struct{}), make(chan struct{})
		_, stop := startFakeWebhooks(t, f, io.Discard, func(*http.Request) (*http.Response, error) {
			<-answer
			return accepted(), nil
		})
		publish(t, f, bus.Event{Changes: []core.Change{roomChange(t, "urn:ngsi-ld:Room:1", "co2", 1, now)}})
		synctest.Wait()
		go func() {
			stop()
			close(stopped)
		}()
		synctest.Wait()
		select {
		case <-stopped:
			t.Error("Wait() returned during a call")
		default:
		}
		close(answer)
		<-stopped
	})
}
