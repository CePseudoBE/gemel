package gemel_test

import (
	"bufio"
	"net/http"
	"strings"
	"testing"

	"github.com/CePseudoBE/gemel"
)

func TestServeStreamsStoredReadings(t *testing.T) {
	cfg := validConfig(t, "")
	cfg.Mappings = nil
	cfg.Sources = []gemel.Source{testPushSource(t, &cfg)}
	addr, cancel, done := serveInBackground(t, newGemel(t, cfg))

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+"/api/stream?under="+testEntityURN, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Timeout: testDeadline}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	push(t, addr, `{"current": {"t": 20.5, "at": 1767258000, "sky": "clear"}}`)
	scanner := bufio.NewScanner(resp.Body)
	found := false
	for !found && scanner.Scan() {
		found = strings.Contains(scanner.Text(), `"outside":{"type":"Property","value":20.5`)
	}
	if !found {
		t.Errorf("the stream ended without the reading: %v", scanner.Err())
	}

	// The stream is still open, and must not hold up the shutdown.
	cancel()
	requireServeReturnsNil(t, done)
}
