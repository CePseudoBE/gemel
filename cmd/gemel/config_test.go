package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel"
	"github.com/CePseudoBE/gemel/core"
)

const validYAML = `
listen: 127.0.0.1:8080
sqlite: gemel.db
broker: tcp://127.0.0.1:1883
clientID: gemel-k
entities:
  - urn:ngsi-ld:Room:k205
mappings:
  - topic: sensors/k205/temperature
    entity: urn:ngsi-ld:Room:k205
    property: temperature
    unit: CEL
`

func TestParseConfig(t *testing.T) {
	cfg, err := parseConfig(strings.NewReader(validYAML))
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	room, err := core.ParseEntityID("urn:ngsi-ld:Room:k205")
	if err != nil {
		t.Fatal(err)
	}
	switch {
	case cfg.Listen != "127.0.0.1:8080":
		t.Errorf("Listen = %q", cfg.Listen)
	case cfg.Gemel.SQLitePath != "gemel.db":
		t.Errorf("SQLitePath = %q", cfg.Gemel.SQLitePath)
	case cfg.Gemel.BrokerURL != "tcp://127.0.0.1:1883":
		t.Errorf("BrokerURL = %q", cfg.Gemel.BrokerURL)
	case cfg.Gemel.ClientID != "gemel-k":
		t.Errorf("ClientID = %q", cfg.Gemel.ClientID)
	case len(cfg.Gemel.Entities) != 1 || cfg.Gemel.Entities[0] != room:
		t.Errorf("Entities = %v", cfg.Gemel.Entities)
	case len(cfg.Gemel.Mappings) != 1:
		t.Errorf("Mappings = %v", cfg.Gemel.Mappings)
	default:
		m := cfg.Gemel.Mappings[0]
		if m.Topic != "sensors/k205/temperature" || m.EntityID != room || m.Property != "temperature" || m.Unit != "CEL" {
			t.Errorf("Mapping = %+v", m)
		}
	}
}

func TestLoadConfigReadsTheStatusTokenFromTheEnvironment(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gemel.yaml")
	if err := os.WriteFile(path, []byte(validYAML+"statusToken: ${GEMEL_STATUS_TOKEN}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	lookup := func(name string) (string, bool) { return "statusstatusstatus", name == "GEMEL_STATUS_TOKEN" }
	cfg, err := loadConfig(path, time.Now(), lookup)
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}
	if cfg.Gemel.StatusToken != "statusstatusstatus" {
		t.Errorf("StatusToken = %q, want the value from the environment", cfg.Gemel.StatusToken)
	}
	if _, err := loadConfig(path, time.Now(), noEnv); !errors.Is(err, gemel.ErrInvalidConfig) || !strings.Contains(err.Error(), "GEMEL_STATUS_TOKEN") {
		t.Errorf("loadConfig() without the variable = %v, want ErrInvalidConfig naming it", err)
	}
	empty := func(string) (string, bool) { return "", true }
	if _, err := loadConfig(path, time.Now(), empty); !errors.Is(err, gemel.ErrInvalidConfig) {
		t.Errorf("loadConfig() with an empty variable = %v, want ErrInvalidConfig", err)
	}
}

func TestLoadConfigReadsTheBrokerFromTheEnvironment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gemel.yaml")
	yaml := strings.Replace(validYAML, "broker: tcp://127.0.0.1:1883", "broker: tcp://plant:${MQTT_PASSWORD}@127.0.0.1:1883", 1)
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(path, time.Now(), func(name string) (string, bool) { return "s3cret", name == "MQTT_PASSWORD" })
	if want := "tcp://plant:s3cret@127.0.0.1:1883"; err != nil || cfg.Gemel.BrokerURL != want {
		t.Errorf("loadConfig() = %q, %v, want %q", cfg.Gemel.BrokerURL, err, want)
	}
	if _, err := loadConfig(path, time.Now(), noEnv); !errors.Is(err, gemel.ErrInvalidConfig) {
		t.Errorf("loadConfig() without the variable = %v, want ErrInvalidConfig", err)
	}
}

func TestLoadConfigReadsThePostgresURLFromTheEnvironment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gemel.yaml")
	yaml := strings.Replace(validYAML, "sqlite: gemel.db", "postgres: ${DATABASE_URL}", 1)
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	load := func(url string) (config, error) {
		return loadConfig(path, time.Now(), func(name string) (string, bool) { return url, name == "DATABASE_URL" })
	}

	const url = "postgres://gemel:s3cret@localhost/gemel"
	cfg, err := load(url)
	if err != nil || cfg.Gemel.PostgresURL != url || cfg.Gemel.SQLitePath != "" {
		t.Errorf("loadConfig() = %q, %v, want the URL from the environment", cfg.Gemel.PostgresURL, err)
	}
	if _, err := load(""); !errors.Is(err, gemel.ErrInvalidConfig) {
		t.Errorf("loadConfig() with an empty variable error = %v, want ErrInvalidConfig", err)
	}
	if _, err := loadConfig(path, time.Now(), noEnv); !errors.Is(err, gemel.ErrInvalidConfig) {
		t.Errorf("loadConfig() with a missing variable error = %v, want ErrInvalidConfig", err)
	}
}

func TestParseConfigReadsAlerts(t *testing.T) {
	cfg, err := parseConfig(strings.NewReader(validYAML + "alerts:\n  - {name: stuffy, property: co2, type: Room, above: 1000, below: 0}\n"))
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	if len(cfg.Gemel.Alerts) != 1 {
		t.Fatalf("Alerts = %v, want one", cfg.Gemel.Alerts)
	}
	a := cfg.Gemel.Alerts[0]
	if a.Name != "stuffy" || a.Property != "co2" || a.Type != "Room" || a.Above == nil || *a.Above != 1000 || a.Below == nil || *a.Below != 0 {
		t.Errorf("Alert = %+v", a)
	}
}

func TestParseConfigRejects(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		wantErr error
	}{
		{name: "empty file", yaml: "", wantErr: errInvalidConfigFile},
		{name: "no listen address", yaml: strings.Replace(validYAML, "listen: 127.0.0.1:8080", "", 1), wantErr: errInvalidConfigFile},
		{name: "empty source path", yaml: validYAML + "sources:\n  - \"\"\n", wantErr: errInvalidConfigFile},
		{name: "second document", yaml: validYAML + "---\nlisten: x\n", wantErr: errInvalidConfigFile},
		{name: "unknown field", yaml: validYAML + "brokr: tcp://x\n", wantErr: errInvalidConfigFile},
		{name: "invalid entity ID", yaml: strings.Replace(validYAML, "  - urn:ngsi-ld:Room:k205", "  - room k205", 1), wantErr: core.ErrInvalidEntityID},
		{name: "invalid mapping entity ID", yaml: strings.Replace(validYAML, "entity: urn:ngsi-ld:Room:k205", "entity: k205", 1), wantErr: core.ErrInvalidEntityID},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseConfig(strings.NewReader(tt.yaml))
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("parseConfig error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}
