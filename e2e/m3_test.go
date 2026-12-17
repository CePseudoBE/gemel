//go:build integration

package e2e_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/coreos/go-oidc/v3/oidc/oidctest"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	exportToken   = "exportexportexportexport"
	otherFloorURN = "urn:ngsi-ld:Floor:k1"
	otherRoomURN  = "urn:ngsi-ld:Room:k105"
)

func startPostgres(t *testing.T) string {
	t.Helper()
	container, err := testcontainers.Run(t.Context(), "postgres:19-alpine",
		testcontainers.WithExposedPorts("5432/tcp"),
		testcontainers.WithEnv(map[string]string{"POSTGRES_PASSWORD": "gemel"}),
		// The image starts Postgres twice, the first time only to initialize the database.
		testcontainers.WithWaitStrategy(wait.ForAll(
			wait.ForLog("database system is ready to accept connections").WithOccurrence(2),
			wait.ForListeningPort("5432/tcp"),
		)),
	)
	testcontainers.CleanupContainer(t, container)
	if err != nil {
		t.Fatalf("start Postgres: %v", err)
	}
	endpoint, err := container.PortEndpoint(t.Context(), "5432/tcp", "")
	if err != nil {
		t.Fatal(err)
	}
	return "postgres://postgres:gemel@" + endpoint + "/postgres?sslmode=disable"
}

// startProvider runs an OIDC provider whose authorization codes are the ID token claims to answer with.
func startProvider(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	provider := &oidctest.Server{
		PublicKeys: []oidctest.PublicKey{{PublicKey: key.Public(), KeyID: "k1", Algorithm: oidc.ES256}},
		Algorithms: []string{oidc.ES256},
	}
	mux := http.NewServeMux()
	mux.Handle("/", provider)
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"access_token": "unused", "token_type": "Bearer",
			"id_token": oidctest.SignIDToken(key, "k1", oidc.ES256, r.PostFormValue("code")),
		})
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	provider.SetIssuer(server.URL)
	return server.URL
}

func writeM3Config(t *testing.T, issuer string) string {
	t.Helper()
	dir := t.TempDir()
	model, err := filepath.Abs(filepath.Join("..", "examples", "building.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"gemel.yaml": fmt.Sprintf(`listen: 127.0.0.1:0
postgres: ${GEMEL_POSTGRES_URL}
model: %s
sources: [lab.yaml]
auth:
  publicURL: https://twin.example.test
  apiKeys:
    - name: export
      token: ${EXPORT_TOKEN}
      grants: [{role: viewer}]
  oidc:
    issuer: %s
    clientID: gemel
    clientSecret: ${OIDC_CLIENT_SECRET}
    groups:
      floor-2-staff: [{role: viewer, under: "urn:ngsi-ld:Floor:k2"}]
`, filepath.ToSlash(model), issuer),
		"lab.yaml": `name: lab
push: {token: "${METER_TOKEN}"}
readings:
  - {entity: "urn:ngsi-ld:Room:k205", property: temperature, unit: CEL, value: t, observedAt: at}
`,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "gemel.yaml")
}

type page struct {
	status   int
	location string
	cookies  []*http.Cookie
}

// browse sends cookies by hand, because a cookie jar rightly refuses Secure cookies over the plain http of the test.
func browse(t *testing.T, target string, cookies []*http.Cookie) page {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	client := &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return page{status: resp.StatusCode, location: resp.Header.Get("Location"), cookies: resp.Cookies()}
}

// loginWith goes through the provider as a person of groups and returns the answer of the callback.
func loginWith(t *testing.T, baseURL, issuer string, groups ...string) page {
	t.Helper()
	start := browse(t, baseURL+"/login/oidc", nil)
	location, err := url.Parse(start.location)
	if err != nil || !strings.HasPrefix(start.location, issuer) {
		t.Fatalf("GET /login/oidc = %d to %q, want a redirect to the provider", start.status, start.location)
	}
	claims, err := json.Marshal(map[string]any{
		"iss": issuer, "aud": "gemel", "sub": "person-1", "nonce": location.Query().Get("nonce"),
		"exp": time.Now().Add(time.Minute).Unix(), "groups": groups,
	})
	if err != nil {
		t.Fatal(err)
	}
	callback := url.Values{"state": {location.Query().Get("state")}, "code": {string(claims)}}
	return browse(t, baseURL+"/login/oidc/callback?"+callback.Encode(), start.cookies)
}

func TestM3Gate(t *testing.T) {
	postgresURL, issuer, binary := startPostgres(t), startProvider(t), buildBinary(t)
	config := writeM3Config(t, issuer)
	env := []string{"GEMEL_POSTGRES_URL=" + postgresURL, "EXPORT_TOKEN=" + exportToken, "OIDC_CLIENT_SECRET=secret"}
	const history = "?attrs=temperature&timerel=between&timeAt=2026-01-01T10:00:00Z&endTimeAt=2026-01-01T11:00:00Z"

	t.Run("a person of one floor", func(t *testing.T) {
		baseURL := runBinary(t, binary, config, env...)
		if code, body := request(t, http.MethodPost, baseURL+"/ingest/lab", meterToken, `{"t": 21.5, "at": "2026-01-01T10:10:00Z"}`); code != http.StatusAccepted {
			t.Fatalf("push = %d, want 202; body %q", code, body)
		}
		login := loginWith(t, baseURL, issuer, "floor-2-staff")
		if login.status != http.StatusSeeOther || login.location != "/" {
			t.Fatalf("login = %d to %q, want a redirect to the viewer", login.status, login.location)
		}
		entities, temporal := baseURL+"/ngsi-ld/v1/entities/", baseURL+"/ngsi-ld/v1/temporal/entities/"
		for target, want := range map[string]int{
			entities + roomURN:                http.StatusOK,
			temporal + roomURN + history:      http.StatusOK,
			entities + otherRoomURN:           http.StatusNotFound,
			entities + otherFloorURN:          http.StatusNotFound,
			temporal + otherRoomURN + history: http.StatusNotFound,
			baseURL + "/api/sources":          http.StatusForbidden,
		} {
			if got := browse(t, target, login.cookies).status; got != want {
				t.Errorf("GET %s = %d, want %d", target, got, want)
			}
			if got := browse(t, target, nil).status; got != http.StatusUnauthorized {
				t.Errorf("GET %s without a login = %d, want 401", target, got)
			}
		}
		if stranger := loginWith(t, baseURL, issuer, "visitors"); stranger.status != http.StatusForbidden {
			t.Errorf("login without a granted group = %d, want 403", stranger.status)
		}
	})

	// The first run was killed, so what it acknowledged can only come from Postgres.
	t.Run("the reading after a restart", func(t *testing.T) {
		baseURL := runBinary(t, binary, config, env...)
		for _, target := range []string{"/ngsi-ld/v1/entities/" + roomURN, "/ngsi-ld/v1/temporal/entities/" + roomURN + history} {
			if code, body := request(t, http.MethodGet, baseURL+target, exportToken, ""); code != http.StatusOK || !strings.Contains(body, "21.5") {
				t.Errorf("GET %s = %d %s, want the reading", target, code, body)
			}
		}
	})
}
