package e2e_test

import (
	"bufio"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestM4Gate follows the README quickstart with the files of the release archive, on a fake weather API.
func TestM4Gate(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("testdata", "open-meteo-current.json"))
	if err != nil {
		t.Fatal(err)
	}
	weatherAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(fixture)
	}))
	t.Cleanup(weatherAPI.Close)

	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("..", "examples"))); err != nil {
		t.Fatal(err)
	}
	replaceInFile(t, filepath.Join(dir, "sources", "weather.yaml"), "https://api.open-meteo.com", weatherAPI.URL)
	config := filepath.Join(dir, "quickstart.yaml")
	replaceInFile(t, config, "127.0.0.1:8080", "127.0.0.1:0")
	baseURL := runBinary(t, buildBinary(t), config)

	const site = "/ngsi-ld/v1/entities/urn:ngsi-ld:Site:solbosch"
	waitFor(t, setupDeadline, "the weather and its alert on the site", func() (bool, string) {
		code, body := request(t, http.MethodGet, baseURL+site, "", "")
		return code == http.StatusOK && strings.Contains(body, `"strongWind"`), fmt.Sprint(code, " ", body)
	})
	if code, body := request(t, http.MethodGet, baseURL+"/ngsi-ld/v1/entities?q=outsideTemperature", "", ""); code != http.StatusOK || !strings.Contains(body, "Site:solbosch") {
		t.Errorf("entities with an outside temperature = %d %s, want the site", code, body)
	}
	for _, path := range []string{"/", "/app.js", "/chart.js", "/app.css", "/api/places/urn:ngsi-ld:Building:k"} {
		if code, _ := request(t, http.MethodGet, baseURL+path, "", ""); code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", path, code)
		}
	}

	requirePushReachesTheViewer(t, baseURL)
}

// requirePushReachesTheViewer adds the second step of the quickstart: a value pushed by hand, seen live.
func requirePushReachesTheViewer(t *testing.T, baseURL string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, baseURL+"/api/stream?under=urn:ngsi-ld:Building:k", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := (&http.Client{Timeout: setupDeadline}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	lines := bufio.NewScanner(stream.Body)
	// The first line, a keep-alive, means that the subscription exists.
	if !lines.Scan() {
		t.Fatalf("no stream: %d %v", stream.StatusCode, lines.Err())
	}
	if code, body := request(t, http.MethodPost, baseURL+"/ingest/desk", "demo-demo-demo-demo", `{"co2": 1200}`); code != http.StatusAccepted {
		t.Fatalf("push = %d %s, want 202", code, body)
	}
	start := time.Now()
	for lines.Scan() {
		if strings.Contains(lines.Text(), `"stuffy":{"type":"Property","value":true`) {
			return
		}
	}
	t.Fatalf("the alert did not arrive within %s: %v", time.Since(start), lines.Err())
}

func replaceInFile(t *testing.T, path, old, replacement string) {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), old) {
		t.Fatalf("%s no longer contains %q; update the gate", path, old)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(content), old, replacement, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
}
