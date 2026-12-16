package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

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
	Auth        *authFile       `yaml:"auth"`
	Entities    []core.EntityID `yaml:"entities"`
	Model       string          `yaml:"model"`
	Sources     []string        `yaml:"sources"`
	Assets      *struct {
		Folder string `yaml:"folder"`
		// The keys may hold ${NAME}, expanded by expandAssets.
		S3 *struct {
			Endpoint  string `yaml:"endpoint"`
			Region    string `yaml:"region"`
			Bucket    string `yaml:"bucket"`
			AccessKey string `yaml:"accessKey"`
			SecretKey string `yaml:"secretKey"`
		} `yaml:"s3"`
	} `yaml:"assets"`
	Mappings []struct {
		Topic    string        `yaml:"topic"`
		Entity   core.EntityID `yaml:"entity"`
		Property string        `yaml:"property"`
		Unit     string        `yaml:"unit"`
	} `yaml:"mappings"`
	Alerts []struct {
		Name     string   `yaml:"name"`
		Property string   `yaml:"property"`
		Type     string   `yaml:"type"`
		Above    *float64 `yaml:"above"`
		Below    *float64 `yaml:"below"`
	} `yaml:"alerts"`
}

type config struct {
	Listen      string
	ModelPath   string
	SourcePaths []string
	Gemel       gemel.Config
}

var (
	keyError  = regexp.MustCompile(`(?s)^(line \d+): (?:field|mapping key) (.*) (?:not found in|already) .*$`)
	plainName = regexp.MustCompile(`^"?[A-Za-z]{1,15}"?$`)
)

// hideKeys drops unusual key names from a YAML error: a forgotten space, as in "token:secret", makes the secret a key.
func hideKeys(err error) error {
	typeError, ok := errors.AsType[*yaml.TypeError](err)
	if !ok {
		return err
	}
	lines := make([]string, 0, len(typeError.Errors))
	for _, line := range typeError.Errors {
		if match := keyError.FindStringSubmatch(line); match != nil {
			name := "(hidden, is a space missing after a colon?)"
			if plainName.MatchString(match[2]) {
				name = match[2]
			}
			line = match[1] + ": unknown or repeated key " + name
		}
		lines = append(lines, line)
	}
	return errors.New(strings.Join(lines, "; "))
}

// parseConfig decodes the YAML config; entity IDs are checked by core.EntityID's UnmarshalText.
func parseConfig(r io.Reader) (config, error) {
	var raw bytes.Buffer
	decoder := yaml.NewDecoder(io.TeeReader(r, &raw))
	decoder.KnownFields(true)
	var file fileConfig
	if err := decoder.Decode(&file); err != nil {
		if errors.Is(err, io.EOF) {
			return config{}, fmt.Errorf("%w: empty", errInvalidConfigFile)
		}
		return config{}, fmt.Errorf("%w: %w", errInvalidConfigFile, hideKeys(err))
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
	auth, err := parseAuth(file.Auth, raw.Bytes())
	if err != nil {
		return config{}, err
	}
	mappings := make([]gemel.Mapping, 0, len(file.Mappings))
	for _, m := range file.Mappings {
		mappings = append(mappings, gemel.Mapping{Topic: m.Topic, EntityID: m.Entity, Property: m.Property, Unit: m.Unit})
	}
	alerts := make([]gemel.Alert, 0, len(file.Alerts))
	for _, a := range file.Alerts {
		alerts = append(alerts, gemel.Alert(a))
	}
	var assets *gemel.Assets
	if file.Assets != nil {
		assets = &gemel.Assets{Folder: file.Assets.Folder, S3: (*gemel.S3)(file.Assets.S3)}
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
			Auth:        auth,
			Entities:    file.Entities,
			Mappings:    mappings,
			Alerts:      alerts,
			Assets:      assets,
		},
	}, nil
}
