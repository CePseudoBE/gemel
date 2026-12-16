package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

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
	Pull *struct {
		URL      string            `yaml:"url"`
		Interval time.Duration     `yaml:"interval"`
		Timeout  time.Duration     `yaml:"timeout"`
		Headers  map[string]string `yaml:"headers"`
	} `yaml:"pull"`
	Push *struct {
		Token string `yaml:"token"`
	} `yaml:"push"`
	Each *struct {
		Type         string `yaml:"type"`
		Entity       string `yaml:"entity"`
		ObservedAt   string `yaml:"observedAt"`
		Measurements string `yaml:"measurements"`
	} `yaml:"each"`
	Readings []struct {
		Entity     core.EntityID `yaml:"entity"`
		Property   string        `yaml:"property"`
		Unit       string        `yaml:"unit"`
		Type       string        `yaml:"type"`
		Value      string        `yaml:"value"`
		ObservedAt string        `yaml:"observedAt"`
	} `yaml:"readings"`
}

// envReference matches ${NAME}, the only form expanded, so a literal "$" stays as it is.
var envReference = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// expandEnv replaces each ${NAME} with its environment value; the error names the variable, never a value.
func expandEnv(s string, lookupEnv func(string) (string, bool)) (string, error) {
	var missing []string
	expanded := envReference.ReplaceAllStringFunc(s, func(ref string) string {
		name := envReference.FindStringSubmatch(ref)[1]
		value, ok := lookupEnv(name)
		if !ok && !slices.Contains(missing, name) {
			missing = append(missing, name)
		}
		return value
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("%w: environment variables not set: %s", gemel.ErrInvalidConfig, strings.Join(missing, ", "))
	}
	return expanded, nil
}

// expandSetting rejects a setting that expands to nothing, which would silently turn it off.
func expandSetting(s string, lookupEnv func(string) (string, bool)) (string, error) {
	expanded, err := expandEnv(s, lookupEnv)
	if err != nil {
		return "", err
	}
	if s != "" && expanded == "" {
		return "", fmt.Errorf("%w: set but expands to nothing", gemel.ErrInvalidConfig)
	}
	return expanded, nil
}

func loadSource(path string, lookupEnv func(string) (string, bool)) (gemel.Source, error) {
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return gemel.Source{}, fmt.Errorf("%w: source: %w", gemel.ErrInvalidConfig, err)
	}
	defer file.Close()
	source, err := parseSource(file, lookupEnv)
	if err != nil {
		return gemel.Source{}, fmt.Errorf("source %s: %w", path, err)
	}
	return source, nil
}

// parseSource decodes one source file; gemel.New checks what the file means.
func parseSource(r io.Reader, lookupEnv func(string) (string, bool)) (gemel.Source, error) {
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
		return gemel.Source{}, fmt.Errorf("%w: %w", gemel.ErrInvalidConfig, hideKeys(err))
	}
	if err := decoder.Decode(new(sourceFile)); !errors.Is(err, io.EOF) {
		return gemel.Source{}, fmt.Errorf("%w: more than one YAML document", gemel.ErrInvalidConfig)
	}
	source := gemel.Source{Name: file.Name}
	if file.MQTT != nil {
		source.MQTT = &gemel.MQTTSource{Topic: file.MQTT.Topic}
	}
	if file.Pull != nil {
		pull, err := expandPull(file.Pull.URL, file.Pull.Headers, lookupEnv)
		if err != nil {
			return gemel.Source{}, err
		}
		pull.Interval, pull.Timeout = file.Pull.Interval, file.Pull.Timeout
		source.Pull = &pull
	}
	if file.Push != nil {
		token, err := expandEnv(file.Push.Token, lookupEnv)
		if err != nil {
			return gemel.Source{}, fmt.Errorf("push token: %w", err)
		}
		source.Push = &gemel.PushSource{Token: token}
	}
	if file.Each != nil {
		source.Each = &gemel.Each{Type: file.Each.Type, EntityID: file.Each.Entity, ObservedAt: file.Each.ObservedAt, Measurements: file.Each.Measurements}
	}
	for _, r := range file.Readings {
		source.Readings = append(source.Readings, gemel.Reading{
			EntityID: r.Entity, Property: r.Property, Unit: r.Unit, Type: r.Type, Value: r.Value, ObservedAt: r.ObservedAt,
		})
	}
	return source, nil
}

func expandPull(rawURL string, headers map[string]string, lookupEnv func(string) (string, bool)) (gemel.PullSource, error) {
	expandedURL, err := expandEnv(rawURL, lookupEnv)
	if err != nil {
		return gemel.PullSource{}, fmt.Errorf("pull url: %w", err)
	}
	pull := gemel.PullSource{URL: expandedURL, Headers: make(map[string]string, len(headers))}
	for name, value := range headers {
		if pull.Headers[name], err = expandEnv(value, lookupEnv); err != nil {
			return gemel.PullSource{}, fmt.Errorf("pull header %q: %w", name, err)
		}
	}
	return pull, nil
}
