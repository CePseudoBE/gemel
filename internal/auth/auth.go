// Package auth identifies who sends a request: a local user with a session, or a script with an API key.
package auth

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/CePseudoBE/gemel/core"
)

// ErrInvalidConfig reports a Config with a missing or inconsistent field.
var ErrInvalidConfig = errors.New("invalid auth config")

const (
	maxNameLen   = 64
	maxLoginBody = 8 << 10
	// Each password check keeps one core busy, so a flood of logins must not take them all.
	maxPasswordChecks = 2
	passwordCheckWait = 5 * time.Second
)

// Identity is who sends a request and what they may do.
type Identity struct {
	Name   string
	Grants []core.Grant
}

// User logs in with a name and a password.
type User struct {
	Name string
	// PasswordHash comes from HashPassword.
	PasswordHash string
	Grants       []core.Grant
}

// APIKey identifies a script by "Authorization: Bearer <Token>"; the caller validates the strength of Token.
type APIKey struct {
	Name   string
	Token  string
	Grants []core.Grant
}

// Config lists who may use the API; Now and Logger are required.
type Config struct {
	// PublicURL is the address users type, such as "https://twin.example.org"; http is accepted only for localhost.
	PublicURL string
	Users     []User
	APIKeys   []APIKey
	// OIDC is nil without a login provider.
	OIDC   *OIDC
	Now    func() time.Time
	Logger *slog.Logger
}

type account struct {
	hash     passwordHash
	identity Identity
}

// Auth identifies requests and serves the login pages.
type Auth struct {
	users          map[string]account
	apiKeys        map[[sha256.Size]byte]Identity
	sessions       *sessions
	passwordChecks chan struct{}
	publicURL      *url.URL
	oidc           *oidcLogin
	logger         *slog.Logger
}

// New validates cfg and returns an Auth without any session.
func New(cfg Config) (*Auth, error) {
	publicURL, err := parsePublicURL(cfg.PublicURL)
	if err != nil {
		return nil, err
	}
	if len(cfg.Users) == 0 && len(cfg.APIKeys) == 0 && cfg.OIDC == nil {
		return nil, fmt.Errorf("%w: no users, API keys or OIDC provider", ErrInvalidConfig)
	}
	a := &Auth{
		users:          make(map[string]account, len(cfg.Users)),
		apiKeys:        make(map[[sha256.Size]byte]Identity, len(cfg.APIKeys)),
		sessions:       newSessions(cfg.Now),
		passwordChecks: make(chan struct{}, maxPasswordChecks),
		publicURL:      publicURL,
		logger:         cfg.Logger,
	}
	if cfg.OIDC != nil {
		if a.oidc, err = newOIDCLogin(*cfg.OIDC, publicURL, cfg.Now); err != nil {
			return nil, err
		}
	}
	for _, u := range cfg.Users {
		if err := validateIdentity(u.Name, u.Grants); err != nil {
			return nil, fmt.Errorf("user %q: %w", u.Name, err)
		}
		if _, ok := a.users[u.Name]; ok {
			return nil, fmt.Errorf("%w: user %q declared twice", ErrInvalidConfig, u.Name)
		}
		hash, err := parseHash(u.PasswordHash)
		if err != nil {
			return nil, fmt.Errorf("%w: user %q: %w", ErrInvalidConfig, u.Name, err)
		}
		a.users[u.Name] = account{hash: hash, identity: Identity{Name: u.Name, Grants: u.Grants}}
	}
	names := make(map[string]bool, len(cfg.APIKeys))
	for _, k := range cfg.APIKeys {
		if err := validateIdentity(k.Name, k.Grants); err != nil {
			return nil, fmt.Errorf("API key %q: %w", k.Name, err)
		}
		tokenHash := sha256.Sum256([]byte(k.Token))
		if _, ok := a.apiKeys[tokenHash]; ok || names[k.Name] {
			return nil, fmt.Errorf("%w: API key %q has the name or the token of another key", ErrInvalidConfig, k.Name)
		}
		names[k.Name] = true
		a.apiKeys[tokenHash] = Identity{Name: k.Name, Grants: k.Grants}
	}
	return a, nil
}

func parsePublicURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || !isPrivate(u) || *u != (url.URL{Scheme: u.Scheme, Host: u.Host}) {
		return nil, fmt.Errorf("%w: public URL must be like https://twin.example.org, without a path; http works only for localhost", ErrInvalidConfig)
	}
	return u, nil
}

// isPrivate reports whether nobody on the network can read what is sent to u.
func isPrivate(u *url.URL) bool {
	host := u.Hostname()
	return u.Scheme == "https" && host != "" || u.Scheme == "http" && (host == "localhost" || net.ParseIP(host).IsLoopback())
}

func validateIdentity(name string, grants []core.Grant) error {
	if name == "" || len(name) > maxNameLen || strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return fmt.Errorf("%w: name must be 1 to %d printable bytes", ErrInvalidConfig, maxNameLen)
	}
	return validateGrants(grants)
}

func validateGrants(grants []core.Grant) error {
	if len(grants) == 0 {
		return fmt.Errorf("%w: no grants", ErrInvalidConfig)
	}
	for _, g := range grants {
		if err := core.ValidateGrant(g); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidConfig, err)
		}
	}
	return nil
}

// Identify returns who sent r. A request with an Authorization header is judged on it alone, never on its cookie.
func (a *Auth) Identify(r *http.Request) (Identity, bool) {
	if header := r.Header.Get("Authorization"); header != "" {
		scheme, token, _ := strings.Cut(header, " ")
		if !strings.EqualFold(scheme, "Bearer") {
			return Identity{}, false
		}
		identity, ok := a.apiKeys[sha256.Sum256([]byte(token))]
		return identity, ok
	}
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return Identity{}, false
	}
	return a.sessions.find(cookie.Value)
}

// sessionCookie has the __Host- prefix so that a sibling subdomain cannot plant a session.
const sessionCookie = "__Host-gemel-session"

func setCookie(w http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

// Handler serves /login, the OIDC routes below it and POST /logout, and refuses forms sent by other sites.
func (a *Auth) Handler() (http.Handler, error) {
	protection := http.NewCrossOriginProtection()
	// Behind a proxy that rewrites Host, the Origin header matches only the public URL.
	if err := protection.AddTrustedOrigin(a.publicURL.String()); err != nil {
		return nil, fmt.Errorf("%w: public URL: %w", ErrInvalidConfig, err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) { a.writeLogin(w, r, http.StatusOK, "") })
	mux.HandleFunc("POST /login", a.login)
	mux.HandleFunc("POST /logout", a.logout)
	if a.oidc != nil {
		mux.HandleFunc("GET /login/oidc", a.startOIDC)
		mux.HandleFunc("GET /login/oidc/callback", a.finishOIDC)
	}
	return protection.Handler(mux), nil
}

//go:embed login.html
var loginHTML string

var loginPage = template.Must(template.New("login").Parse(loginHTML))

func (a *Auth) writeLogin(w http.ResponseWriter, r *http.Request, status int, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	identity, _ := a.Identify(r)
	data := struct {
		Error     string
		Name      string
		Passwords bool
		OIDC      bool
	}{Error: message, Name: identity.Name, Passwords: len(a.users) > 0, OIDC: a.oidc != nil}
	if err := loginPage.Execute(w, data); err != nil {
		a.logger.ErrorContext(r.Context(), "write login page", "err", err)
	}
}

func (a *Auth) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxLoginBody)
	if err := r.ParseForm(); err != nil {
		a.writeLogin(w, r, http.StatusBadRequest, "The form could not be read.")
		return
	}
	identity, ok, err := a.checkPassword(r.Context(), r.PostForm.Get("name"), r.PostForm.Get("password"))
	switch {
	case err != nil:
		a.logger.WarnContext(r.Context(), "password not checked", "err", err)
		a.writeLogin(w, r, http.StatusServiceUnavailable, "Too many logins at once, try again in a moment.")
	case !ok:
		// The name is left out: people sometimes type their password there.
		a.logger.WarnContext(r.Context(), "login refused", "remote", r.RemoteAddr)
		a.writeLogin(w, r, http.StatusUnauthorized, "Wrong name or password.")
	default:
		a.startSession(w, r, identity)
	}
}

func (a *Auth) startSession(w http.ResponseWriter, r *http.Request, identity Identity) {
	a.endSession(r)
	setCookie(w, sessionCookie, a.sessions.create(identity), int(sessionTTL.Seconds()))
	a.logger.InfoContext(r.Context(), "login", "name", identity.Name)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// checkPassword hashes for an unknown name too, so that the response time does not tell which names exist.
func (a *Auth) checkPassword(ctx context.Context, name, password string) (Identity, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, passwordCheckWait)
	defer cancel()
	select {
	case a.passwordChecks <- struct{}{}:
		defer func() { <-a.passwordChecks }()
	case <-ctx.Done():
		return Identity{}, false, fmt.Errorf("wait for another password check: %w", ctx.Err())
	}
	user, known := a.users[name]
	if !known {
		user.hash = passwordHash{salt: make([]byte, saltLen), key: make([]byte, sha256.Size)}
	}
	matches, err := user.hash.matches(password)
	if err != nil || !matches || !known {
		return Identity{}, false, err
	}
	return user.identity, true, nil
}

func (a *Auth) endSession(r *http.Request) {
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		a.sessions.remove(cookie.Value)
	}
}

func (a *Auth) logout(w http.ResponseWriter, r *http.Request) {
	a.endSession(r)
	setCookie(w, sessionCookie, "", -1)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
