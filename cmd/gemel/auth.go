package main

import (
	"fmt"

	"go.yaml.in/yaml/v3"

	"github.com/CePseudoBE/gemel"
	"github.com/CePseudoBE/gemel/core"
)

type grantEntry struct {
	Role core.Role `yaml:"role"`
	// Under stays a node to tell "no under", which grants everything, from an under left empty by mistake.
	Under yaml.Node `yaml:"under"`
}

// authFile may hold ${NAME} in password hashes, tokens and the client secret.
type authFile struct {
	PublicURL string `yaml:"publicURL"`
	Users     []struct {
		Name         string       `yaml:"name"`
		PasswordHash string       `yaml:"passwordHash"`
		Grants       []grantEntry `yaml:"grants"`
	} `yaml:"users"`
	APIKeys []struct {
		Name   string       `yaml:"name"`
		Token  string       `yaml:"token"`
		Grants []grantEntry `yaml:"grants"`
	} `yaml:"apiKeys"`
	OIDC *struct {
		Issuer       string                  `yaml:"issuer"`
		ClientID     string                  `yaml:"clientID"`
		ClientSecret string                  `yaml:"clientSecret"`
		Scopes       []string                `yaml:"scopes"`
		GroupsClaim  string                  `yaml:"groupsClaim"`
		Users        map[string][]grantEntry `yaml:"users"`
		Groups       map[string][]grantEntry `yaml:"groups"`
	} `yaml:"oidc"`
}

func parseGrants(entries []grantEntry) ([]core.Grant, error) {
	grants := make([]core.Grant, 0, len(entries))
	for _, e := range entries {
		grant := core.Grant{Role: e.Role}
		if !e.Under.IsZero() {
			var under *core.EntityID
			if err := e.Under.Decode(&under); err != nil {
				return nil, fmt.Errorf("%w: grant under: %w", errInvalidConfigFile, err)
			}
			if under == nil || *under == (core.EntityID{}) {
				return nil, fmt.Errorf("%w: grant with an empty under; remove the key to grant everything", errInvalidConfigFile)
			}
			grant.Under = *under
		}
		grants = append(grants, grant)
	}
	return grants, nil
}

func parseGrantsByName(entries map[string][]grantEntry) (map[string][]core.Grant, error) {
	byName := make(map[string][]core.Grant, len(entries))
	for name, list := range entries {
		grants, err := parseGrants(list)
		if err != nil {
			return nil, fmt.Errorf("%q: %w", name, err)
		}
		byName[name] = grants
	}
	return byName, nil
}

// parseAuth rejects an auth key without content, such as one whose lines are commented out, since no auth opens the API.
func parseAuth(file *authFile, raw []byte) (*gemel.Auth, error) {
	if file != nil {
		return file.toGemel()
	}
	var keys struct {
		Auth yaml.Node `yaml:"auth"`
	}
	if err := yaml.Unmarshal(raw, &keys); err != nil {
		return nil, fmt.Errorf("%w: %w", errInvalidConfigFile, err)
	}
	if !keys.Auth.IsZero() {
		return nil, fmt.Errorf("%w: auth is empty; remove the key to leave the API open", errInvalidConfigFile)
	}
	return nil, nil
}

// toGemel converts what the file says; gemel.New checks what it means.
func (file authFile) toGemel() (*gemel.Auth, error) {
	auth := &gemel.Auth{PublicURL: file.PublicURL}
	for _, u := range file.Users {
		grants, err := parseGrants(u.Grants)
		if err != nil {
			return nil, fmt.Errorf("auth user %q: %w", u.Name, err)
		}
		auth.Users = append(auth.Users, gemel.User{Name: u.Name, PasswordHash: u.PasswordHash, Grants: grants})
	}
	for _, k := range file.APIKeys {
		grants, err := parseGrants(k.Grants)
		if err != nil {
			return nil, fmt.Errorf("auth API key %q: %w", k.Name, err)
		}
		auth.APIKeys = append(auth.APIKeys, gemel.APIKey{Name: k.Name, Token: k.Token, Grants: grants})
	}
	if file.OIDC == nil {
		return auth, nil
	}
	users, err := parseGrantsByName(file.OIDC.Users)
	if err != nil {
		return nil, fmt.Errorf("auth OIDC user %w", err)
	}
	groups, err := parseGrantsByName(file.OIDC.Groups)
	if err != nil {
		return nil, fmt.Errorf("auth OIDC group %w", err)
	}
	auth.OIDC = &gemel.OIDC{
		Issuer: file.OIDC.Issuer, ClientID: file.OIDC.ClientID, ClientSecret: file.OIDC.ClientSecret,
		Scopes: file.OIDC.Scopes, GroupsClaim: file.OIDC.GroupsClaim, Users: users, Groups: groups,
	}
	return auth, nil
}

func expandAuth(auth *gemel.Auth, lookupEnv func(string) (string, bool)) (err error) {
	for i := range auth.Users {
		u := &auth.Users[i]
		if u.PasswordHash, err = expandSetting(u.PasswordHash, lookupEnv); err != nil {
			return fmt.Errorf("auth user %q: %w", u.Name, err)
		}
	}
	for i := range auth.APIKeys {
		k := &auth.APIKeys[i]
		if k.Token, err = expandSetting(k.Token, lookupEnv); err != nil {
			return fmt.Errorf("auth API key %q: %w", k.Name, err)
		}
	}
	if auth.OIDC != nil {
		if auth.OIDC.ClientSecret, err = expandSetting(auth.OIDC.ClientSecret, lookupEnv); err != nil {
			return fmt.Errorf("auth OIDC client secret: %w", err)
		}
	}
	return nil
}
