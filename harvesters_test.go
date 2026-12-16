package gemel_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/CePseudoBE/gemel"
	"github.com/CePseudoBE/gemel/core"
)

func TestNewRejectsInvalidHarvesters(t *testing.T) {
	limit := 1000.0
	stuffy := gemel.Alert{Name: "stuffy", Property: "co2", Above: &limit}
	onType := func(alert gemel.Alert, typ string) gemel.Alert {
		alert.Type = typ
		return alert
	}
	tests := []struct {
		name   string
		mutate func(*gemel.Config)
		valid  bool
	}{
		{name: "one alert", mutate: func(c *gemel.Config) { c.Alerts = []gemel.Alert{stuffy} }, valid: true},
		{name: "one alert per type", mutate: func(c *gemel.Config) {
			c.Alerts = []gemel.Alert{onType(stuffy, "Room"), onType(stuffy, "Floor")}
		}, valid: true},
		{name: "alert without a limit", mutate: func(c *gemel.Config) { c.Alerts = []gemel.Alert{{Name: "stuffy", Property: "co2"}} }},
		{name: "same alert twice", mutate: func(c *gemel.Config) { c.Alerts = []gemel.Alert{stuffy, onType(stuffy, "Room")} }},
		{name: "alert on an alert", mutate: func(c *gemel.Config) {
			c.Alerts = []gemel.Alert{stuffy, {Name: "worse", Property: "stuffy", Above: &limit}}
		}},
		{name: "alert on a mapped property", mutate: func(c *gemel.Config) {
			c.Alerts = []gemel.Alert{{Name: "temperature", Property: "co2", Above: &limit}}
		}},
		{name: "alert on a model relationship", mutate: func(c *gemel.Config) {
			floor := core.Entity{ID: mustEntityID(t, "urn:ngsi-ld:Floor:k2")}
			c.Model = []core.Entity{floor, modelRoom(t, floor.ID, 1)}
			c.Alerts = []gemel.Alert{{Name: core.IsPartOf, Property: "co2", Above: &limit}}
		}},
		{name: "nil harvester", mutate: func(c *gemel.Config) { c.Harvesters = map[string]gemel.Harvester{"score": nil} }},
		{name: "harvester with a bad name", mutate: func(c *gemel.Config) {
			c.Harvesters = map[string]gemel.Harvester{"comfort score": harvesterFunc(nil)}
		}},
		{name: "harvester named like the alerts", mutate: func(c *gemel.Config) {
			c.Alerts = []gemel.Alert{stuffy}
			c.Harvesters = map[string]gemel.Harvester{"alerts": harvesterFunc(nil)}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig(t, "tcp://127.0.0.1:1883")
			tt.mutate(&cfg)
			g, err := gemel.New(t.Context(), cfg)
			if err == nil {
				_ = g.Close()
			}
			if tt.valid && err != nil || !tt.valid && !errors.Is(err, gemel.ErrInvalidConfig) {
				t.Errorf("New() error = %v, want valid = %v", err, tt.valid)
			}
		})
	}
}

func TestNewRejectsAnAlertOnAStoredRelationship(t *testing.T) {
	cfg := validConfig(t, "tcp://127.0.0.1:1883")
	floor := core.Entity{ID: mustEntityID(t, "urn:ngsi-ld:Floor:k2")}
	cfg.Model = []core.Entity{floor, modelRoom(t, floor.ID, 1)}
	if err := newGemel(t, cfg).Close(); err != nil {
		t.Fatal(err)
	}
	limit := 1000.0
	cfg.Model = nil
	cfg.Alerts = []gemel.Alert{{Name: core.IsPartOf, Property: "co2", Type: "Room", Above: &limit}}
	if _, err := gemel.New(t.Context(), cfg); !errors.Is(err, gemel.ErrInvalidConfig) {
		t.Errorf("New() error = %v, want ErrInvalidConfig", err)
	}
}

type harvesterFunc func(context.Context, core.Change, func(context.Context, core.EntityID) (core.Entity, error)) ([]core.Change, error)

func (f harvesterFunc) Harvest(ctx context.Context, c core.Change, get func(context.Context, core.EntityID) (core.Entity, error)) ([]core.Change, error) {
	return f(ctx, c, get)
}

func TestServeDerivesValues(t *testing.T) {
	cfg := validConfig(t, "")
	cfg.Mappings = nil
	cfg.Sources = []gemel.Source{testPushSource(t, &cfg)}
	limit := 20.0
	cfg.Alerts = []gemel.Alert{{Name: "hot", Property: "outside", Above: &limit}}
	cfg.Harvesters = map[string]gemel.Harvester{"count": harvesterFunc(
		func(ctx context.Context, c core.Change, get func(context.Context, core.EntityID) (core.Entity, error)) ([]core.Change, error) {
			entity, err := get(ctx, c.EntityID)
			if err != nil || c.Name != "outside" {
				return nil, err
			}
			if entity.Properties["outside"].Value != c.Property.Value {
				return nil, errors.New("the change is not stored yet")
			}
			c.Name, c.Property.Value = "harvested", core.TextValue("yes")
			return []core.Change{c}, nil
		},
	), "broken": harvesterFunc(
		func(context.Context, core.Change, func(context.Context, core.EntityID) (core.Entity, error)) ([]core.Change, error) {
			panic("broken")
		},
	)}
	addr, cancel, done := serveInBackground(t, newGemel(t, cfg))
	push(t, addr, `{"current": {"t": 20.5, "at": 1767258000, "sky": "clear"}}`)

	const history = "/ngsi-ld/v1/temporal/entities/" + testEntityURN + "?attrs=hot&timerel=between&timeAt=2026-01-01T00:00:00Z&endTimeAt=2026-01-02T00:00:00Z"
	poll(t, "the derived values", func() bool {
		body := getBody(t, "http://"+addr+"/ngsi-ld/v1/entities/"+testEntityURN)
		return strings.Contains(body, `"hot":{"type":"Property","value":true`) && strings.Contains(body, `"harvested":{"type":"Property","value":"yes"`)
	})
	if body := getBody(t, "http://"+addr+history); !strings.Contains(body, `"value":true`) {
		t.Errorf("history of the alert = %s, want it stored", body)
	}
	cancel()
	requireServeReturnsNil(t, done)
}

// push sends body to the source of testPushSource.
func push(t *testing.T, addr, body string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+addr+"/ingest/weather", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer pushpushpushpushpush")
	resp, err := (&http.Client{Timeout: testDeadline}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("push = %d, want 202", resp.StatusCode)
	}
}
