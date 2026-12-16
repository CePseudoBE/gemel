package auth_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/coreos/go-oidc/v3/oidc/oidctest"
	"golang.org/x/oauth2"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/auth"
)

const (
	clientID     = "gemel"
	clientSecret = "s3cret-client"
	callback     = "/login/oidc/callback"
)

var (
	viewer = core.Grant{Role: core.RoleViewer}
	admin  = core.Grant{Role: core.RoleAdmin}
)

// issuer is an OIDC provider that logs everyone in with the claims of the test.
type issuer struct {
	url       string
	key       *ecdsa.PrivateKey
	claims    map[string]any
	signWith  *ecdsa.PrivateKey
	refuse    bool
	challenge string

	discoveries atomic.Int64
}

func newKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func newIssuer(t *testing.T) *issuer {
	t.Helper()
	key := newKey(t)
	i := &issuer{key: key, signWith: key}
	provider := &oidctest.Server{
		PublicKeys: []oidctest.PublicKey{{PublicKey: key.Public(), KeyID: "k1", Algorithm: oidc.ES256}},
		Algorithms: []string{oidc.ES256},
	}
	mux := http.NewServeMux()
	mux.Handle("/", provider)
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		i.discoveries.Add(1)
		provider.ServeHTTP(w, r)
	})
	mux.HandleFunc("POST /token", i.token)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	provider.SetIssuer(server.URL)
	i.url = server.URL
	return i
}

func (i *issuer) token(w http.ResponseWriter, r *http.Request) {
	id, secret, _ := r.BasicAuth()
	if i.refuse || id != clientID || secret != clientSecret || r.PostFormValue("code") != "the-code" ||
		oauth2.S256ChallengeFromVerifier(r.PostFormValue("code_verifier")) != i.challenge {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"` + clientSecret + `"}`))
		return
	}
	claims, err := json.Marshal(i.claims)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": "unused", "token_type": "Bearer",
		"id_token": oidctest.SignIDToken(i.signWith, "k1", oidc.ES256, string(claims)),
	})
}

func newOIDCHarness(t *testing.T, i *issuer) *harness {
	t.Helper()
	cfg := validConfig(t)
	cfg.OIDC = &auth.OIDC{
		Issuer: i.url, ClientID: clientID, ClientSecret: clientSecret,
		Users: map[string][]core.Grant{
			"ada@example.org": {admin},
			"subject-1":       {viewer},
		},
		Groups: map[string][]core.Grant{"staff": {viewer}, "admins": {admin}},
	}
	return newHarnessWith(t, cfg)
}

func (h *harness) get(t *testing.T, target string, cookies ...*http.Cookie) *http.Response {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://twin.test"+target, http.NoBody)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	recorder := httptest.NewRecorder()
	h.handler.ServeHTTP(recorder, req)
	return recorder.Result()
}

// start begins a login and returns its cookie and the parameters sent to the provider.
func (h *harness) start(t *testing.T, i *issuer) (*http.Cookie, url.Values) {
	t.Helper()
	resp := h.get(t, "/login/oidc")
	defer resp.Body.Close()
	location, err := resp.Location()
	if err != nil || resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(location.String(), i.url+"/auth?") || len(resp.Cookies()) != 1 {
		t.Fatalf("GET /login/oidc = %d to %v with cookies %v, want a redirect to the provider", resp.StatusCode, location, resp.Cookies())
	}
	i.challenge = location.Query().Get("code_challenge")
	return resp.Cookies()[0], location.Query()
}

func sessionOf(resp *http.Response) *http.Cookie {
	for _, c := range resp.Cookies() {
		if c.Name == "__Host-gemel-session" {
			return c
		}
	}
	return nil
}

func (h *harness) claims(i *issuer, nonce string, extra map[string]any) map[string]any {
	claims := map[string]any{
		"iss": i.url, "aud": clientID, "sub": "nobody", "nonce": nonce,
		"iat": h.now.Unix(), "exp": h.now.Add(time.Minute).Unix(),
	}
	maps.Copy(claims, extra)
	return claims
}

func TestOIDCRequest(t *testing.T) {
	i := newIssuer(t)
	cookie, query := newOIDCHarness(t, i).start(t, i)
	if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteLaxMode || !strings.HasPrefix(cookie.Name, "__Host-") || cookie.MaxAge != 600 {
		t.Errorf("cookie = %v, want a __Host- cookie for 10 minutes that is HttpOnly, Secure and SameSite=Lax", cookie)
	}
	want := map[string]string{
		"response_type": "code", "client_id": clientID, "redirect_uri": "https://twin.test" + callback,
		"scope": "openid email", "code_challenge_method": "S256",
	}
	for name, value := range want {
		if query.Get(name) != value {
			t.Errorf("%s = %q, want %q", name, query.Get(name), value)
		}
	}
	if query.Get("state") == "" || query.Get("nonce") == "" || query.Get("code_challenge") == "" {
		t.Errorf("query = %v, want a state, a nonce and a code challenge", query)
	}
}

func TestOIDCGrants(t *testing.T) {
	tests := []struct {
		name   string
		claims map[string]any
		want   []core.Grant
	}{
		{"verified email", map[string]any{"email": "ada@example.org", "email_verified": true}, []core.Grant{admin}},
		{"subject", map[string]any{"sub": "subject-1"}, []core.Grant{viewer}},
		{"one group of a list", map[string]any{"groups": []string{"other", "staff"}}, []core.Grant{viewer}},
		{"group as a string", map[string]any{"groups": "staff"}, []core.Grant{viewer}},
		{"user and group", map[string]any{"sub": "subject-1", "groups": []string{"admins"}}, []core.Grant{viewer, admin}},
		{"nobody", nil, nil},
		{"unverified email", map[string]any{"email": "ada@example.org", "email_verified": false}, nil},
		{"email without verification", map[string]any{"email": "ada@example.org"}, nil},
		{"email as a subject", map[string]any{"sub": "ada@example.org"}, nil},
		{"subject as an email", map[string]any{"email": "subject-1", "email_verified": true}, nil},
		{"email in another case", map[string]any{"email": "Ada@example.org", "email_verified": true}, nil},
		{"groups of another type", map[string]any{"groups": []any{1, nil, map[string]any{"staff": true}}}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			i := newIssuer(t)
			h := newOIDCHarness(t, i)
			cookie, query := h.start(t, i)
			i.claims = h.claims(i, query.Get("nonce"), tt.claims)
			resp := h.get(t, callback+"?code=the-code&state="+query.Get("state"), cookie)
			defer resp.Body.Close()
			session := sessionOf(resp)
			if tt.want == nil {
				if resp.StatusCode != http.StatusForbidden || session != nil {
					t.Errorf("callback = %d with session %v, want 403 without any", resp.StatusCode, session)
				}
				return
			}
			if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" || session == nil {
				t.Fatalf("callback = %d with session %v, want a redirect to / with one; logs:\n%s", resp.StatusCode, session, h.logs.String())
			}
			identity, ok := h.identify(t, session, "")
			if !ok || len(identity.Grants) != len(tt.want) {
				t.Fatalf("Identify() = %+v, %v, want grants %v", identity, ok, tt.want)
			}
			for n, grant := range tt.want {
				if identity.Grants[n] != grant {
					t.Errorf("grant %d = %v, want %v", n, identity.Grants[n], grant)
				}
			}
		})
	}
}

func TestOIDCCallbackRefused(t *testing.T) {
	ada := map[string]any{"email": "ada@example.org", "email_verified": true}
	with := func(name string, value any) map[string]any {
		claims := maps.Clone(ada)
		claims[name] = value
		return claims
	}
	start := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name     string
		claims   map[string]any
		query    string
		noCookie bool
		prepare  func(*testing.T, *issuer)
		want     int
	}{
		{name: "state of another login", query: "code=the-code&state=other", want: http.StatusBadRequest},
		{name: "no state", query: "code=the-code", want: http.StatusBadRequest},
		{name: "no cookie", noCookie: true, want: http.StatusBadRequest},
		{name: "cancelled at the provider", query: "error=access_denied&state=STATE", want: http.StatusBadRequest},
		{name: "wrong code", query: "code=stolen&state=STATE", want: http.StatusBadGateway},
		{name: "code of another login", prepare: func(_ *testing.T, i *issuer) { i.challenge = "other" }, want: http.StatusBadGateway},
		{name: "provider refuses", prepare: func(_ *testing.T, i *issuer) { i.refuse = true }, want: http.StatusBadGateway},
		{name: "other nonce", claims: with("nonce", "other"), want: http.StatusUnauthorized},
		{name: "empty nonce", claims: with("nonce", ""), want: http.StatusUnauthorized},
		{name: "other audience", claims: with("aud", "another-app"), want: http.StatusUnauthorized},
		{name: "other issuer", claims: with("iss", "https://evil.test"), want: http.StatusUnauthorized},
		{name: "expired", claims: with("exp", start.Add(-time.Minute).Unix()), want: http.StatusUnauthorized},
		{name: "signed by someone else", prepare: func(t *testing.T, i *issuer) { t.Helper(); i.signWith = newKey(t) }, want: http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			i := newIssuer(t)
			h := newOIDCHarness(t, i)
			cookie, query := h.start(t, i)
			claims := tt.claims
			if claims == nil {
				claims = ada
			}
			i.claims = h.claims(i, query.Get("nonce"), claims)
			if tt.prepare != nil {
				tt.prepare(t, i)
			}
			params := tt.query
			if params == "" {
				params = "code=the-code&state=STATE"
			}
			var cookies []*http.Cookie
			if !tt.noCookie {
				cookies = append(cookies, cookie)
			}
			resp := h.get(t, callback+"?"+strings.Replace(params, "STATE", query.Get("state"), 1), cookies...)
			defer resp.Body.Close()
			if resp.StatusCode != tt.want || sessionOf(resp) != nil {
				t.Errorf("callback = %d with session %v, want %d without any", resp.StatusCode, sessionOf(resp), tt.want)
			}
			if logs := h.logs.String(); strings.Contains(logs, clientSecret) || strings.Contains(logs, "the-code") {
				t.Errorf("the logs hold a secret:\n%s", logs)
			}
		})
	}
}

func TestOIDCProviderDownAtStartup(t *testing.T) {
	cfg := validConfig(t)
	cfg.OIDC = &auth.OIDC{Issuer: "http://127.0.0.1:1", ClientID: clientID, ClientSecret: clientSecret, Groups: map[string][]core.Grant{"staff": {viewer}}}
	h := newHarnessWith(t, cfg)
	resp := h.get(t, "/login/oidc")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway || len(resp.Cookies()) != 0 {
		t.Errorf("GET /login/oidc = %d, want 502 without a cookie", resp.StatusCode)
	}
	h.login(t)
}

func TestOIDCCustomClaimAndScopes(t *testing.T) {
	i := newIssuer(t)
	cfg := validConfig(t)
	cfg.OIDC = &auth.OIDC{
		Issuer: i.url, ClientID: clientID, ClientSecret: clientSecret,
		Scopes: []string{"roles"}, GroupsClaim: "roles", Groups: map[string][]core.Grant{"staff": {viewer}},
	}
	h := newHarnessWith(t, cfg)
	for _, claim := range []string{"roles", "groups"} {
		cookie, query := h.start(t, i)
		if query.Get("scope") != "openid email roles" {
			t.Errorf("scope = %q, want the configured one added", query.Get("scope"))
		}
		i.claims = h.claims(i, query.Get("nonce"), map[string]any{claim: "staff"})
		resp := h.get(t, callback+"?code=the-code&state="+query.Get("state"), cookie)
		defer resp.Body.Close()
		if loggedIn := sessionOf(resp) != nil; loggedIn != (claim == "roles") {
			t.Errorf("logged in with the claim %q = %v", claim, loggedIn)
		}
		cleared := false
		for _, c := range resp.Cookies() {
			cleared = cleared || c.Name == cookie.Name && c.MaxAge < 0
		}
		if !cleared {
			t.Error("the callback leaves the login cookie")
		}
	}
	if n := i.discoveries.Load(); n != 1 {
		t.Errorf("%d discoveries for two logins, want 1", n)
	}
}

func TestOIDCRefusesUnsafeProvider(t *testing.T) {
	discovery := func(endpoint, keys string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"issuer": "http://" + r.Host, "authorization_endpoint": "https://login.test/auth", "token_endpoint": endpoint, "jwks_uri": keys,
			})
		}
	}
	tests := []struct {
		name   string
		answer http.HandlerFunc
	}{
		{"token endpoint over http", discovery("http://login.test/token", "https://login.test/keys")},
		{"no token endpoint", discovery("", "https://login.test/keys")},
		{"keys over http", discovery("https://login.test/token", "http://login.test/keys")},
		{"redirect", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/elsewhere" {
				http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
				return
			}
			discovery("https://login.test/token", "https://login.test/keys")(w, r)
		}},
		{"huge error page", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, strings.Repeat("a", 100_000), http.StatusServiceUnavailable)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(tt.answer)
			defer server.Close()
			cfg := validConfig(t)
			cfg.OIDC = &auth.OIDC{Issuer: server.URL, ClientID: clientID, ClientSecret: clientSecret, Groups: map[string][]core.Grant{"staff": {viewer}}}
			h := newHarnessWith(t, cfg)
			resp := h.get(t, "/login/oidc")
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusBadGateway {
				t.Errorf("GET /login/oidc = %d, want 502", resp.StatusCode)
			}
			if n := len(h.logs.String()); n > 1000 {
				t.Errorf("%d bytes of logs for one request", n)
			}
		})
	}
}

func TestOIDCCallbackLogsLittle(t *testing.T) {
	h := newOIDCHarness(t, newIssuer(t))
	resp := h.get(t, callback+"?error="+strings.Repeat("a", 100_000))
	defer resp.Body.Close()
	if n := len(h.logs.String()); n > 1000 {
		t.Errorf("%d bytes of logs for one request", n)
	}
}

func TestOIDCStartFromAnotherSite(t *testing.T) {
	h := newOIDCHarness(t, newIssuer(t))
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://twin.test/login/oidc", http.NoBody)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	recorder := httptest.NewRecorder()
	h.handler.ServeHTTP(recorder, req)
	if location := recorder.Header().Get("Location"); location != "/login" {
		t.Errorf("redirect to %q, want /login", location)
	}
}

func TestNewRejectsInvalidOIDC(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*auth.OIDC)
	}{
		{"no issuer", func(o *auth.OIDC) { o.Issuer = "" }},
		{"issuer without a scheme", func(o *auth.OIDC) { o.Issuer = "login.test" }},
		{"plain http beyond localhost", func(o *auth.OIDC) { o.Issuer = "http://login.test" }},
		{"issuer with a password", func(o *auth.OIDC) { o.Issuer = "https://a:s3cret@login.test" }},
		{"issuer with a query", func(o *auth.OIDC) { o.Issuer = "https://login.test?a=b" }},
		{"no client ID", func(o *auth.OIDC) { o.ClientID = "" }},
		{"no client secret", func(o *auth.OIDC) { o.ClientSecret = "" }},
		{"email as the groups claim", func(o *auth.OIDC) { o.GroupsClaim = "email" }},
		{"no grants at all", func(o *auth.OIDC) { o.Groups = nil }},
		{"group without grants", func(o *auth.OIDC) { o.Groups["staff"] = nil }},
		{"group without a name", func(o *auth.OIDC) { o.Groups[""] = []core.Grant{admin} }},
		{"user with an unknown role", func(o *auth.OIDC) { o.Users = map[string][]core.Grant{"ada@example.org": {{Role: "root"}}} }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig(t)
			cfg.OIDC = &auth.OIDC{
				Issuer: "https://login.test/realms/main", ClientID: clientID, ClientSecret: clientSecret,
				Groups: map[string][]core.Grant{"staff": {viewer}},
			}
			if _, err := auth.New(cfg); err != nil {
				t.Fatalf("New() of the valid config error = %v", err)
			}
			tt.mutate(cfg.OIDC)
			if _, err := auth.New(cfg); !errors.Is(err, auth.ErrInvalidConfig) || strings.Contains(err.Error(), "s3cret") {
				t.Errorf("New() error = %v, want ErrInvalidConfig without secrets", err)
			}
		})
	}
}
