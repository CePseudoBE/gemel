package gemel_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"

	"github.com/CePseudoBE/gemel"
	"github.com/CePseudoBE/gemel/core"
)

const (
	testDeadline  = 10 * time.Second
	testEntityURN = "urn:ngsi-ld:Room:k205"
	testTopic     = "sensors/k205/temperature"
)

func mustEntityID(t *testing.T, urn string) core.EntityID {
	t.Helper()
	id, err := core.ParseEntityID(urn)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func validConfig(t *testing.T, brokerURL string) gemel.Config {
	t.Helper()
	testEntity := mustEntityID(t, testEntityURN)
	return gemel.Config{
		SQLitePath: filepath.Join(t.TempDir(), "gemel.db"),
		BrokerURL:  brokerURL,
		Entities:   []core.EntityID{testEntity},
		Mappings: []gemel.Mapping{
			{Topic: testTopic, EntityID: testEntity, Property: "temperature", Unit: "CEL"},
		},
		Logger: slog.New(slog.DiscardHandler),
	}
}

func startBroker(t *testing.T) (*mqtt.Server, string) {
	t.Helper()
	srv := mqtt.New(&mqtt.Options{
		InlineClient: true,
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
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

func poll(t *testing.T, what string, cond func() bool) {
	t.Helper()
	timeout := time.After(testDeadline)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for !cond() {
		select {
		case <-timeout:
			t.Fatalf("timed out after %s waiting for %s", testDeadline, what)
		case <-ticker.C:
		}
	}
}

func newGemel(t *testing.T, cfg gemel.Config) *gemel.Gemel {
	t.Helper()
	g, err := gemel.New(t.Context(), cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = g.Close() })
	return g
}

func serveInBackground(t *testing.T, g *gemel.Gemel) (string, context.CancelFunc, <-chan error) {
	t.Helper()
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
	// Registered after newGemel, so it runs first and Serve has stopped before the store closes.
	t.Cleanup(func() {
		cancel()
		select {
		case <-stopped:
		case <-time.After(testDeadline):
			t.Error("Serve did not return during cleanup")
		}
	})
	return l.Addr().String(), cancel, done
}

func requireServeReturnsNil(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve returned %v, want nil", err)
		}
	case <-time.After(testDeadline):
		t.Fatal("Serve did not return after cancel")
	}
}

// temperatureValue returns 0 until the entity is served with a temperature property.
func temperatureValue(t *testing.T, url string) float64 {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0
	}
	var body struct {
		Temperature struct {
			Value float64 `json:"value"`
		} `json:"temperature"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	return body.Temperature.Value
}

func apiAnswers(t *testing.T, url string) bool {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Timeout: time.Second}).Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return true
}

func requireClosed(t *testing.T, addr string) {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err == nil {
		_ = conn.Close()
		t.Fatal("listener still accepts connections after Serve returned")
	}
}

func TestNewRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*testing.T, *gemel.Config)
	}{
		{"no store", func(_ *testing.T, c *gemel.Config) { c.SQLitePath = "" }},
		{"two stores", func(_ *testing.T, c *gemel.Config) { c.PostgresURL = "postgres://localhost/gemel" }},
		{"invalid Postgres URL", func(_ *testing.T, c *gemel.Config) {
			c.SQLitePath, c.PostgresURL = "", "postgres://localhost:port/gemel"
		}},
		{"empty BrokerURL", func(_ *testing.T, c *gemel.Config) { c.BrokerURL = "" }},
		{"unescaped broker password", func(_ *testing.T, c *gemel.Config) { c.BrokerURL = "tcp://plant:12#cd@localhost:1883" }},
		{"mapping entity not declared", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Mappings[0].EntityID = mustEntityID(t, "urn:ngsi-ld:Room:unknown")
		}},
		{"duplicate topic", func(_ *testing.T, c *gemel.Config) {
			c.Mappings = append(c.Mappings, gemel.Mapping{
				Topic: testTopic, EntityID: c.Entities[0], Property: "humidity",
			})
		}},
		{"empty topic", func(_ *testing.T, c *gemel.Config) { c.Mappings[0].Topic = "" }},
		{"empty property", func(_ *testing.T, c *gemel.Config) { c.Mappings[0].Property = "" }},
		{"reserved property", func(_ *testing.T, c *gemel.Config) { c.Mappings[0].Property = "type" }},
		{"unit with a control character", func(_ *testing.T, c *gemel.Config) { c.Mappings[0].Unit = "C\nEL" }},
		{"no mappings", func(_ *testing.T, c *gemel.Config) { c.Mappings = nil }},
		{"invalid model entity", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Model = []core.Entity{{ID: mustEntityID(t, "urn:ngsi-ld:Floor:k2"), Place: core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: 91}}}}
		}},
		{"model property in the future", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Now = func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }
			c.Model = []core.Entity{{
				ID:         mustEntityID(t, "urn:ngsi-ld:Floor:k2"),
				Properties: map[string]core.Property{"area": {Value: core.NumberValue(1), ObservedAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)}},
			}}
		}},
		{"mapping on a model relationship", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			floor := mustEntityID(t, "urn:ngsi-ld:Floor:k2")
			room := modelRoom(t, floor, 1)
			c.Model = []core.Entity{{ID: floor}, room}
			c.Mappings = append(c.Mappings, gemel.Mapping{Topic: "sensors/k206/x", EntityID: room.ID, Property: core.IsPartOf})
		}},
		{"mapping on a GPS location", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			site := core.Entity{ID: mustEntityID(t, "urn:ngsi-ld:Site:s"), Place: core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: 50, Lon: 4}}}
			c.Model = []core.Entity{site}
			c.Mappings = append(c.Mappings, gemel.Mapping{Topic: "sensors/site/x", EntityID: site.ID, Property: core.Location})
		}},
		{"no mappings, sources or collectors", func(_ *testing.T, c *gemel.Config) { c.Mappings, c.Sources = nil, nil }},
		{"source with no name", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].Name = ""
		}},
		{"source name with a slash", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].Name = "a/b"
		}},
		{"source name too long", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].Name = strings.Repeat("a", 65)
		}},
		{"duplicate source name", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			second := testSource(t, c)
			second.MQTT.Topic = "sensors/other"
			c.Sources = []gemel.Source{testSource(t, c), second}
		}},
		{"source with no input", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].MQTT = nil
		}},
		{"source with an empty topic", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].MQTT.Topic = ""
		}},
		{"source topic already mapped", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].MQTT.Topic = testTopic
		}},
		{"two sources on one topic", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			second := testSource(t, c)
			second.Name = "other"
			c.Sources = []gemel.Source{testSource(t, c), second}
		}},
		{"source with a wildcard topic", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].MQTT.Topic = "sensors/#"
		}},
		{"mapping with a wildcard topic", func(_ *testing.T, c *gemel.Config) { c.Mappings[0].Topic = "sensors/+/t" }},
		{"same reading twice in one source", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].Readings[1] = c.Sources[0].Readings[0]
		}},
		{"source reading with no value path", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].Readings[0].Value = ""
		}},
		{"source reading with a bad unit", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].Readings[0].Unit = "C\nEL"
		}},
		{"text reading with a unit", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].Readings[1].Unit = "CEL"
		}},
		{"source with two inputs", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].Pull = &gemel.PullSource{URL: "https://example.test/api", Interval: time.Minute}
		}},
		{"pull source with a file URL", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testPullSource(t, c, "file:///etc/passwd")}
		}},
		{"pull source polling every second", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testPullSource(t, c, "https://example.test/api")}
			c.Sources[0].Pull.Interval = time.Second
		}},
		{"pull source with a bad header", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testPullSource(t, c, "https://example.test/api")}
			c.Sources[0].Pull.Headers = map[string]string{"X-Key": "a\nb"}
		}},
		{"pull headers that differ only in case", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testPullSource(t, c, "https://example.test/api")}
			c.Sources[0].Pull.Headers = map[string]string{"x-api-key": "a", "X-Api-Key": "b"}
		}},
		{"push source with a short token", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testPushSource(t, c)}
			c.Sources[0].Push.Token = "short"
		}},
		{"collector with a bad name", func(_ *testing.T, c *gemel.Config) {
			c.Collectors = map[string]gemel.Collector{"a/b": collectorFunc(nil)}
		}},
		{"nil collector", func(_ *testing.T, c *gemel.Config) { c.Collectors = map[string]gemel.Collector{"meter": nil} }},
		{"collector named like a source", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Collectors = map[string]gemel.Collector{"weather": collectorFunc(nil)}
		}},
		{"source named like the mappings", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].Name = "mappings"
		}},
		{"collector named like the mappings", func(_ *testing.T, c *gemel.Config) {
			c.Collectors = map[string]gemel.Collector{"mappings": collectorFunc(nil)}
		}},
		{"status token too short", func(_ *testing.T, c *gemel.Config) { c.StatusToken = "short" }},
		{"push source without a token", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testPushSource(t, c)}
			c.Sources[0].Push.Token = ""
		}},
		{"push and mqtt in one source", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].Push = &gemel.PushSource{Token: "pushpushpushpush"}
		}},
		{"mqtt source without a broker", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Mappings = nil
			c.Sources = []gemel.Source{testSource(t, c)}
			c.BrokerURL = ""
		}},
		{"source with each and readings", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].Each = &gemel.Each{Type: "Device", EntityID: "device_id", Measurements: "measurements"}
		}},
		{"each with a bad measurements path", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].Readings = nil
			c.Sources[0].Each = &gemel.Each{Type: "Device", EntityID: "device_id", Measurements: "a..b"}
		}},
		{"each with a bad entity path", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].Readings = nil
			c.Sources[0].Each = &gemel.Each{Type: "Device", EntityID: ".", Measurements: "measurements"}
		}},
		{"each with a bad observedAt path", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].Readings = nil
			c.Sources[0].Each = &gemel.Each{Type: "Device", EntityID: "device_id", ObservedAt: "a..", Measurements: "measurements"}
		}},
		{"each without a type", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].Readings = nil
			c.Sources[0].Each = &gemel.Each{EntityID: "device_id", Measurements: "measurements"}
		}},
		{"source with no readings", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].Readings = nil
		}},
		{"source reading on an undeclared entity", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].Readings[0].EntityID = mustEntityID(t, "urn:ngsi-ld:Room:unknown")
		}},
		{"source reading with a bad path", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].Readings[0].Value = "a..b"
		}},
		{"source reading with a bad observedAt path", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].Readings[0].ObservedAt = "."
		}},
		{"source reading with an unknown type", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].Readings[0].Type = "float"
		}},
		{"source reading with a reserved property", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].Readings[0].Property = "type"
		}},
		{"source reading on a model relationship", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			floor := mustEntityID(t, "urn:ngsi-ld:Floor:k2")
			room := modelRoom(t, floor, 1)
			c.Model = []core.Entity{{ID: floor}, room}
			c.Sources = []gemel.Source{testSource(t, c)}
			c.Sources[0].Readings[0].EntityID = room.ID
			c.Sources[0].Readings[0].Property = core.IsPartOf
		}},
		{"model parent missing", func(t *testing.T, c *gemel.Config) {
			t.Helper()
			c.Model = []core.Entity{modelRoom(t, mustEntityID(t, "urn:ngsi-ld:Floor:missing"), 1)}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig(t, "tcp://127.0.0.1:1883")
			tt.mutate(t, &cfg)
			g, err := gemel.New(t.Context(), cfg)
			if err == nil {
				_ = g.Close()
			}
			if !errors.Is(err, gemel.ErrInvalidConfig) {
				t.Fatalf("New error = %v, want ErrInvalidConfig", err)
			}
		})
	}
}

func testSource(t *testing.T, c *gemel.Config) gemel.Source {
	t.Helper()
	return gemel.Source{
		Name: "weather",
		MQTT: &gemel.MQTTSource{Topic: "sensors/weather"},
		Readings: []gemel.Reading{
			{EntityID: c.Entities[0], Property: "outside", Unit: "CEL", Value: "current.t", ObservedAt: "current.at"},
			{EntityID: c.Entities[0], Property: "sky", Type: "text", Value: "current.sky"},
		},
	}
}

func TestNewDoesNotEchoThePostgresPassword(t *testing.T) {
	for name, url := range map[string]string{
		"invalid URL":        "postgres://gemel:s3cret@localhost:port/gemel",
		"unreachable server": "postgres://gemel:s3cret@127.0.0.1:1/gemel",
		"unescaped @":        "postgres://gemel:pa@s3cret@127.0.0.1:1/gemel",
		"quoted URL":         `"postgres://gemel:s3cret@127.0.0.1:1/gemel?sslmode=disable"`,
	} {
		t.Run(name, func(t *testing.T) {
			cfg := validConfig(t, "tcp://127.0.0.1:1883")
			cfg.SQLitePath, cfg.PostgresURL = "", url
			_, err := gemel.New(t.Context(), cfg)
			if err == nil || strings.Contains(err.Error(), "s3cret") {
				t.Errorf("New() error = %v, want an error without the password", err)
			}
		})
	}
}

func TestNewDoesNotEchoPullSecrets(t *testing.T) {
	tests := []struct {
		name string
		pull gemel.PullSource
	}{
		{name: "secret in a URL with a bad scheme", pull: gemel.PullSource{URL: "ftp://example.test/?key=s3cret", Interval: time.Minute}},
		{name: "secret in a URL with a control character", pull: gemel.PullSource{URL: "https://example.test/?key=s3cret\x7f", Interval: time.Minute}},
		{name: "secret in a header with a newline", pull: gemel.PullSource{
			URL: "https://example.test/api", Interval: time.Minute, Headers: map[string]string{"X-Api-Key": "s3cret\n"},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig(t, "tcp://127.0.0.1:1883")
			source := testPullSource(t, &cfg, "")
			source.Pull = &tt.pull
			cfg.Sources = []gemel.Source{source}
			_, err := gemel.New(t.Context(), cfg)
			if !errors.Is(err, gemel.ErrInvalidConfig) {
				t.Fatalf("New() error = %v, want ErrInvalidConfig", err)
			}
			if strings.Contains(err.Error(), "s3cret") {
				t.Errorf("error %q holds the secret", err)
			}
		})
	}
}

type collectorFunc func(ctx context.Context, emit func(context.Context, []core.Change) error) error

func (f collectorFunc) Collect(ctx context.Context, emit func(context.Context, []core.Change) error) error {
	return f(ctx, emit)
}

func TestServeRunsCollectors(t *testing.T) {
	cfg := validConfig(t, "")
	cfg.Mappings = nil
	cfg.Now = func() time.Time { return time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC) }
	room := cfg.Entities[0]
	cfg.Collectors = map[string]gemel.Collector{"meter": collectorFunc(func(ctx context.Context, emit func(context.Context, []core.Change) error) error {
		change := core.Change{EntityID: room, Name: "power", Property: core.Property{Value: core.NumberValue(4.5), Unit: "KWT", ObservedAt: time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)}}
		if err := emit(ctx, []core.Change{change}); err != nil {
			return err
		}
		<-ctx.Done()
		return nil
	})}
	g := newGemel(t, cfg)
	addr, cancel, done := serveInBackground(t, g)

	url := "http://" + addr + "/ngsi-ld/v1/entities/" + testEntityURN
	poll(t, "power 4.5 through the API", func() bool { return strings.Contains(getBody(t, url), `"value":4.5`) })

	cancel()
	requireServeReturnsNil(t, done)
}

func TestServeReportsSourceStatus(t *testing.T) {
	srv, brokerURL := startBroker(t)
	cfg := validConfig(t, brokerURL)
	cfg.Sources = []gemel.Source{testPushSource(t, &cfg)}
	cfg.StatusToken = testStatusToken
	g := newGemel(t, cfg)
	addr, cancel, done := serveInBackground(t, g)

	poll(t, "a subscriber on "+testTopic, func() bool { return len(srv.Topics.Subscribers(testTopic).Subscriptions) > 0 })
	if err := srv.Publish(testTopic, []byte(`{"value": 21.5}`), false, 1); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	type report struct {
		Name   string `json:"name"`
		Kind   string `json:"kind"`
		Stored int    `json:"stored"`
	}
	var body string
	var reports []report
	poll(t, "the mappings status to count the reading", func() bool {
		var code int
		code, body = getStatus(t, "http://"+addr+"/api/sources", testStatusToken)
		reports = nil
		if code != http.StatusOK {
			return false
		}
		return json.Unmarshal([]byte(body), &reports) == nil && len(reports) == 2 && reports[0].Stored == 1
	})
	if reports[0] != (report{Name: "mappings", Kind: "mqtt", Stored: 1}) || reports[1] != (report{Name: "weather", Kind: "push"}) {
		t.Errorf("reports = %+v, want the mappings then the weather source", reports)
	}
	if strings.Contains(body, cfg.Sources[0].Push.Token) {
		t.Errorf("status = %s holds the push token", body)
	}

	cancel()
	requireServeReturnsNil(t, done)
}

const testStatusToken = "statusstatusstatus"

func getStatus(t *testing.T, url, token string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

func TestServeSourceStatusAccess(t *testing.T) {
	tests := []struct {
		name        string
		statusToken string
		sentToken   string
		want        int
	}{
		{name: "no status token configured", sentToken: testStatusToken, want: http.StatusNotFound},
		{name: "no token sent", statusToken: testStatusToken, want: http.StatusUnauthorized},
		{name: "wrong token sent", statusToken: testStatusToken, sentToken: testStatusToken + "x", want: http.StatusUnauthorized},
		{name: "right token sent", statusToken: testStatusToken, sentToken: testStatusToken, want: http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, brokerURL := startBroker(t)
			cfg := validConfig(t, brokerURL)
			cfg.StatusToken = tt.statusToken
			g := newGemel(t, cfg)
			addr, cancel, done := serveInBackground(t, g)

			code, body := getStatus(t, "http://"+addr+"/api/sources", tt.sentToken)
			if code != tt.want {
				t.Errorf("status = %d, want %d; body %q", code, tt.want, body)
			}
			if tt.want == http.StatusUnauthorized && strings.TrimSpace(body) != "unauthorized" {
				t.Errorf("body = %q, want the same answer as a refused push", body)
			}

			cancel()
			requireServeReturnsNil(t, done)
		})
	}
}

func testPushSource(t *testing.T, c *gemel.Config) gemel.Source {
	t.Helper()
	source := testSource(t, c)
	source.MQTT = nil
	source.Push = &gemel.PushSource{Token: "pushpushpushpushpush"}
	return source
}

func TestServeStoresPushedReadings(t *testing.T) {
	cfg := validConfig(t, "")
	cfg.Mappings = nil
	cfg.Sources = []gemel.Source{testPushSource(t, &cfg)}
	g := newGemel(t, cfg)
	addr, cancel, done := serveInBackground(t, g)

	send := func(token string) int {
		t.Helper()
		body := strings.NewReader(`{"current": {"t": 4.5, "at": 1767258000, "sky": "clear"}}`)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+addr+"/ingest/weather", body)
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
	if code := send("wrong-token-0123456789"); code != http.StatusUnauthorized {
		t.Errorf("status with a wrong token = %d, want 401", code)
	}
	if code := send("pushpushpushpushpush"); code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", code)
	}
	if body := getBody(t, "http://"+addr+"/ngsi-ld/v1/entities/"+testEntityURN); !strings.Contains(body, `"value":4.5`) {
		t.Errorf("entity = %s, want outside 4.5", body)
	}

	cancel()
	requireServeReturnsNil(t, done)
}

func TestServeHasNoPushRouteWithoutPushSources(t *testing.T) {
	_, brokerURL := startBroker(t)
	g := newGemel(t, validConfig(t, brokerURL))
	addr, cancel, done := serveInBackground(t, g)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+addr+"/ingest/weather", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404 with no push route", resp.StatusCode)
	}

	cancel()
	requireServeReturnsNil(t, done)
}

func testPullSource(t *testing.T, c *gemel.Config, url string) gemel.Source {
	t.Helper()
	source := testSource(t, c)
	source.MQTT = nil
	source.Pull = &gemel.PullSource{URL: url, Interval: time.Minute}
	return source
}

func TestServePollsPullSourcesWithoutABroker(t *testing.T) {
	var gotKey atomic.Value
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey.Store(r.Header.Get("X-Api-Key"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"current": {"t": 4.5, "at": 1767258000, "sky": "clear"}}`))
	}))
	t.Cleanup(api.Close)
	cfg := validConfig(t, "")
	cfg.Mappings = nil
	cfg.Sources = []gemel.Source{testPullSource(t, &cfg, api.URL)}
	cfg.Sources[0].Pull.Headers = map[string]string{"x-api-key": "s3cret"}
	g := newGemel(t, cfg)
	addr, cancel, done := serveInBackground(t, g)

	url := "http://" + addr + "/ngsi-ld/v1/entities/" + testEntityURN
	poll(t, "outside 4.5 through the API", func() bool {
		return strings.Contains(getBody(t, url), `"value":4.5`)
	})
	if key, _ := gotKey.Load().(string); key != "s3cret" {
		t.Errorf("X-Api-Key = %q, want the configured header", key)
	}

	cancel()
	requireServeReturnsNil(t, done)
}

func TestServeAppliesSourceReadings(t *testing.T) {
	srv, brokerURL := startBroker(t)
	cfg := validConfig(t, brokerURL)
	cfg.Mappings = nil
	cfg.Sources = []gemel.Source{testSource(t, &cfg)}
	g := newGemel(t, cfg)
	addr, cancel, done := serveInBackground(t, g)

	poll(t, "a subscriber on sensors/weather", func() bool {
		return len(srv.Topics.Subscribers("sensors/weather").Subscriptions) > 0
	})
	payload := `{"current": {"t": 4.5, "at": 1767258000, "sky": "clear"}}`
	if err := srv.Publish("sensors/weather", []byte(payload), false, 1); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	url := "http://" + addr + "/ngsi-ld/v1/entities/" + testEntityURN
	poll(t, "outside 4.5 and sky clear through the API", func() bool {
		body := getBody(t, url)
		return strings.Contains(body, `"outside"`) && strings.Contains(body, `"value":4.5`) && strings.Contains(body, `"clear"`)
	})

	cancel()
	requireServeReturnsNil(t, done)
}

func TestNewTwiceOnSameDatabase(t *testing.T) {
	cfg := validConfig(t, "tcp://127.0.0.1:1883")
	for i := range 2 {
		g, err := gemel.New(t.Context(), cfg)
		if err != nil {
			t.Fatalf("New #%d: %v", i+1, err)
		}
		if err := g.Close(); err != nil {
			t.Fatalf("Close #%d: %v", i+1, err)
		}
	}
}

func TestServeAppliesReadings(t *testing.T) {
	srv, brokerURL := startBroker(t)
	g := newGemel(t, validConfig(t, brokerURL))
	addr, cancel, done := serveInBackground(t, g)

	poll(t, "a subscriber on "+testTopic, func() bool {
		return len(srv.Topics.Subscribers(testTopic).Subscriptions) > 0
	})
	if err := srv.Publish(testTopic, []byte(`{"value": 21.5}`), false, 1); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	url := "http://" + addr + "/ngsi-ld/v1/entities/" + testEntityURN
	poll(t, "temperature 21.5 through the API", func() bool {
		return temperatureValue(t, url) == 21.5
	})

	cancel()
	requireServeReturnsNil(t, done)
}

func TestServeServesPage(t *testing.T) {
	_, brokerURL := startBroker(t)
	g := newGemel(t, validConfig(t, brokerURL))
	addr, cancel, done := serveInBackground(t, g)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+"/", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Timeout: testDeadline}).Do(req)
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
	requireServeReturnsNil(t, done)
}

func TestServeStopsOnCancel(t *testing.T) {
	_, brokerURL := startBroker(t)
	cfg := validConfig(t, brokerURL)
	cfg.Logger = nil
	g := newGemel(t, cfg)
	addr, cancel, done := serveInBackground(t, g)

	url := "http://" + addr + "/ngsi-ld/v1/entities/" + testEntityURN
	poll(t, "the API to answer", func() bool { return apiAnswers(t, url) })
	cancel()
	requireServeReturnsNil(t, done)
	requireClosed(t, addr)
}

func TestServeReturnsIngestError(t *testing.T) {
	unused, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	brokerAddr := unused.Addr().String()
	if err := unused.Close(); err != nil {
		t.Fatal(err)
	}
	g := newGemel(t, validConfig(t, "tcp://"+brokerAddr))
	addr, _, done := serveInBackground(t, g)

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Serve returned nil, want the broker connection error")
		}
	case <-time.After(testDeadline):
		t.Fatal("Serve did not return after ingest failed")
	}
	requireClosed(t, addr)
}

func modelBuilding(t *testing.T, floorHeight float64) core.Entity {
	t.Helper()
	return core.Entity{ID: mustEntityID(t, "urn:ngsi-ld:Building:k"), Anchor: core.Anchor{Origin: core.GPS{Lat: 50, Lon: 4}, FloorHeight: floorHeight}}
}

func modelRoom(t *testing.T, floor core.EntityID, x float64) core.Entity {
	t.Helper()
	return core.Entity{
		ID:            mustEntityID(t, "urn:ngsi-ld:Room:k206"),
		Relationships: map[string]core.EntityID{core.IsPartOf: floor},
		Place:         core.Place{Kind: core.PlaceLocal, Local: core.Local{X: x}},
	}
}

func TestNewCreatesTheModel(t *testing.T) {
	srv, brokerURL := startBroker(t)
	cfg := validConfig(t, brokerURL)
	floor := mustEntityID(t, "urn:ngsi-ld:Floor:k2")
	room := modelRoom(t, floor, 1)
	cfg.Model = []core.Entity{{ID: floor}, room}
	cfg.Mappings = append(cfg.Mappings, gemel.Mapping{Topic: "sensors/k206/co2", EntityID: room.ID, Property: "co2", Unit: "PPM"})
	g := newGemel(t, cfg)
	addr, cancel, done := serveInBackground(t, g)
	poll(t, "a subscriber on sensors/k206/co2", func() bool {
		return len(srv.Topics.Subscribers("sensors/k206/co2").Subscriptions) > 0
	})

	resp, err := http.Get("http://" + addr + "/ngsi-ld/v1/entities/urn:ngsi-ld:Room:k206")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		IsPartOf struct {
			Object string `json:"object"`
		} `json:"isPartOf"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.IsPartOf.Object != floor.String() {
		t.Errorf("isPartOf = %q, want %s", body.IsPartOf.Object, floor)
	}
	cancel()
	requireServeReturnsNil(t, done)
}

func TestNewWarnsWhenTheStoredEntityDiffersFromTheModel(t *testing.T) {
	cfg := validConfig(t, "tcp://127.0.0.1:1883")
	floor := mustEntityID(t, "urn:ngsi-ld:Floor:k2")
	cfg.Model = []core.Entity{modelBuilding(t, 3), {ID: floor}, modelRoom(t, floor, 1)}
	g, err := gemel.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}

	withProperty := modelRoom(t, floor, 1)
	withProperty.Properties = map[string]core.Property{"name": {Value: core.TextValue("Lab"), ObservedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}}
	relinked := modelRoom(t, floor, 1)
	relinked.Relationships["servedBy"] = mustEntityID(t, "urn:ngsi-ld:Device:ahu-1")
	tests := []struct {
		name     string
		building core.Entity
		room     core.Entity
		want     string
	}{
		{name: "same model", building: modelBuilding(t, 3), room: modelRoom(t, floor, 1)},
		{name: "new property only", building: modelBuilding(t, 3), room: withProperty},
		{name: "moved room", building: modelBuilding(t, 3), room: modelRoom(t, floor, 2), want: "urn:ngsi-ld:Room:k206"},
		{name: "new relationship", building: modelBuilding(t, 3), room: relinked, want: "urn:ngsi-ld:Room:k206"},
		{name: "changed anchor", building: modelBuilding(t, 3.5), room: modelRoom(t, floor, 1), want: "urn:ngsi-ld:Building:k"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs strings.Builder
			cfg.Logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
			cfg.Model = []core.Entity{tt.building, {ID: floor}, tt.room}
			g, err := gemel.New(t.Context(), cfg)
			if err != nil {
				t.Fatalf("New() with a changed model error = %v", err)
			}
			if err := g.Close(); err != nil {
				t.Fatal(err)
			}
			warnings := strings.Count(logs.String(), "level=WARN")
			if tt.want == "" && warnings != 0 || tt.want != "" && (warnings != 1 || !strings.Contains(logs.String(), tt.want)) {
				t.Errorf("logs = %q, want one warning naming %q (none if empty)", logs.String(), tt.want)
			}
		})
	}
}

func TestNewLeavesNothingWhenAModelParentIsMissing(t *testing.T) {
	cfg := validConfig(t, "tcp://127.0.0.1:1883")
	floor := mustEntityID(t, "urn:ngsi-ld:Floor:k2")
	cfg.Model = []core.Entity{{ID: floor}, modelRoom(t, mustEntityID(t, "urn:ngsi-ld:Floor:missing"), 1)}
	if _, err := gemel.New(t.Context(), cfg); !errors.Is(err, gemel.ErrInvalidConfig) {
		t.Fatalf("New() error = %v, want ErrInvalidConfig", err)
	}

	cfg.Model = nil
	cfg.Entities = append(cfg.Entities, floor)
	var logs strings.Builder
	cfg.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	cfg.Model = []core.Entity{{ID: floor, Place: core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: 50, Lon: 4}}}}
	g, err := gemel.New(t.Context(), cfg)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer g.Close()
	if strings.Contains(logs.String(), "differs") {
		t.Errorf("the floor was stored by the failed start: %s", logs.String())
	}
}

func TestNewRejectsAMappingOnAStoredRelationship(t *testing.T) {
	cfg := validConfig(t, "tcp://127.0.0.1:1883")
	floor := mustEntityID(t, "urn:ngsi-ld:Floor:k2")
	room := modelRoom(t, floor, 1)
	cfg.Model = []core.Entity{{ID: floor}, room}
	g, err := gemel.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}

	cfg.Model = nil
	cfg.Entities = append(cfg.Entities, room.ID)
	cfg.Mappings = append(cfg.Mappings, gemel.Mapping{Topic: "sensors/k206/x", EntityID: room.ID, Property: core.IsPartOf})
	if _, err := gemel.New(t.Context(), cfg); !errors.Is(err, gemel.ErrInvalidConfig) {
		t.Errorf("New() error = %v, want ErrInvalidConfig", err)
	}
}

func getBody(t *testing.T, url string) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Timeout: time.Second}).Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return ""
	}
	return string(body)
}
