package gemel_test

import (
	"bytes"
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel"
	"github.com/CePseudoBE/gemel/core"
)

const (
	adminKey  = "admin-key-0123456789"
	viewerKey = "viewer-key-0123456789"
	floorKey  = "floorfloorfloorfloor"

	floor1URN = "urn:ngsi-ld:Floor:1"
	room1URN  = "urn:ngsi-ld:Room:1"
	room2URN  = "urn:ngsi-ld:Room:2"
)

func authConfig(t *testing.T) gemel.Config {
	t.Helper()
	cfg := validConfig(t, "")
	cfg.Mappings = nil
	cfg.Sources = []gemel.Source{testPushSource(t, &cfg)}
	floor1, floor2 := mustEntityID(t, floor1URN), mustEntityID(t, "urn:ngsi-ld:Floor:2")
	partOf := func(floor core.EntityID) map[string]core.EntityID {
		return map[string]core.EntityID{core.IsPartOf: floor}
	}
	cfg.Model = []core.Entity{
		{ID: floor1},
		{ID: floor2},
		{ID: mustEntityID(t, room1URN), Relationships: partOf(floor1)},
		{ID: mustEntityID(t, room2URN), Relationships: partOf(floor2)},
	}
	cfg.Auth = &gemel.Auth{
		PublicURL: "https://twin.test",
		APIKeys: []gemel.APIKey{
			{Name: "admin", Token: adminKey, Grants: []core.Grant{{Role: core.RoleAdmin}}},
			{Name: "viewer", Token: viewerKey, Grants: []core.Grant{{Role: core.RoleViewer}}},
			{Name: "floor", Token: floorKey, Grants: []core.Grant{{Role: core.RoleAdmin, Under: floor1}}},
		},
	}
	return cfg
}

func TestServeChecksAccess(t *testing.T) {
	cfg := authConfig(t)
	cfg.StatusToken = testStatusToken
	addr, cancel, done := serveInBackground(t, newGemel(t, cfg))

	const entities, history = "/ngsi-ld/v1/entities/", "/ngsi-ld/v1/temporal/entities/"
	const period = "?timerel=between&timeAt=2026-01-01T10:00:00Z&endTimeAt=2026-01-01T13:00:00Z&attrs=co2"
	tests := []struct {
		path  string
		token string
		want  int
	}{
		{entities + room1URN, "", http.StatusUnauthorized},
		{entities + room1URN, "wrong-key-0123456789", http.StatusUnauthorized},
		{entities + room1URN, testStatusToken, http.StatusUnauthorized},
		{entities + room1URN, floorKey, http.StatusOK},
		{entities + floor1URN, floorKey, http.StatusOK},
		{entities + room2URN, floorKey, http.StatusNotFound},
		{entities + room2URN, viewerKey, http.StatusOK},
		{history + room1URN + period, "", http.StatusUnauthorized},
		{history + room2URN + period, floorKey, http.StatusNotFound},
		{"/api/sources", "", http.StatusUnauthorized},
		{"/api/sources", floorKey, http.StatusForbidden},
		{"/api/sources", viewerKey, http.StatusForbidden},
		{"/api/sources", adminKey, http.StatusOK},
		{"/api/sources", testStatusToken, http.StatusOK},
		{"/", "", http.StatusOK},
		{"/login", "", http.StatusOK},
	}
	for _, tt := range tests {
		if code, body := getStatus(t, "http://"+addr+tt.path, tt.token); code != tt.want {
			t.Errorf("GET %s with %q = %d, want %d; body %q", tt.path, tt.token, code, tt.want, body)
		}
	}

	cancel()
	requireServeReturnsNil(t, done)
}

// routePatterns lists every pattern registered in the code.
func routePatterns(t *testing.T) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(".", func(path string, _ fs.DirEntry, err error) error {
		if strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
			files = append(files, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var patterns []string
	for _, path := range files {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 2 {
				return true
			}
			method, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || method.Sel.Name != "Handle" && method.Sel.Name != "HandleFunc" {
				return true
			}
			literal, ok := call.Args[0].(*ast.BasicLit)
			if !ok {
				t.Errorf("%s registers a route whose pattern is not a literal, so this test cannot check it", path)
				return true
			}
			pattern, err := strconv.Unquote(literal.Value)
			if err != nil {
				t.Fatal(err)
			}
			patterns = append(patterns, pattern)
			return true
		})
	}
	return patterns
}

// A new mux pattern fails here until someone decides who may call it; a path checked inside a handler escapes this test.
func TestEveryRouteIsProtectedOrPublic(t *testing.T) {
	protected := map[string]string{
		"GET /ngsi-ld/v1/entities":               "/ngsi-ld/v1/entities",
		"GET /ngsi-ld/v1/entities/{id}":          "/ngsi-ld/v1/entities/" + room1URN,
		"GET /ngsi-ld/v1/temporal/entities/{id}": "/ngsi-ld/v1/temporal/entities/" + room1URN,
		"GET /api/stream":                        "/api/stream",
		"GET /api/access":                        "/api/access",
		"GET /api/files":                         "/api/files",
		"PUT /api/files/{key...}":                "/api/files/a.glb",
		"DELETE /api/files/{key...}":             "/api/files/a.glb",
		"GET /api/places":                        "/api/places",
		"GET /api/places/{id}":                   "/api/places/" + room1URN,
		"GET /api/places/{id}/file":              "/api/places/" + room1URN + "/file",
		"POST /ngsi-ld/v1/subscriptions":         "/ngsi-ld/v1/subscriptions",
		"GET /ngsi-ld/v1/subscriptions":          "/ngsi-ld/v1/subscriptions",
		"GET /ngsi-ld/v1/subscriptions/{id}":     "/ngsi-ld/v1/subscriptions/urn:ngsi-ld:Subscription:1",
		"DELETE /ngsi-ld/v1/subscriptions/{id}":  "/ngsi-ld/v1/subscriptions/urn:ngsi-ld:Subscription:1",
		"POST /ingest/{source}":                  "/ingest/weather",
		"GET /api/sources":                       "/api/sources",
	}
	public := []string{
		// The link itself is the permission: it is signed and expires.
		"GET /files/",
		"GET /{$}", "GET /app.js", "GET /chart.js", "GET /building.js", "GET /files.js", "GET /view3d.js", "GET /three.js", "GET /app.css", "GET /icon.svg", "GET /healthz", "GET /readyz",
		"GET /login", "POST /login", "POST /logout", "GET /login/oidc", "GET /login/oidc/callback",
	}
	// These only forward to the routes above.
	mounts := []string{"/", "/ngsi-ld/", "/api/stream", "/api/places", "/api/places/", "/api/files", "/api/files/", "/api/access", "/login", "/login/", "/logout"}

	patterns := routePatterns(t)
	known := slices.Concat(public, mounts, slices.Collect(maps.Keys(protected)))
	for _, pattern := range patterns {
		if !slices.Contains(known, pattern) {
			t.Errorf("route %q is neither protected nor public", pattern)
		}
	}
	for _, pattern := range known {
		if !slices.Contains(patterns, pattern) {
			t.Errorf("route %q no longer exists", pattern)
		}
	}

	addr, cancel, done := serveInBackground(t, newGemel(t, authConfig(t)))
	for pattern, path := range protected {
		method, _, _ := strings.Cut(pattern, " ")
		req, err := http.NewRequestWithContext(t.Context(), method, "http://"+addr+path, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s without credentials = %d, want 401", pattern, resp.StatusCode)
		}
	}
	cancel()
	requireServeReturnsNil(t, done)
}

func TestNewRejectsInvalidAuth(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*gemel.Config)
	}{
		{"nobody", func(c *gemel.Config) { c.Auth.APIKeys = nil }},
		{"no public URL", func(c *gemel.Config) { c.Auth.PublicURL = "" }},
		{"empty API key", func(c *gemel.Config) { c.Auth.APIKeys[0].Token = "" }},
		{"short API key", func(c *gemel.Config) { c.Auth.APIKeys[0].Token = "s3cret" }},
		{"API key with the status token", func(c *gemel.Config) { c.StatusToken = adminKey }},
		{"key without grants", func(c *gemel.Config) { c.Auth.APIKeys[0].Grants = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := authConfig(t)
			tt.mutate(&cfg)
			_, err := gemel.New(t.Context(), cfg)
			if !errors.Is(err, gemel.ErrInvalidConfig) {
				t.Fatalf("New() error = %v, want ErrInvalidConfig", err)
			}
			if strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), adminKey) {
				t.Errorf("New() error = %v holds a token", err)
			}
			if _, err := os.Stat(cfg.SQLitePath); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the database was created before the config was checked: %v", err)
			}
		})
	}
}

// fakeAddr makes a local listener look reachable from the network, which a test must not really be.
type fakeAddr struct {
	net.Listener
	ip net.IP
}

func (f fakeAddr) Addr() net.Addr { return &net.TCPAddr{IP: f.ip, Port: 8080} }

type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestServeWarnsWhenOpenToTheNetwork(t *testing.T) {
	tests := []struct {
		name string
		ip   net.IP
		auth bool
		want bool
	}{
		{name: "every address", ip: net.IPv6unspecified, want: true},
		{name: "network address", ip: net.IPv4(192, 0, 2, 1), want: true},
		{name: "loopback", ip: net.IPv4(127, 0, 0, 1)},
		{name: "with auth", ip: net.IPv6unspecified, auth: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs safeBuffer
			cfg := authConfig(t)
			cfg.Logger = slog.New(slog.NewTextHandler(&logs, nil))
			if !tt.auth {
				cfg.Auth = nil
			}
			g := newGemel(t, cfg)
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- g.Serve(ctx, fakeAddr{l, tt.ip}) }()
			poll(t, "the server to answer", func() bool { return apiAnswers(t, "http://"+l.Addr().String()+"/") })
			cancel()
			requireServeReturnsNil(t, done)
			if warned := strings.Contains(logs.String(), "no auth is configured"); warned != tt.want {
				t.Errorf("warned = %v, want %v; logs:\n%s", warned, tt.want, logs.String())
			}
		})
	}
}
