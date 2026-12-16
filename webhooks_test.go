package gemel_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func postJSON(t *testing.T, url, token, body string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func TestServeCallsWebhooksAfterARestart(t *testing.T) {
	notifications := make(chan []byte, 10)
	receiver := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		notifications <- body
	}))
	defer receiver.Close()

	cfg := authConfig(t)
	g := newGemel(t, cfg)
	addr, cancel, done := serveInBackground(t, g)
	subscription := `{"type": "Subscription", "watchedAttributes": ["outside"], "notification": {"endpoint": {"uri": "` + receiver.URL + `"}}}`
	if code := postJSON(t, "http://"+addr+"/ngsi-ld/v1/subscriptions", adminKey, subscription); code != http.StatusCreated {
		t.Fatalf("POST subscription = %d, want 201", code)
	}
	cancel()
	requireServeReturnsNil(t, done)
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}

	g = newGemel(t, cfg)
	addr, cancel, done = serveInBackground(t, g)
	if code := postJSON(t, "http://"+addr+"/ingest/weather", "pushpushpushpushpush", `{"current": {"t": 4.5, "at": 1767258000}}`); code != http.StatusAccepted {
		t.Fatalf("POST reading = %d, want 202", code)
	}
	var notification struct {
		Data []struct {
			ID      string `json:"id"`
			Outside struct {
				Type  string  `json:"type"`
				Value float64 `json:"value"`
			} `json:"outside"`
		} `json:"data"`
	}
	select {
	case body := <-notifications:
		if err := json.Unmarshal(body, &notification); err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no notification before the deadline")
	}
	if len(notification.Data) != 1 || notification.Data[0].ID != testEntityURN || notification.Data[0].Outside.Type != "Property" ||
		notification.Data[0].Outside.Value != 4.5 {
		t.Errorf("notification = %+v", notification)
	}
	cancel()
	requireServeReturnsNil(t, done)
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}

	var logs safeBuffer
	cfg.Auth = nil
	cfg.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	addr, cancel, done = serveInBackground(t, newGemel(t, cfg))
	if code := postJSON(t, "http://"+addr+"/ingest/weather", "pushpushpushpushpush", `{"current": {"t": 5.5, "at": 1767258001}}`); code != http.StatusAccepted {
		t.Fatalf("POST reading = %d, want 202", code)
	}
	cancel()
	requireServeReturnsNil(t, done)
	if len(notifications) != 0 || !strings.Contains(logs.String(), "subscriptions are not called") {
		t.Errorf("without auth: %d notifications, logs = %s", len(notifications), logs.String())
	}
}
