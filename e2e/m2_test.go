package e2e_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

const (
	meterToken  = "metermetermetermeter"
	statusToken = "statusstatusstatus"
)

// buildBinary builds cmd/gemel, so the gate runs Gemel exactly as an operator does: from files only.
func buildBinary(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "gemel")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "go", "build", "-o", binary, "../cmd/gemel").CombinedOutput()
	if err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return binary
}

// writeConfig copies the example source files, pointing the weather source at the fake API.
func writeConfig(t *testing.T, brokerURL, weatherAPI string) string {
	t.Helper()
	dir := t.TempDir()
	weather, err := os.ReadFile(filepath.Join("..", "examples", "sources", "weather.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	weather = []byte(strings.Replace(string(weather), "https://api.open-meteo.com", weatherAPI, 1))
	meter, err := os.ReadFile(filepath.Join("..", "examples", "sources", "meter.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	model, err := filepath.Abs(filepath.Join("..", "examples", "building.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`listen: 127.0.0.1:0
sqlite: gemel.db
broker: %s
clientID: gemel-m2-gate
statusToken: ${GEMEL_STATUS_TOKEN}
model: %s
mappings:
  - topic: %s
    entity: %s
    property: co2
    unit: "59"
sources:
  - weather.yaml
  - meter.yaml
`, brokerURL, filepath.ToSlash(model), co2Topic, roomURN)
	for name, content := range map[string][]byte{"weather.yaml": weather, "meter.yaml": meter, "gemel.yaml": []byte(config)} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "gemel.yaml")
}

var startedAddr = regexp.MustCompile(`msg="gemel started" addr=(\S+)`)

// runBinary starts Gemel and returns its base URL once it logs the address it listens on.
func runBinary(t *testing.T, binary, configPath string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), binary, "-config", configPath)
	cmd.Env = append(os.Environ(), "METER_TOKEN="+meterToken, "GEMEL_STATUS_TOKEN="+statusToken)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	addr := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(stderr)
		for scanner.Scan() {
			if match := startedAddr.FindStringSubmatch(scanner.Text()); match != nil {
				addr <- match[1]
			}
			t.Log(scanner.Text())
		}
	}()
	select {
	case a := <-addr:
		return "http://" + a
	case <-time.After(setupDeadline):
		t.Fatal("gemel did not log its address")
		return ""
	}
}

func propertyValue(t *testing.T, baseURL, urn, property string) (any, string) {
	t.Helper()
	var entity map[string]struct {
		Value      any    `json:"value"`
		ObservedAt string `json:"observedAt"`
	}
	last := getJSON(t, baseURL+"/ngsi-ld/v1/entities/"+urn, &entity)
	p, ok := entity[property]
	if !ok {
		return nil, last
	}
	return p.Value, p.ObservedAt
}

func request(t *testing.T, method, url, token, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(out)
}

func TestM2Gate(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("testdata", "open-meteo-current.json"))
	if err != nil {
		t.Fatal(err)
	}
	weatherAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/forecast" || r.URL.Query().Get("timeformat") != "unixtime" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(fixture)
	}))
	t.Cleanup(weatherAPI.Close)
	broker, brokerURL := startBroker(t)
	baseURL := runBinary(t, buildBinary(t), writeConfig(t, brokerURL, weatherAPI.URL))

	waitFor(t, setupDeadline, "the weather pulled into the site", func() (bool, string) {
		value, observedAt := propertyValue(t, baseURL, "urn:ngsi-ld:Site:solbosch", "outsideTemperature")
		return value == 4.5 && observedAt == "2025-11-21T10:00:00Z", fmt.Sprint(value, " ", observedAt)
	})
	if wind, _ := propertyValue(t, baseURL, "urn:ngsi-ld:Site:solbosch", "windSpeed"); wind != 12.3 {
		t.Errorf("windSpeed = %v, want 12.3", wind)
	}

	if code, body := request(t, http.MethodPost, baseURL+"/ingest/meter", meterToken, `{"power": {"kw": 42.5, "at": "2026-11-21T10:00:00Z"}}`); code != http.StatusAccepted {
		t.Fatalf("push status = %d, want 202; body %q", code, body)
	}
	if power, _ := propertyValue(t, baseURL, "urn:ngsi-ld:Building:k", "power"); power != 42.5 {
		t.Errorf("power = %v, want 42.5", power)
	}

	waitFor(t, setupDeadline, "a subscriber on "+co2Topic, func() (bool, string) {
		n := len(broker.Topics.Subscribers(co2Topic).Subscriptions)
		return n > 0, fmt.Sprint(n, " subscribers")
	})
	if err := broker.Publish(co2Topic, []byte(`{"value": 800, "observedAt": "2026-11-21T10:00:00Z"}`), false, 1); err != nil {
		t.Fatal(err)
	}
	waitFor(t, setupDeadline, "co2 from MQTT in the room", func() (bool, string) {
		value, last := propertyValue(t, baseURL, roomURN, "co2")
		return value == 800.0, last
	})

	if code, _ := request(t, http.MethodGet, baseURL+"/api/sources", "wrong-token-wrong-token", ""); code != http.StatusUnauthorized {
		t.Errorf("status endpoint with a wrong token = %d, want 401", code)
	}
	// The status is updated just after the write, so it can trail the entity by a moment.
	waitFor(t, setupDeadline, "every source counted in the status", func() (bool, string) {
		code, body := request(t, http.MethodGet, baseURL+"/api/sources", statusToken, "")
		var reports []struct {
			Name    string `json:"name"`
			Stored  int    `json:"stored"`
			Skipped int    `json:"skipped"`
		}
		if err := json.Unmarshal([]byte(body), &reports); code != http.StatusOK || err != nil {
			return false, fmt.Sprint(code, " ", body)
		}
		stored, skipped := map[string]int{}, 0
		for _, r := range reports {
			stored[r.Name] = r.Stored
			skipped += r.Skipped
		}
		return stored["weather"] >= 2 && stored["meter"] == 1 && stored["mappings"] == 1 && skipped == 0, body
	})
}
