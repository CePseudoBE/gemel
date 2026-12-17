package web_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/CePseudoBE/gemel/internal/web"
)

const wantPolicy = "default-src 'self'; img-src 'self' blob:; connect-src 'self' blob:"

func TestHandler(t *testing.T) {
	tests := []struct {
		name            string
		method          string
		path            string
		wantStatus      int
		wantContentType string
		wantBody        string
	}{
		{"page", http.MethodGet, "/", http.StatusOK, "text/html", `<script src="/app.js"`},
		{"script", http.MethodGet, "/app.js", http.StatusOK, "text/javascript", "/ngsi-ld/v1/entities/"},
		{"building", http.MethodGet, "/building.js", http.StatusOK, "text/javascript", "showBuilding"},
		{"files", http.MethodGet, "/files.js", http.StatusOK, "text/javascript", "/api/files"},
		{"3D view", http.MethodGet, "/view3d.js", http.StatusOK, "text/javascript", `from "/three.js"`},
		{"3D library with its license", http.MethodGet, "/three.js", http.StatusOK, "text/javascript", "The MIT License"},
		{"chart", http.MethodGet, "/chart.js", http.StatusOK, "text/javascript", "drawChart"},
		{"style", http.MethodGet, "/app.css", http.StatusOK, "text/css", "#chart"},
		{"icon", http.MethodGet, "/icon.svg", http.StatusOK, "image/svg+xml", "<svg"},
		{"index file is not a route", http.MethodGet, "/index.html", http.StatusNotFound, "", ""},
		{"unknown path", http.MethodGet, "/other", http.StatusNotFound, "", ""},
		{"post on page", http.MethodPost, "/", http.StatusMethodNotAllowed, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			web.Handler().ServeHTTP(rec, httptest.NewRequest(tt.method, tt.path, nil))

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if tt.wantStatus != http.StatusOK {
				return
			}
			if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, tt.wantContentType) {
				t.Errorf("Content-Type = %q, want prefix %q", got, tt.wantContentType)
			}
			if got := rec.Header().Get("Content-Security-Policy"); got != wantPolicy {
				t.Errorf("Content-Security-Policy = %q, want %q", got, wantPolicy)
			}
			if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
			}
			if !strings.Contains(rec.Body.String(), tt.wantBody) {
				t.Errorf("body does not contain %q", tt.wantBody)
			}
		})
	}
}
