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
	"sync/atomic"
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
	sparc, err := os.ReadFile(filepath.Join("..", "examples", "sources", "sparc.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	// The shortest interval Gemel allows, so the gate sees a second, identical poll.
	if !strings.Contains(string(sparc), "interval: 30s") {
		t.Fatal("examples/sources/sparc.yaml no longer polls every 30s; update the gate")
	}
	sparc = []byte(strings.Replace(string(sparc), "interval: 30s", "interval: 10s", 1))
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
  - sparc.yaml
`, brokerURL, filepath.ToSlash(model), co2Topic, roomURN)
	for name, content := range map[string][]byte{"weather.yaml": weather, "meter.yaml": meter, "sparc.yaml": sparc, "gemel.yaml": []byte(config)} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "gemel.yaml")
}

var startedAddr = regexp.MustCompile(`msg="gemel started" addr=(\S+)`)

// runBinary starts Gemel and returns its base URL once it logs the address it listens on.
func runBinary(t *testing.T, binary, configPath string, env ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), binary, "-config", configPath)
	// The relative SQLite path then lands next to the config, so every run starts from an empty database.
	cmd.Dir = filepath.Dir(configPath)
	cmd.Env = append(os.Environ(), "METER_TOKEN="+meterToken, "GEMEL_STATUS_TOKEN="+statusToken)
	cmd.Env = append(cmd.Env, env...)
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
	sparcFixture, err := os.ReadFile(filepath.Join("..", "internal", "ingest", "testdata", "sparc_latest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var sparcPolls atomic.Int32
	sparcAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("Authorization") != "":
			http.Error(w, "the latest observations are public", http.StatusUnauthorized)
		case r.URL.Path != "/api/v1/observations/latest":
			http.NotFound(w, r)
		default:
			sparcPolls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(sparcFixture)
		}
	}))
	t.Cleanup(sparcAPI.Close)
	broker, brokerURL := startBroker(t)
	baseURL := runBinary(t, buildBinary(t), writeConfig(t, brokerURL, weatherAPI.URL), "SPARC_URL="+sparcAPI.URL)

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

	checkSPARC(t, baseURL)
	waitFor(t, 25*time.Second, "a second SPARC poll stored", func() (bool, string) {
		code, body := request(t, http.MethodGet, baseURL+"/api/sources", statusToken, "")
		var reports []struct {
			Name   string `json:"name"`
			Stored int    `json:"stored"`
		}
		if json.Unmarshal([]byte(body), &reports) != nil {
			return false, fmt.Sprint(code, " ", body)
		}
		for _, r := range reports {
			if r.Name == "sparc" {
				return r.Stored == 18, fmt.Sprint(sparcPolls.Load(), " polls, ", body)
			}
		}
		return false, body
	})
	checkSPARC(t, baseURL)
	for _, attr := range []string{"temperature", "co2", "relativeHumidity", "atmosphericPressure", "batteryVoltage"} {
		var history map[string][]struct {
			Value any `json:"value"`
		}
		url := baseURL + "/ngsi-ld/v1/temporal/entities/urn:ngsi-ld:Device:test-001?attrs=" + attr +
			"&timerel=between&timeAt=2026-11-21T00:00:00Z&endTimeAt=2026-11-22T00:00:00Z"
		last := getJSON(t, url, &history)
		if len(history[attr]) != 1 {
			t.Errorf("%s history after two identical polls = %s, want one point", attr, last)
		}
	}
}

// checkSPARC checks the two sensors of the fixture: all five metrics on the first, no co2 on the second.
func checkSPARC(t *testing.T, baseURL string) {
	t.Helper()
	type property struct {
		Value      any    `json:"value"`
		UnitCode   string `json:"unitCode"`
		ObservedAt string `json:"observedAt"`
	}
	want := map[string]map[string]property{
		"urn:ngsi-ld:Device:test-001": {
			"temperature":         {Value: 17.74, UnitCode: "CEL", ObservedAt: "2026-11-21T10:00:00Z"},
			"co2":                 {Value: 413.0, UnitCode: "59", ObservedAt: "2026-11-21T10:00:00Z"},
			"relativeHumidity":    {Value: 39.3, UnitCode: "P1", ObservedAt: "2026-11-21T10:00:00Z"},
			"atmosphericPressure": {Value: 1003.7, UnitCode: "A97", ObservedAt: "2026-11-21T10:00:00Z"},
			"batteryVoltage":      {Value: 3.612, UnitCode: "VLT", ObservedAt: "2026-11-21T10:00:00Z"},
		},
		"urn:ngsi-ld:Device:test-002": {
			"temperature":         {Value: 18.1, UnitCode: "CEL", ObservedAt: "2026-11-21T10:05:00Z"},
			"relativeHumidity":    {Value: 41.2, UnitCode: "P1", ObservedAt: "2026-11-21T10:05:00Z"},
			"atmosphericPressure": {Value: 1003.5, UnitCode: "A97", ObservedAt: "2026-11-21T10:05:00Z"},
			"batteryVoltage":      {Value: 3.587, UnitCode: "VLT", ObservedAt: "2026-11-21T10:05:00Z"},
		},
	}
	for urn, properties := range want {
		waitFor(t, setupDeadline, urn+" from SPARC", func() (bool, string) {
			var entity map[string]json.RawMessage
			last := getJSON(t, baseURL+"/ngsi-ld/v1/entities/"+urn, &entity)
			delete(entity, "id")
			delete(entity, "type")
			if len(entity) != len(properties) {
				return false, last
			}
			for name, wantProperty := range properties {
				var got property
				if json.Unmarshal(entity[name], &got) != nil || got != wantProperty {
					return false, last
				}
			}
			return true, last
		})
	}
}
