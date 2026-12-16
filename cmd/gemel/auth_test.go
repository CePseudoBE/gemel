package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel"
	"github.com/CePseudoBE/gemel/core"
)

const authYAML = `
auth:
  publicURL: https://twin.test
  users:
    - name: ada
      passwordHash: ${ADA_HASH}
      grants: [{role: admin}]
  apiKeys:
    - name: export
      token: ${EXPORT_TOKEN}
      grants: [{role: viewer, under: "urn:ngsi-ld:Floor:1"}]
  oidc:
    issuer: https://login.test
    clientID: gemel
    clientSecret: ${CLIENT_SECRET}
    scopes: [groups]
    groupsClaim: roles
    users:
      ada@example.org: [{role: admin}]
    groups:
      staff: [{role: viewer, under: "urn:ngsi-ld:Floor:1"}]
`

func TestLoadConfigReadsAuth(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gemel.yaml")
	if err := os.WriteFile(path, []byte(validYAML+authYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"ADA_HASH": "pbkdf2-sha256$600000$c2FsdA$a2V5", "EXPORT_TOKEN": "export-token-0123456789", "CLIENT_SECRET": "s3cret$x",
	}
	cfg, err := loadConfig(path, time.Now(), func(name string) (string, bool) { value, ok := env[name]; return value, ok })
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}
	floor, err := core.ParseEntityID("urn:ngsi-ld:Floor:1")
	if err != nil {
		t.Fatal(err)
	}
	admin, onFloor := []core.Grant{{Role: core.RoleAdmin}}, []core.Grant{{Role: core.RoleViewer, Under: floor}}
	want := &gemel.Auth{
		PublicURL: "https://twin.test",
		Users:     []gemel.User{{Name: "ada", PasswordHash: env["ADA_HASH"], Grants: admin}},
		APIKeys:   []gemel.APIKey{{Name: "export", Token: env["EXPORT_TOKEN"], Grants: onFloor}},
		OIDC: &gemel.OIDC{
			Issuer: "https://login.test", ClientID: "gemel", ClientSecret: env["CLIENT_SECRET"],
			Scopes: []string{"groups"}, GroupsClaim: "roles",
			Users: map[string][]core.Grant{"ada@example.org": admin}, Groups: map[string][]core.Grant{"staff": onFloor},
		},
	}
	if !reflect.DeepEqual(cfg.Gemel.Auth, want) {
		t.Errorf("Auth = %+v, want %+v", cfg.Gemel.Auth, want)
	}

	for name := range env {
		lookup := func(asked string) (string, bool) {
			if asked == name {
				return "", true
			}
			value, ok := env[asked]
			return value, ok
		}
		if _, err := loadConfig(path, time.Now(), lookup); !errors.Is(err, gemel.ErrInvalidConfig) {
			t.Errorf("loadConfig() with an empty %s error = %v, want ErrInvalidConfig", name, err)
		}
	}
}

func TestYAMLErrorsHideSecretsReadAsKeys(t *testing.T) {
	const secret = "S3CRETS3CRETS3CRET"
	configs := map[string]string{
		"API key":       "auth:\n  apiKeys:\n    - {name: export, token:" + secret + ", grants: []}\n",
		"client secret": "auth:\n  oidc: {clientID: g, clientSecret:" + secret + "}\n",
		"token alone":   "auth:\n  apiKeys:\n    - " + secret + ": [{role: viewer}]\n",
		"same twice":    "auth:\n  apiKeys:\n    - {" + secret + ": 1, " + secret + ": 2}\n",
	}
	for name, yaml := range configs {
		if _, err := parseConfig(strings.NewReader(validYAML + yaml)); !errors.Is(err, errInvalidConfigFile) || strings.Contains(err.Error(), secret) {
			t.Errorf("%s: parseConfig() error = %v, want errInvalidConfigFile without the secret", name, err)
		}
	}
	source := "name: lab\npush: {token:" + secret + "}\n"
	if _, err := parseSource(strings.NewReader(source), noEnv); !errors.Is(err, gemel.ErrInvalidConfig) || strings.Contains(err.Error(), secret) {
		t.Errorf("parseSource() error = %v, want ErrInvalidConfig without the secret", err)
	}
	if _, err := parseConfig(strings.NewReader(validYAML + "statustoken: x\n")); err == nil || !strings.Contains(err.Error(), "line 13") || !strings.Contains(err.Error(), "statustoken") {
		t.Errorf("parseConfig() error = %v, want the line and the name of a misspelled key", err)
	}
}

func TestParseConfigRejectsAmbiguousAuth(t *testing.T) {
	const under = `under: "urn:ngsi-ld:Floor:1"`
	tests := []struct {
		name string
		yaml string
	}{
		{"auth with every line commented out", "auth:\n  # publicURL: https://twin.test\n"},
		{"null auth", "auth: ~\n"},
		{"unknown key", strings.Replace(authYAML, "apiKeys:", "apikeys:", 1)},
		{"under without a value", strings.Replace(authYAML, under, "under: ", 1)},
		{"null under", strings.Replace(authYAML, under, "under: null", 1)},
		{"empty under", strings.Replace(authYAML, under, `under: ""`, 1)},
		{"invalid under", strings.Replace(authYAML, under, "under: floor-1", 1)},
		{"list under", strings.Replace(authYAML, under, "under: []", 1)},
		{"misspelled under", strings.Replace(authYAML, under, strings.Replace(under, "under", "Under", 1), 1)},
		{"empty under of a group", strings.Replace(authYAML, `staff: [{role: viewer, `+under, `staff: [{role: viewer, under: `, 1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if cfg, err := parseConfig(strings.NewReader(validYAML + tt.yaml)); !errors.Is(err, errInvalidConfigFile) {
				t.Errorf("parseConfig() = %+v, %v, want errInvalidConfigFile", cfg.Gemel.Auth, err)
			}
		})
	}
}
