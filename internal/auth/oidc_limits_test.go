package auth

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
)

func newHangingOIDC(t *testing.T) *Auth {
	t.Helper()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(func() { close(release); server.Close() })
	a, err := New(Config{
		PublicURL: "https://twin.test",
		OIDC: &OIDC{
			Issuer: server.URL, ClientID: "gemel", ClientSecret: "secret",
			Groups: map[string][]core.Grant{"staff": {{Role: core.RoleViewer}}},
		},
		Now:    time.Now,
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func (a *Auth) statusOf(t *testing.T, target, cookie string) int {
	t.Helper()
	handler, err := a.Handler()
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, http.NoBody)
	req.Header.Set("Cookie", oidcCookie+"="+cookie)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	return recorder.Code
}

func TestOIDCGivesUpOnAHangingProvider(t *testing.T) {
	a := newHangingOIDC(t)
	a.oidc.timeout = 20 * time.Millisecond
	if got := a.statusOf(t, "/login/oidc", ""); got != http.StatusBadGateway {
		t.Errorf("GET /login/oidc = %d, want 502", got)
	}
	if len(a.oidc.slots) != 0 {
		t.Error("the failed login keeps its slot")
	}
}

func TestOIDCLimitsCallsToTheProvider(t *testing.T) {
	a := newHangingOIDC(t)
	for range maxOIDCCalls {
		a.oidc.slots <- struct{}{}
	}
	for _, target := range []string{"/login/oidc", "/login/oidc/callback?code=x&state=a"} {
		if got := a.statusOf(t, target, "a.b.c"); got != http.StatusServiceUnavailable {
			t.Errorf("GET %s without a free slot = %d, want 503", target, got)
		}
	}
}
