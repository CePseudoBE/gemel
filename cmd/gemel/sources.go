package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v3"

	"github.com/CePseudoBE/gemel"
	"github.com/CePseudoBE/gemel/core"
)

const maxSourceFileBytes = 1 << 20

type sourceFile struct {
	Name string `yaml:"name"`
	MQTT *struct {
		Topic string `yaml:"topic"`
	} `yaml:"mqtt"`
	Readings []struct {
		Entity     core.EntityID `yaml:"entity"`
		Property   string        `yaml:"property"`
		Unit       string        `yaml:"unit"`
		Type       string        `yaml:"type"`
		Value      string        `yaml:"value"`
		ObservedAt string        `yaml:"observedAt"`
	} `yaml:"readings"`
}

func loadSource(path string) (gemel.Source, error) {
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return gemel.Source{}, fmt.Errorf("%w: source: %w", gemel.ErrInvalidConfig, err)
	}
	defer file.Close()
	source, err := parseSource(file)
	if err != nil {
		return gemel.Source{}, fmt.Errorf("source %s: %w", path, err)
	}
	return source, nil
}

// parseSource decodes one source file; gemel.New checks what the file means.
func parseSource(r io.Reader) (gemel.Source, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxSourceFileBytes+1))
	if err != nil {
		return gemel.Source{}, fmt.Errorf("%w: %w", gemel.ErrInvalidConfig, err)
	}
	if len(data) > maxSourceFileBytes {
		return gemel.Source{}, fmt.Errorf("%w: larger than %d bytes", gemel.ErrInvalidConfig, maxSourceFileBytes)
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var file sourceFile
	if err := decoder.Decode(&file); err != nil {
		if errors.Is(err, io.EOF) {
			return gemel.Source{}, fmt.Errorf("%w: empty", gemel.ErrInvalidConfig)
		}
		return gemel.Source{}, fmt.Errorf("%w: %w", gemel.ErrInvalidConfig, err)
	}
	if err := decoder.Decode(new(sourceFile)); !errors.Is(err, io.EOF) {
		return gemel.Source{}, fmt.Errorf("%w: more than one YAML document", gemel.ErrInvalidConfig)
	}
	source := gemel.Source{Name: file.Name}
	if file.MQTT != nil {
		source.MQTT = &gemel.MQTTSource{Topic: file.MQTT.Topic}
	}
	for _, r := range file.Readings {
		source.Readings = append(source.Readings, gemel.Reading{
			EntityID: r.Entity, Property: r.Property, Unit: r.Unit, Type: r.Type, Value: r.Value, ObservedAt: r.ObservedAt,
		})
	}
	return source, nil
}
