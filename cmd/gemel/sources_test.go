package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel"
)

const validSourceYAML = `
name: weather
mqtt:
  topic: sensors/weather
readings:
  - entity: urn:ngsi-ld:Room:k205
    property: outside
    unit: CEL
    value: current.t
    observedAt: current.at
  - entity: urn:ngsi-ld:Room:k205
    property: sky
    type: text
    value: current.sky
`

func TestParseSource(t *testing.T) {
	source, err := parseSource(strings.NewReader(validSourceYAML), noEnv)
	if err != nil {
		t.Fatalf("parseSource() error = %v", err)
	}
	if source.Name != "weather" || source.MQTT == nil || source.MQTT.Topic != "sensors/weather" || len(source.Readings) != 2 {
		t.Fatalf("parseSource() = %+v", source)
	}
	want := gemel.Reading{EntityID: source.Readings[0].EntityID, Property: "outside", Unit: "CEL", Value: "current.t", ObservedAt: "current.at"}
	if source.Readings[0] != want || source.Readings[0].EntityID.String() != "urn:ngsi-ld:Room:k205" {
		t.Errorf("Readings[0] = %+v, want %+v", source.Readings[0], want)
	}
	if source.Readings[1].Type != "text" {
		t.Errorf("Readings[1].Type = %q, want text", source.Readings[1].Type)
	}
}

func TestParseSourceRejects(t *testing.T) {
	tests := []struct {
		name string
		yaml string
	}{
		{name: "empty file", yaml: ""},
		{name: "unknown field", yaml: validSourceYAML + "colour: red\n"},
		{name: "invalid entity ID", yaml: strings.Replace(validSourceYAML, "urn:ngsi-ld:Room:k205", "room", 1)},
		{name: "second document", yaml: validSourceYAML + "---\nname: x\n"},
		{name: "too large", yaml: validSourceYAML + "#" + strings.Repeat("a", maxSourceFileBytes) + "\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := parseSource(strings.NewReader(tt.yaml), noEnv); !errors.Is(err, gemel.ErrInvalidConfig) {
				t.Errorf("parseSource() error = %v, want ErrInvalidConfig", err)
			}
		})
	}
}

func TestLoadConfigReadsSourceFilesFromTheConfigFolder(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "weather.yaml"), []byte(validSourceYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "gemel.yaml")
	if err := os.WriteFile(path, []byte(validYAML+"sources:\n  - weather.yaml\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(path, time.Now(), noEnv)
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}
	if len(cfg.Gemel.Sources) != 1 || cfg.Gemel.Sources[0].Name != "weather" {
		t.Errorf("Sources = %+v, want the weather source", cfg.Gemel.Sources)
	}
}

func TestLoadConfigRejectsAMissingSourceFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gemel.yaml")
	if err := os.WriteFile(path, []byte(validYAML+"sources:\n  - missing.yaml\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(path, time.Now(), noEnv); !errors.Is(err, gemel.ErrInvalidConfig) {
		t.Errorf("loadConfig() error = %v, want ErrInvalidConfig", err)
	}
}

func noEnv(string) (string, bool) { return "", false }

const pullSourceYAML = `
name: weather
pull:
  url: https://api.example.test/v1?key=${WEATHER_KEY}
  interval: 5m
  timeout: 20s
  headers:
    Authorization: Bearer ${WEATHER_TOKEN}
readings:
  - entity: urn:ngsi-ld:Room:k205
    property: outside
    value: current.t
`

func TestParseSourceReadsAPullBlockWithSecretsFromTheEnvironment(t *testing.T) {
	env := map[string]string{"WEATHER_KEY": "k3y", "WEATHER_TOKEN": "t0ken"}
	lookup := func(name string) (string, bool) { v, ok := env[name]; return v, ok }
	source, err := parseSource(strings.NewReader(pullSourceYAML), lookup)
	if err != nil {
		t.Fatalf("parseSource() error = %v", err)
	}
	pull := source.Pull
	switch {
	case pull == nil:
		t.Fatal("Pull = nil")
	case pull.URL != "https://api.example.test/v1?key=k3y":
		t.Errorf("URL = %q", pull.URL)
	case pull.Interval != 5*time.Minute || pull.Timeout != 20*time.Second:
		t.Errorf("Interval, Timeout = %s, %s", pull.Interval, pull.Timeout)
	case pull.Headers["Authorization"] != "Bearer t0ken":
		t.Errorf("Authorization = %q", pull.Headers["Authorization"])
	}
}

func TestParseSourceRejectsAMissingEnvironmentVariable(t *testing.T) {
	lookup := func(name string) (string, bool) {
		if name == "WEATHER_KEY" {
			return "k3y", true
		}
		return "", false
	}
	_, err := parseSource(strings.NewReader(pullSourceYAML), lookup)
	if !errors.Is(err, gemel.ErrInvalidConfig) {
		t.Fatalf("parseSource() error = %v, want ErrInvalidConfig", err)
	}
	if !strings.Contains(err.Error(), "WEATHER_TOKEN") {
		t.Errorf("error = %q, want it to name WEATHER_TOKEN", err)
	}
}

func TestParseSourceRejectsAMissingVariableInTheURL(t *testing.T) {
	lookup := func(name string) (string, bool) { return "t0ken", name == "WEATHER_TOKEN" }
	_, err := parseSource(strings.NewReader(pullSourceYAML), lookup)
	if !errors.Is(err, gemel.ErrInvalidConfig) || !strings.Contains(err.Error(), "WEATHER_KEY") {
		t.Fatalf("parseSource() error = %v, want ErrInvalidConfig naming WEATHER_KEY", err)
	}
}

func TestParseSourceReadsAPushTokenFromTheEnvironment(t *testing.T) {
	yaml := strings.Replace(validSourceYAML, "mqtt:\n  topic: sensors/weather", "push:\n  token: ${PUSH_TOKEN}", 1)
	lookup := func(name string) (string, bool) { return "pushpushpushpush", name == "PUSH_TOKEN" }
	source, err := parseSource(strings.NewReader(yaml), lookup)
	if err != nil {
		t.Fatalf("parseSource() error = %v", err)
	}
	if source.Push == nil || source.Push.Token != "pushpushpushpush" || source.MQTT != nil {
		t.Errorf("source = %+v, want a push source with the token from the environment", source)
	}
}

func TestParseSourceRejectsAMissingVariableInThePushToken(t *testing.T) {
	yaml := strings.Replace(validSourceYAML, "mqtt:\n  topic: sensors/weather", "push:\n  token: ${PUSH_TOKEN}", 1)
	_, err := parseSource(strings.NewReader(yaml), noEnv)
	if !errors.Is(err, gemel.ErrInvalidConfig) || !strings.Contains(err.Error(), "PUSH_TOKEN") {
		t.Fatalf("parseSource() error = %v, want ErrInvalidConfig naming PUSH_TOKEN", err)
	}
}

func TestParseSourceReadsAnEachBlock(t *testing.T) {
	yaml := "name: sparc\npull:\n  url: ${SPARC_URL}/api/v1/observations/latest\n  interval: 30s\neach:\n  type: Device\n  entity: device_id\n  observedAt: time\n  measurements: measurements\n"
	lookup := func(name string) (string, bool) { return "https://sparc.example.test", name == "SPARC_URL" }
	source, err := parseSource(strings.NewReader(yaml), lookup)
	if err != nil {
		t.Fatalf("parseSource() error = %v", err)
	}
	want := gemel.Each{Type: "Device", EntityID: "device_id", ObservedAt: "time", Measurements: "measurements"}
	if source.Each == nil || *source.Each != want || source.Pull.URL != "https://sparc.example.test/api/v1/observations/latest" {
		t.Errorf("source = %+v, want the each block and the expanded URL", source)
	}
}

func TestParseSourceKeepsADollarWithoutBraces(t *testing.T) {
	yaml := strings.Replace(pullSourceYAML, "Bearer ${WEATHER_TOKEN}", "pa$$word", 1)
	lookup := func(string) (string, bool) { return "k3y", true }
	source, err := parseSource(strings.NewReader(yaml), lookup)
	if err != nil {
		t.Fatalf("parseSource() error = %v", err)
	}
	if got := source.Pull.Headers["Authorization"]; got != "pa$$word" {
		t.Errorf("Authorization = %q, want it unchanged", got)
	}
}
