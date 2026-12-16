package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/CePseudoBE/gemel/core"
)

const (
	oidcCookie   = "__Host-gemel-oidc"
	oidcLoginTTL = 10 * time.Minute
	// Anyone can trigger calls with the client secret, so a flood must not get Gemel blocked by the provider.
	maxOIDCCalls = 8
	maxLogText   = 300
	// All the calls of one login must end before the 10 s write timeout of the server.
	oidcTimeout       = 8 * time.Second
	defaultGroupClaim = "groups"
)

var (
	errNoGrant       = errors.New("no grant for this account")
	errTokenRejected = errors.New("ID token rejected")
	errBusy          = errors.New("too many OIDC logins at once")
)

// OIDC lets people log in through an OpenID Connect provider, which must allow the callback <PublicURL>/login/oidc/callback.
type OIDC struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	// Scopes are requested on top of "openid" and "email"; some providers need "groups".
	Scopes []string
	// GroupsClaim is the ID token claim that lists groups, "groups" by default.
	GroupsClaim string
	// Users maps an exact verified email, or the "sub" claim for a key without "@", to grants.
	Users map[string][]core.Grant
	// Groups maps an exact group name to grants, added to those of the user.
	Groups map[string][]core.Grant
}

type oidcProvider struct {
	oauth    *oauth2.Config
	verifier *oidc.IDTokenVerifier
}

type oidcLogin struct {
	config      OIDC
	redirectURL string
	now         func() time.Time
	client      *http.Client
	timeout     time.Duration
	slots       chan struct{}
	provider    atomic.Pointer[oidcProvider]
}

func newOIDCLogin(cfg OIDC, publicURL *url.URL, now func() time.Time) (*oidcLogin, error) {
	issuer, err := url.Parse(cfg.Issuer)
	if err != nil || !isPrivate(issuer) || issuer.User != nil || issuer.RawQuery != "" || issuer.Fragment != "" {
		return nil, fmt.Errorf("%w: OIDC issuer must be like https://login.example.org; http works only for localhost", ErrInvalidConfig)
	}
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		return nil, fmt.Errorf("%w: OIDC client ID and client secret are required", ErrInvalidConfig)
	}
	if len(cfg.Users) == 0 && len(cfg.Groups) == 0 {
		return nil, fmt.Errorf("%w: OIDC grants nothing to any user or group", ErrInvalidConfig)
	}
	for _, grantsByName := range []map[string][]core.Grant{cfg.Users, cfg.Groups} {
		for name, grants := range grantsByName {
			if name == "" {
				return nil, fmt.Errorf("%w: OIDC user or group without a name", ErrInvalidConfig)
			}
			if err := validateGrants(grants); err != nil {
				return nil, fmt.Errorf("OIDC user or group %q: %w", name, err)
			}
		}
	}
	switch cfg.GroupsClaim {
	case "":
		cfg.GroupsClaim = defaultGroupClaim
	case "email":
		return nil, fmt.Errorf("%w: OIDC groups claim cannot be email, which may be unverified; list the people under users", ErrInvalidConfig)
	}
	return &oidcLogin{
		config:      cfg,
		redirectURL: publicURL.String() + "/login/oidc/callback",
		now:         now,
		client: &http.Client{
			Timeout: oidcTimeout,
			// A redirect could carry the code and the client secret to another host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirect refused") },
		},
		timeout: oidcTimeout,
		slots:   make(chan struct{}, maxOIDCCalls),
	}, nil
}

// begin returns a context that bounds the provider calls of one request, or errBusy when too many requests make some.
// The client has its own limit because key fetches outlive the request.
func (o *oidcLogin) begin(ctx context.Context) (context.Context, context.CancelFunc, error) {
	select {
	case o.slots <- struct{}{}:
	default:
		return nil, nil, errBusy
	}
	ctx, cancel := context.WithTimeout(oidc.ClientContext(ctx, o.client), o.timeout)
	return ctx, func() { cancel(); <-o.slots }, nil
}

// discover asks the provider for its endpoints on the first login, so that Gemel starts while the provider is down.
func (o *oidcLogin) discover(ctx context.Context) (*oidcProvider, error) {
	if p := o.provider.Load(); p != nil {
		return p, nil
	}
	discovered, err := oidc.NewProvider(ctx, o.config.Issuer)
	if err != nil {
		return nil, fmt.Errorf("discover OIDC provider: %w", err)
	}
	var keys struct {
		URL string `json:"jwks_uri"`
	}
	if err := discovered.Claims(&keys); err != nil {
		return nil, fmt.Errorf("discover OIDC provider: %w", err)
	}
	for _, raw := range []string{discovered.Endpoint().AuthURL, discovered.Endpoint().TokenURL, keys.URL} {
		if u, err := url.Parse(raw); err != nil || !isPrivate(u) {
			return nil, errors.New("the OIDC provider announces an endpoint that is missing or not https")
		}
	}
	p := &oidcProvider{
		oauth: &oauth2.Config{
			ClientID:     o.config.ClientID,
			ClientSecret: o.config.ClientSecret,
			Endpoint:     discovered.Endpoint(),
			RedirectURL:  o.redirectURL,
			Scopes:       append([]string{oidc.ScopeOpenID, "email"}, o.config.Scopes...),
		},
		verifier: discovered.Verifier(&oidc.Config{ClientID: o.config.ClientID, Now: o.now}),
	}
	o.provider.Store(p)
	return p, nil
}

// identify exchanges the code for an ID token and returns the person it names, with errNoGrant when nothing is granted.
func (o *oidcLogin) identify(ctx context.Context, code, nonce, verifier string) (Identity, error) {
	ctx, end, err := o.begin(ctx)
	if err != nil {
		return Identity{}, err
	}
	defer end()
	p, err := o.discover(ctx)
	if err != nil {
		return Identity{}, err
	}
	token, err := p.oauth.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if refused, ok := errors.AsType[*oauth2.RetrieveError](err); ok {
		// The full error holds the answer of the provider, which may repeat what was sent.
		return Identity{}, fmt.Errorf("exchange code: %s %q", refused.Response.Status, refused.ErrorCode)
	}
	if err != nil {
		return Identity{}, fmt.Errorf("exchange code: %w", err)
	}
	raw, _ := token.Extra("id_token").(string)
	idToken, err := p.verifier.Verify(ctx, raw)
	if err != nil {
		return Identity{}, fmt.Errorf("%w: %w", errTokenRejected, err)
	}
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(nonce)) != 1 {
		return Identity{}, fmt.Errorf("%w: nonce of another login", errTokenRejected)
	}
	if idToken.Subject == "" {
		return Identity{}, fmt.Errorf("%w: no subject", errTokenRejected)
	}
	var claims map[string]any
	if err := idToken.Claims(&claims); err != nil {
		return Identity{}, fmt.Errorf("%w: %w", errTokenRejected, err)
	}
	identity := o.identity(idToken.Subject, claims)
	if len(identity.Grants) == 0 {
		return identity, errNoGrant
	}
	return identity, nil
}

func (o *oidcLogin) identity(subject string, claims map[string]any) Identity {
	identity := Identity{Name: subject}
	// A subject that looks like an email proves nothing about that email.
	if !strings.Contains(subject, "@") {
		identity.Grants = append(identity.Grants, o.config.Users[subject]...)
	}
	email, _ := claims["email"].(string)
	if verified, _ := claims["email_verified"].(bool); verified && strings.Contains(email, "@") {
		identity.Name = email
		identity.Grants = append(identity.Grants, o.config.Users[email]...)
	}
	switch groups := claims[o.config.GroupsClaim].(type) {
	case string:
		identity.Grants = append(identity.Grants, o.config.Groups[groups]...)
	case []any:
		for _, group := range groups {
			name, _ := group.(string)
			identity.Grants = append(identity.Grants, o.config.Groups[name]...)
		}
	}
	return identity
}

// shorten bounds what anonymous callers and the provider can write to the logs.
func shorten(text string) string {
	return text[:min(len(text), maxLogText)]
}

func (a *Auth) oidcFailed(w http.ResponseWriter, r *http.Request, err error) {
	a.logger.ErrorContext(r.Context(), "OIDC login failed", "err", shorten(err.Error()))
	if errors.Is(err, errBusy) {
		a.writeLogin(w, r, http.StatusServiceUnavailable, "Too many logins at once, try again in a moment.")
		return
	}
	a.writeLogin(w, r, http.StatusBadGateway, "The login provider refused or did not answer, try again.")
}

// providerForStart takes a slot only until the provider is known, so that later logins start without any call.
func (o *oidcLogin) providerForStart(ctx context.Context) (*oidcProvider, error) {
	if p := o.provider.Load(); p != nil {
		return p, nil
	}
	ctx, end, err := o.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer end()
	return o.discover(ctx)
}

func (a *Auth) startOIDC(w http.ResponseWriter, r *http.Request) {
	// Another site could otherwise replace the current session through a provider that asks nothing.
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	p, err := a.oidc.providerForStart(r.Context())
	if err != nil {
		a.oidcFailed(w, r, err)
		return
	}
	state, nonce, verifier := rand.Text(), rand.Text(), oauth2.GenerateVerifier()
	setCookie(w, oidcCookie, strings.Join([]string{state, nonce, verifier}, "."), int(oidcLoginTTL.Seconds()))
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, p.oauth.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), http.StatusSeeOther)
}

func (a *Auth) finishOIDC(w http.ResponseWriter, r *http.Request) {
	nonce, verifier, ok := checkState(r)
	if ok {
		setCookie(w, oidcCookie, "", -1)
	}
	query := r.URL.Query()
	if code := query.Get("code"); !ok || code == "" {
		a.logger.WarnContext(r.Context(), "OIDC login refused", "known_state", ok, "provider_error", shorten(query.Get("error")))
		a.writeLogin(w, r, http.StatusBadRequest, "This login was cancelled or is too old, try again.")
		return
	}
	identity, err := a.oidc.identify(r.Context(), query.Get("code"), nonce, verifier)
	switch {
	case errors.Is(err, errNoGrant):
		a.logger.WarnContext(r.Context(), "OIDC login without a grant", "name", shorten(identity.Name))
		a.writeLogin(w, r, http.StatusForbidden, "Your account has no access to this twin. Ask its administrator.")
	case errors.Is(err, errTokenRejected):
		a.logger.WarnContext(r.Context(), "OIDC login refused", "err", shorten(err.Error()))
		a.writeLogin(w, r, http.StatusUnauthorized, "The login could not be verified, try again.")
	case err != nil:
		a.oidcFailed(w, r, err)
	default:
		a.startSession(w, r, identity)
	}
}

// checkState returns the secrets of the login that this browser started, if the request belongs to it.
func checkState(r *http.Request) (nonce, verifier string, ok bool) {
	cookie, err := r.Cookie(oidcCookie)
	if err != nil {
		return "", "", false
	}
	parts := strings.Split(cookie.Value, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" ||
		subtle.ConstantTimeCompare([]byte(parts[0]), []byte(r.URL.Query().Get("state"))) != 1 {
		return "", "", false
	}
	return parts[1], parts[2], true
}
