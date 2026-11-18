package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel"
	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/model"
)

const (
	roomURN  = "urn:ngsi-ld:Room:k205"
	co2Topic = "sensors/k205/co2"
)

func startBuilding(t *testing.T, brokerURL string) (string, context.CancelFunc, <-chan error) {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "examples", "building.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	entities, err := model.Parse(f, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("Parse(examples/building.yaml): %v", err)
	}
	room, err := core.ParseEntityID(roomURN)
	if err != nil {
		t.Fatal(err)
	}
	return serve(t, gemel.Config{
		SQLitePath: filepath.Join(t.TempDir(), "gemel.db"),
		BrokerURL:  brokerURL,
		Model:      entities,
		Mappings:   []gemel.Mapping{{Topic: co2Topic, EntityID: room, Property: "co2", Unit: "59"}},
		Logger:     slog.New(slog.DiscardHandler),
	})
}

func getJSON(t *testing.T, url string, v any) string {
	t.Helper()
	resp, err := get(t, url)
	if err != nil {
		return err.Error()
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err.Error()
	}
	last := resp.Status + " " + string(body)
	if resp.StatusCode != http.StatusOK {
		return last
	}
	if err := json.Unmarshal(body, v); err != nil {
		return last + ": " + err.Error()
	}
	return last
}

func TestM1Gate(t *testing.T) {
	broker, brokerURL := startBroker(t)
	baseURL, cancel, done := startBuilding(t, brokerURL)

	var room struct {
		IsPartOf struct {
			Object string `json:"object"`
		} `json:"isPartOf"`
	}
	last := getJSON(t, baseURL+"/ngsi-ld/v1/entities/"+roomURN, &room)
	if room.IsPartOf.Object != "urn:ngsi-ld:Floor:k2" {
		t.Errorf("room isPartOf = %q, want urn:ngsi-ld:Floor:k2; got %s", room.IsPartOf.Object, last)
	}
	var site struct {
		Location struct {
			Value struct {
				Coordinates []float64 `json:"coordinates"`
			} `json:"value"`
		} `json:"location"`
	}
	last = getJSON(t, baseURL+"/ngsi-ld/v1/entities/urn:ngsi-ld:Site:solbosch", &site)
	if !reflect.DeepEqual(site.Location.Value.Coordinates, []float64{4.382, 50.813, 80}) {
		t.Errorf("site location = %v, want [4.382 50.813 80]; got %s", site.Location.Value.Coordinates, last)
	}

	waitFor(t, setupDeadline, "subscriber on "+co2Topic, func() (bool, string) {
		return len(broker.Topics.Subscribers(co2Topic).Subscriptions) > 0, "no subscriber"
	})
	readings := []struct {
		value float64
		at    string
	}{
		{400, "10:00:00"},
		{600, "10:30:00"},
		{700, "11:05:00"},
		{900, "12:59:00"},
		{800, "12:00:00"}, // late, third hour
		{111, "10:30:00"}, // duplicate, ignored
		{500, "10:59:59"}, // late, last second of the first hour
	}
	for _, r := range readings {
		payload := fmt.Sprintf(`{"value": %v, "observedAt": "2026-01-01T%sZ"}`, r.value, r.at)
		if err := broker.Publish(co2Topic, []byte(payload), false, 1); err != nil {
			t.Fatalf("Publish: %v", err)
		}
	}

	type triple [3]any
	want := map[string][]triple{
		"avg":        {{500.0, "2026-01-01T10:00:00Z", "2026-01-01T11:00:00Z"}, {700.0, "2026-01-01T11:00:00Z", "2026-01-01T12:00:00Z"}, {850.0, "2026-01-01T12:00:00Z", "2026-01-01T13:00:00Z"}},
		"min":        {{400.0, "2026-01-01T10:00:00Z", "2026-01-01T11:00:00Z"}, {700.0, "2026-01-01T11:00:00Z", "2026-01-01T12:00:00Z"}, {800.0, "2026-01-01T12:00:00Z", "2026-01-01T13:00:00Z"}},
		"max":        {{600.0, "2026-01-01T10:00:00Z", "2026-01-01T11:00:00Z"}, {700.0, "2026-01-01T11:00:00Z", "2026-01-01T12:00:00Z"}, {900.0, "2026-01-01T12:00:00Z", "2026-01-01T13:00:00Z"}},
		"totalCount": {{3.0, "2026-01-01T10:00:00Z", "2026-01-01T11:00:00Z"}, {1.0, "2026-01-01T11:00:00Z", "2026-01-01T12:00:00Z"}, {2.0, "2026-01-01T12:00:00Z", "2026-01-01T13:00:00Z"}},
	}
	temporalURL := baseURL + "/ngsi-ld/v1/temporal/entities/" + roomURN +
		"?attrs=co2&timerel=between&timeAt=2026-01-01T10:00:00Z&endTimeAt=2026-01-01T13:00:00Z" +
		"&options=aggregatedValues&aggrPeriodDuration=PT1H&aggrMethods=avg,min,max,totalCount"
	waitFor(t, setupDeadline, "hourly buckets from "+temporalURL, func() (bool, string) {
		var body struct {
			CO2 map[string]json.RawMessage `json:"co2"`
		}
		last := getJSON(t, temporalURL, &body)
		for method, buckets := range want {
			var got []triple
			if json.Unmarshal(body.CO2[method], &got) != nil || !reflect.DeepEqual(got, buckets) {
				return false, last
			}
		}
		return true, last
	})

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve returned %v, want nil", err)
		}
	case <-time.After(setupDeadline):
		t.Fatal("Serve did not return after cancel")
	}
}
