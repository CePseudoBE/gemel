package e2e_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"

	"github.com/CePseudoBE/gemel"
	"github.com/CePseudoBE/gemel/core"
)

const (
	entityURN = "urn:ngsi-ld:Room:k205"
	topic     = "sensors/k205/temperature"
	// The M0 gate: a published reading is served within this delay.
	readingDeadline = 2 * time.Second
	setupDeadline   = 10 * time.Second
)

type temperatureReading struct {
	Temperature struct {
		Value    float64 `json:"value"`
		UnitCode string  `json:"unitCode"`
	} `json:"temperature"`
}

func startBroker(t *testing.T) (*mqtt.Server, string) {
	t.Helper()
	srv := mqtt.New(&mqtt.Options{
		InlineClient: true,
		Logger:       slog.New(slog.DiscardHandler),
	})
	if err := srv.AddHook(new(auth.AllowHook), nil); err != nil {
		t.Fatal(err)
	}
	listener := listeners.NewTCP(listeners.Config{ID: "tcp", Address: "127.0.0.1:0"})
	if err := srv.AddListener(listener); err != nil {
		t.Fatal(err)
	}
	if err := srv.Serve(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv, "tcp://" + listener.Address()
}

func startGemel(t *testing.T, brokerURL string) (string, context.CancelFunc, <-chan error) {
	t.Helper()
	id, err := core.ParseEntityID(entityURN)
	if err != nil {
		t.Fatal(err)
	}
	return serve(t, gemel.Config{
		SQLitePath: filepath.Join(t.TempDir(), "gemel.db"),
		BrokerURL:  brokerURL,
		Entities:   []core.EntityID{id},
		Mappings:   []gemel.Mapping{{Topic: topic, EntityID: id, Property: "temperature", Unit: "CEL"}},
		Logger:     slog.New(slog.DiscardHandler),
	})
}

// serve starts Gemel on a free port and stops it during cleanup, before its store closes.
func serve(t *testing.T, cfg gemel.Config) (string, context.CancelFunc, <-chan error) {
	t.Helper()
	g, err := gemel.New(t.Context(), cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = g.Close() })

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	stopped := make(chan struct{})
	go func() {
		done <- g.Serve(ctx, l)
		close(stopped)
	}()
	// Registered after g.Close, so it runs first and Serve has stopped before the store closes.
	t.Cleanup(func() {
		cancel()
		select {
		case <-stopped:
		case <-time.After(setupDeadline):
			t.Error("Serve did not return during cleanup")
		}
	})
	return "http://" + l.Addr().String(), cancel, done
}

// waitFor fails the test unless check returns true before the deadline; check describes what it last saw.
func waitFor(t *testing.T, deadline time.Duration, what string, check func() (bool, string)) {
	t.Helper()
	timeout := time.After(deadline)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		ok, last := check()
		if ok {
			return
		}
		select {
		case <-timeout:
			t.Fatalf("no %s within %s; last seen: %s", what, deadline, last)
		case <-ticker.C:
		}
	}
}

func get(t *testing.T, url string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	return (&http.Client{Timeout: time.Second}).Do(req)
}

func readTemperature(t *testing.T, url string) (temperatureReading, string) {
	t.Helper()
	resp, err := get(t, url)
	if err != nil {
		return temperatureReading{}, err.Error()
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return temperatureReading{}, err.Error()
	}
	last := resp.Status + " " + string(body)
	var reading temperatureReading
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &reading) != nil {
		return temperatureReading{}, last
	}
	return reading, last
}

func TestM0Gate(t *testing.T) {
	broker, brokerURL := startBroker(t)
	baseURL, cancel, done := startGemel(t, brokerURL)

	waitFor(t, setupDeadline, "subscriber on "+topic, func() (bool, string) {
		n := len(broker.Topics.Subscribers(topic).Subscriptions)
		return n > 0, "no subscriber"
	})
	published := time.Now()
	if err := broker.Publish(topic, []byte(`{"value": 21.5}`), false, 1); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	entityURL := baseURL + "/ngsi-ld/v1/entities/" + entityURN
	waitFor(t, readingDeadline, "temperature 21.5 CEL from GET "+entityURL, func() (bool, string) {
		reading, last := readTemperature(t, entityURL)
		return reading.Temperature.Value == 21.5 && reading.Temperature.UnitCode == "CEL", last
	})
	// waitFor can still succeed on a request that started before its deadline and ended after it.
	if elapsed := time.Since(published); elapsed > readingDeadline {
		t.Fatalf("reading served %s after publish, want at most %s", elapsed, readingDeadline)
	}

	resp, err := get(t, baseURL+"/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET / status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	if got := resp.Header.Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
		t.Errorf("GET / Content-Type = %q, want text/html", got)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve returned %v, want nil", err)
		}
	case <-time.After(setupDeadline):
		t.Fatal("Serve did not return after cancel")
	}
}
