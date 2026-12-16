package auth_test

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/auth"
)

const (
	password = "correct horse battery"
	apiToken = "api-token-0123456789"
)

// Hashing is slow by design, so the tests share one hash.
var passwordHash = sync.OnceValues(func() (string, error) { return auth.HashPassword(password) })

type harness struct {
	auth    *auth.Auth
	handler http.Handler
	now     time.Time
	logs    strings.Builder
}

func validConfig(t *testing.T) auth.Config {
	t.Helper()
	hash, err := passwordHash()
	if err != nil {
		t.Fatal(err)
	}
	viewer := []core.Grant{{Role: core.RoleViewer}}
	return auth.Config{
		PublicURL: "https://twin.test",
		Users:     []auth.User{{Name: "ada", PasswordHash: hash, Grants: viewer}},
		APIKeys:   []auth.APIKey{{Name: "export", Token: apiToken, Grants: viewer}},
		Now:       time.Now,
		Logger:    slog.New(slog.DiscardHandler),
	}
}

func newHarness(t *testing.T, publicURL string) *harness {
	t.Helper()
	cfg := validConfig(t)
	cfg.PublicURL = publicURL
	return newHarnessWith(t, cfg)
}

func newHarnessWith(t *testing.T, cfg auth.Config) *harness {
	t.Helper()
	h := &harness{now: time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)}
	cfg.Now = func() time.Time { return h.now }
	cfg.Logger = slog.New(slog.NewTextHandler(&h.logs, nil))
	var err error
	if h.auth, err = auth.New(cfg); err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if h.handler, err = h.auth.Handler(); err != nil {
		t.Fatalf("Handler() error = %v", err)
	}
	return h
}

func (h *harness) post(t *testing.T, path string, form url.Values, modify func(*http.Request)) *http.Response {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://twin.test"+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://twin.test")
	if modify != nil {
		modify(req)
	}
	recorder := httptest.NewRecorder()
	h.handler.ServeHTTP(recorder, req)
	return recorder.Result()
}

func (h *harness) login(t *testing.T) *http.Cookie {
	t.Helper()
	resp := h.post(t, "/login", url.Values{"name": {"ada"}, "password": {password}}, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" || len(resp.Cookies()) != 1 {
		t.Fatalf("login = %d to %q with cookies %v, want a redirect to / with one cookie", resp.StatusCode, resp.Header.Get("Location"), resp.Cookies())
	}
	return resp.Cookies()[0]
}

func (h *harness) identify(t *testing.T, cookie *http.Cookie, authorization string) (auth.Identity, bool) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", http.NoBody)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	return h.auth.Identify(req)
}

func TestLoginStartsASessionThatExpires(t *testing.T) {
	h := newHarness(t, "https://twin.test")
	cookie := h.login(t)
	if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" || !strings.HasPrefix(cookie.Name, "__Host-") {
		t.Errorf("cookie = %v, want a __Host- cookie that is HttpOnly, Secure and SameSite=Lax", cookie)
	}
	if identity, ok := h.identify(t, cookie, ""); !ok || identity.Name != "ada" || len(identity.Grants) != 1 {
		t.Errorf("Identify() = %+v, %v, want ada with one grant", identity, ok)
	}
	h.now = h.now.Add(12*time.Hour - time.Second)
	if _, ok := h.identify(t, cookie, ""); !ok {
		t.Error("the session ended before 12 hours")
	}
	h.now = h.now.Add(time.Second)
	if _, ok := h.identify(t, cookie, ""); ok {
		t.Error("the session still works after 12 hours")
	}
}

func TestNewAcceptsPlainHTTPForLocalhost(t *testing.T) {
	for _, publicURL := range []string{"http://localhost:8080", "http://127.0.0.1:8080", "http://[::1]:8080"} {
		cfg := validConfig(t)
		cfg.PublicURL = publicURL
		if _, err := auth.New(cfg); err != nil {
			t.Errorf("New() with %s error = %v", publicURL, err)
		}
	}
}

func TestLoginRefused(t *testing.T) {
	h := newHarness(t, "https://twin.test")
	credentials := url.Values{"name": {"ada"}, "password": {password}}
	tests := []struct {
		name   string
		form   url.Values
		modify func(*http.Request)
		want   int
	}{
		{name: "wrong password", form: url.Values{"name": {"ada"}, "password": {"s3cret-but-wrong"}}, want: http.StatusUnauthorized},
		{name: "unknown user", form: url.Values{"name": {"s3cret-name"}, "password": {password}}, want: http.StatusUnauthorized},
		{name: "empty form", form: url.Values{}, want: http.StatusUnauthorized},
		{name: "password too long", form: url.Values{"name": {"ada"}, "password": {strings.Repeat("a", 2000)}}, want: http.StatusUnauthorized},
		{name: "body too large", form: url.Values{"name": {strings.Repeat("a", 10_000)}}, want: http.StatusBadRequest},
		{name: "credentials in the URL", form: url.Values{}, modify: func(r *http.Request) { r.URL.RawQuery = credentials.Encode() }, want: http.StatusUnauthorized},
		{name: "form of another site", form: credentials, modify: func(r *http.Request) {
			r.Header.Set("Origin", "https://evil.test")
			r.Header.Set("Sec-Fetch-Site", "cross-site")
		}, want: http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.post(t, "/login", tt.form, tt.modify)
			defer resp.Body.Close()
			if resp.StatusCode != tt.want || len(resp.Cookies()) != 0 {
				t.Errorf("login = %d with cookies %v, want %d without any", resp.StatusCode, resp.Cookies(), tt.want)
			}
		})
	}
	if logs := h.logs.String(); strings.Contains(logs, "s3cret") {
		t.Errorf("the logs hold what the user typed:\n%s", logs)
	}
}

func TestLoginBehindAProxyThatRewritesHost(t *testing.T) {
	h := newHarness(t, "https://twin.test")
	resp := h.post(t, "/login", url.Values{"name": {"ada"}, "password": {password}}, func(r *http.Request) { r.Host = "127.0.0.1:8080" })
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Errorf("login = %d, want 303", resp.StatusCode)
	}
}

func TestLogoutEndsTheSession(t *testing.T) {
	h := newHarness(t, "https://twin.test")
	cookie := h.login(t)
	resp := h.post(t, "/logout", nil, func(r *http.Request) { r.AddCookie(cookie) })
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || len(resp.Cookies()) != 1 || resp.Cookies()[0].MaxAge >= 0 {
		t.Errorf("logout = %d with cookies %v, want a redirect that deletes the cookie", resp.StatusCode, resp.Cookies())
	}
	if _, ok := h.identify(t, cookie, ""); ok {
		t.Error("the old cookie still works after logout")
	}
}

func TestNewLoginEndsThePreviousSession(t *testing.T) {
	h := newHarness(t, "https://twin.test")
	first := h.login(t)
	resp := h.post(t, "/login", url.Values{"name": {"ada"}, "password": {password}}, func(r *http.Request) { r.AddCookie(first) })
	defer resp.Body.Close()
	if _, ok := h.identify(t, first, ""); ok {
		t.Error("the previous session still works")
	}
	if _, ok := h.identify(t, resp.Cookies()[0], ""); !ok {
		t.Error("the new session does not work")
	}
}

func TestIdentifyAPIKeys(t *testing.T) {
	h := newHarness(t, "https://twin.test")
	cookie := h.login(t)
	tests := []struct {
		name          string
		authorization string
		cookie        *http.Cookie
		want          string
	}{
		{name: "valid key", authorization: "Bearer " + apiToken, want: "export"},
		{name: "scheme in lower case", authorization: "bearer " + apiToken, want: "export"},
		{name: "wrong key", authorization: "Bearer wrong-token-0123456789"},
		{name: "no token", authorization: "Bearer"},
		{name: "other scheme", authorization: "Basic " + apiToken},
		{name: "wrong key with a valid cookie", authorization: "Bearer wrong-token-0123456789", cookie: cookie},
		{name: "key as a cookie", cookie: &http.Cookie{Name: cookie.Name, Value: apiToken}},
		{name: "nothing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			identity, ok := h.identify(t, tt.cookie, tt.authorization)
			if identity.Name != tt.want || ok != (tt.want != "") {
				t.Errorf("Identify() = %+v, %v, want %q", identity, ok, tt.want)
			}
		})
	}
}

func TestLoginPageOffersLogout(t *testing.T) {
	h := newHarness(t, "https://twin.test")
	cookie := h.login(t)
	for _, loggedIn := range []bool{true, false} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/login", http.NoBody)
		if loggedIn {
			req.AddCookie(cookie)
		}
		recorder := httptest.NewRecorder()
		h.handler.ServeHTTP(recorder, req)
		if offered := strings.Contains(recorder.Body.String(), `action="/logout"`); offered != loggedIn {
			t.Errorf("logged in %v: logout offered %v", loggedIn, offered)
		}
	}
}

func TestLoginPage(t *testing.T) {
	h := newHarness(t, "https://twin.test")
	recorder := httptest.NewRecorder()
	h.handler.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/login", http.NoBody))
	csp := recorder.Header().Get("Content-Security-Policy")
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `action="/login"`) || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("GET /login = %d with CSP %q:\n%s", recorder.Code, csp, recorder.Body)
	}
}

func TestNewRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*auth.Config)
	}{
		{"no public URL", func(c *auth.Config) { c.PublicURL = "" }},
		{"public URL without a scheme", func(c *auth.Config) { c.PublicURL = "twin.test" }},
		{"public URL with a path", func(c *auth.Config) { c.PublicURL = "https://twin.test/gemel" }},
		{"public URL with a password", func(c *auth.Config) { c.PublicURL = "https://a:s3cret@twin.test" }},
		{"plain http beyond localhost", func(c *auth.Config) { c.PublicURL = "http://192.168.1.10:8080" }},
		{"public URL with another scheme", func(c *auth.Config) { c.PublicURL = "ftp://twin.test" }},
		{"nobody", func(c *auth.Config) { c.Users, c.APIKeys = nil, nil }},
		{"user without a name", func(c *auth.Config) { c.Users[0].Name = "" }},
		{"name with a control character", func(c *auth.Config) { c.Users[0].Name = "a\nb" }},
		{"user declared twice", func(c *auth.Config) { c.Users = append(c.Users, c.Users[0]) }},
		{"clear text password", func(c *auth.Config) { c.Users[0].PasswordHash = "s3cret" }},
		{"weaker hash", func(c *auth.Config) {
			c.Users[0].PasswordHash = strings.Replace(c.Users[0].PasswordHash, "$600000$", "$1$", 1)
		}},
		{"user without grants", func(c *auth.Config) { c.Users[0].Grants = nil }},
		{"unknown role", func(c *auth.Config) { c.APIKeys[0].Grants = []core.Grant{{Role: "root"}} }},
		{"token used twice", func(c *auth.Config) {
			c.APIKeys = append(c.APIKeys, auth.APIKey{Name: "other", Token: apiToken, Grants: c.APIKeys[0].Grants})
		}},
		{"key name used twice", func(c *auth.Config) {
			c.APIKeys = append(c.APIKeys, auth.APIKey{Name: "export", Token: "other-token-0123456789", Grants: c.APIKeys[0].Grants})
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig(t)
			tt.mutate(&cfg)
			_, err := auth.New(cfg)
			if !errors.Is(err, auth.ErrInvalidConfig) {
				t.Fatalf("New() error = %v, want ErrInvalidConfig", err)
			}
			if strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), apiToken) {
				t.Errorf("New() error = %v, want it without secrets", err)
			}
		})
	}
}

func TestHashPassword(t *testing.T) {
	first, err := passwordHash()
	if err != nil {
		t.Fatal(err)
	}
	second, err := auth.HashPassword(password)
	if err != nil || first == second {
		t.Errorf("HashPassword() = %q, %v, want a different salt each time", second, err)
	}
	for _, bad := range []string{"", "short", strings.Repeat("a", 1025)} {
		if _, err := auth.HashPassword(bad); !errors.Is(err, auth.ErrPasswordLength) {
			t.Errorf("HashPassword() of %d bytes error = %v, want ErrPasswordLength", len(bad), err)
		}
	}
}
