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
	source, err := parseSource(strings.NewReader(validSourceYAML))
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
			if _, err := parseSource(strings.NewReader(tt.yaml)); !errors.Is(err, gemel.ErrInvalidConfig) {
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
	cfg, err := loadConfig(path, time.Now())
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
	if _, err := loadConfig(path, time.Now()); !errors.Is(err, gemel.ErrInvalidConfig) {
		t.Errorf("loadConfig() error = %v, want ErrInvalidConfig", err)
	}
}
