package main

import (
	"errors"
	"fmt"
	"io"
	"slices"

	"go.yaml.in/yaml/v3"

	"github.com/CePseudoBE/gemel"
	"github.com/CePseudoBE/gemel/core"
)

var errInvalidConfigFile = errors.New("invalid config file")

type fileConfig struct {
	Listen string `yaml:"listen"`
	SQLite string `yaml:"sqlite"`
	// Postgres and StatusToken may hold ${NAME}, expanded from the environment by loadConfig.
	Postgres    string          `yaml:"postgres"`
	Broker      string          `yaml:"broker"`
	ClientID    string          `yaml:"clientID"`
	StatusToken string          `yaml:"statusToken"`
	Entities    []core.EntityID `yaml:"entities"`
	Model       string          `yaml:"model"`
	Sources     []string        `yaml:"sources"`
	Mappings    []struct {
		Topic    string        `yaml:"topic"`
		Entity   core.EntityID `yaml:"entity"`
		Property string        `yaml:"property"`
		Unit     string        `yaml:"unit"`
	} `yaml:"mappings"`
}

type config struct {
	Listen      string
	ModelPath   string
	SourcePaths []string
	Gemel       gemel.Config
}

// parseConfig decodes the YAML config; entity IDs are checked by core.EntityID's UnmarshalText.
func parseConfig(r io.Reader) (config, error) {
	decoder := yaml.NewDecoder(r)
	decoder.KnownFields(true)
	var file fileConfig
	if err := decoder.Decode(&file); err != nil {
		if errors.Is(err, io.EOF) {
			return config{}, fmt.Errorf("%w: empty", errInvalidConfigFile)
		}
		return config{}, fmt.Errorf("%w: %w", errInvalidConfigFile, err)
	}
	if err := decoder.Decode(new(fileConfig)); !errors.Is(err, io.EOF) {
		return config{}, fmt.Errorf("%w: more than one YAML document", errInvalidConfigFile)
	}
	if file.Listen == "" {
		return config{}, fmt.Errorf("%w: no listen address", errInvalidConfigFile)
	}
	if slices.Contains(file.Sources, "") {
		return config{}, fmt.Errorf("%w: empty source path", errInvalidConfigFile)
	}
	mappings := make([]gemel.Mapping, 0, len(file.Mappings))
	for _, m := range file.Mappings {
		mappings = append(mappings, gemel.Mapping{Topic: m.Topic, EntityID: m.Entity, Property: m.Property, Unit: m.Unit})
	}
	return config{
		Listen:      file.Listen,
		ModelPath:   file.Model,
		SourcePaths: file.Sources,
		Gemel: gemel.Config{
			SQLitePath:  file.SQLite,
			PostgresURL: file.Postgres,
			BrokerURL:   file.Broker,
			ClientID:    file.ClientID,
			StatusToken: file.StatusToken,
			Entities:    file.Entities,
			Mappings:    mappings,
		},
	}, nil
}
