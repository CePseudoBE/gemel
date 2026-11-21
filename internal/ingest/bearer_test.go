package ingest_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/CePseudoBE/gemel/internal/ingest"
)

func TestRequireBearer(t *testing.T) {
	const token = "statusstatusstatus"
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	handler, err := ingest.RequireBearer(token, ok)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		header string
		want   int
	}{
		{name: "right token", header: "Bearer " + token, want: http.StatusOK},
		{name: "lowercase scheme", header: "bearer " + token, want: http.StatusOK},
		{name: "no header", want: http.StatusUnauthorized},
		{name: "wrong token", header: "Bearer " + token + "x", want: http.StatusUnauthorized},
		{name: "other scheme", header: "Basic " + token, want: http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/sources", http.NoBody)
			if tt.header != "" {
				req.Header.Set("Authorization", tt.header)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Errorf("status = %d, want %d", rec.Code, tt.want)
			}
			if tt.want == http.StatusUnauthorized && rec.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Error("no WWW-Authenticate: Bearer on the 401")
			}
		})
	}
}

func TestRequireBearerRejectsAWeakToken(t *testing.T) {
	ok := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	for _, token := range []string{"", "short", "status status status"} {
		if _, err := ingest.RequireBearer(token, ok); !errors.Is(err, ingest.ErrInvalidConfig) {
			t.Errorf("RequireBearer(%q) error = %v, want ErrInvalidConfig", token, err)
		}
	}
}
