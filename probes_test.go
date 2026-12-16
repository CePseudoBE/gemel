package gemel_test

import (
	"net/http"
	"testing"
)

func TestProbes(t *testing.T) {
	g := newGemel(t, authConfig(t))
	addr, cancel, done := serveInBackground(t, g)
	for _, path := range []string{"/healthz", "/readyz"} {
		if code, body := getStatus(t, "http://"+addr+path, ""); code != http.StatusOK {
			t.Errorf("GET %s = %d %s, want 200", path, code, body)
		}
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	poll(t, "GET /readyz to notice the closed store", func() bool {
		code, _ := getStatus(t, "http://"+addr+"/readyz", "")
		return code == http.StatusServiceUnavailable
	})
	if code, _ := getStatus(t, "http://"+addr+"/healthz", ""); code != http.StatusOK {
		t.Errorf("GET /healthz without a store = %d, want 200", code)
	}
	cancel()
	requireServeReturnsNil(t, done)
}
