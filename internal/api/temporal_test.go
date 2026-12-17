package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/api"
	"github.com/CePseudoBE/gemel/store"
)

type rangeCall struct {
	id       core.EntityID
	property string
	from, to time.Time
	limit    int
}

type fakeHistory struct {
	points  map[string][]store.Point
	buckets map[string][]core.HourlyBucket
	err     error
	calls   []rangeCall
}

func (f *fakeHistory) Append(context.Context, []core.Change) error {
	return errors.New("not used")
}

func (f *fakeHistory) Range(_ context.Context, id core.EntityID, property string, from, to time.Time, limit int) ([]store.Point, error) {
	f.calls = append(f.calls, rangeCall{id, property, from, to, limit})
	if f.err != nil {
		return nil, f.err
	}
	points := f.points[property]
	for len(points) > 0 && points[0].ObservedAt.Before(from) {
		points = points[1:]
	}
	return points[:min(limit, len(points))], nil
}

func (f *fakeHistory) Hourly(_ context.Context, id core.EntityID, property string, from, to time.Time) ([]core.HourlyBucket, error) {
	f.calls = append(f.calls, rangeCall{id: id, property: property, from: from, to: to})
	if f.err != nil {
		return nil, f.err
	}
	return f.buckets[property], nil
}

func TestGetTemporalEntity(t *testing.T) {
	const (
		problemBase = "https://uri.etsi.org/ngsi-ld/errors/"
		base        = "/ngsi-ld/v1/temporal/entities/urn:ngsi-ld:Room:K2.05"
		between     = "?timerel=between&timeAt=2026-01-01T10:00:00Z&endTimeAt=2026-01-01T13:00:00Z"
		aggregated  = "&options=aggregatedValues&aggrPeriodDuration=PT1H"
	)
	t0 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	room := mustParseID(t, "urn:ngsi-ld:Room:K2.05")
	many := make([]store.Point, 100_001)
	for i := range many {
		many[i] = store.Point{ObservedAt: t0.Add(time.Duration(i) * time.Millisecond), Value: core.NumberValue(1)}
	}
	texts := make([]store.Point, 2049)
	for i := range texts {
		texts[i] = store.Point{ObservedAt: t0.Add(time.Duration(i) * time.Second), Value: core.TextValue(strings.Repeat("a", 4096))}
	}
	year := make([]core.HourlyBucket, 400*24)
	for i := range year {
		year[i] = core.HourlyBucket{Hour: t0.Add(time.Duration(i) * time.Hour), Avg: 1, Min: 1, Max: 1, Count: 1}
	}
	var halfCalls []rangeCall
	for page := range 6 {
		halfCalls = append(halfCalls, rangeCall{id: room, property: "half", from: t0, to: t0.Add(3 * time.Hour), limit: 10_000})
		if page > 0 {
			halfCalls[page].from = many[page*10_000-1].ObservedAt.Add(time.Nanosecond)
		}
	}
	history := func() *fakeHistory {
		return &fakeHistory{
			points: map[string][]store.Point{
				"co2":   {{ObservedAt: t0, Value: core.NumberValue(400)}, {ObservedAt: t0.Add(time.Minute), Value: core.NumberValue(500)}},
				"state": {{ObservedAt: t0, Value: core.TextValue("open")}},
				"many":  many,
				"half":  many[:50_000],
				"rest":  many[50_000:100_000],
				"over":  many[50_000:],
				"texts": texts,
				"fits":  texts[:2048],
			},
			buckets: map[string][]core.HourlyBucket{
				"year1": year,
				"year2": year,
				"year3": year,
				"co2": {
					{Hour: t0, Avg: 450, Min: 400, Max: 500, Count: 2},
					{Hour: t0.Add(2 * time.Hour), Avg: 700, Min: 700, Max: 700, Count: 1},
				},
			},
		}
	}
	tests := []struct {
		name          string
		history       *fakeHistory
		path          string
		wantStatus    int
		wantBody      map[string]any
		wantErrorType string
		wantCalls     []rangeCall
		wantLog       string
	}{
		{
			name:       "raw values",
			history:    history(),
			path:       base + between + "&attrs=co2,state",
			wantStatus: http.StatusOK,
			wantBody: map[string]any{
				"id":   "urn:ngsi-ld:Room:K2.05",
				"type": "Room",
				"co2": []any{
					map[string]any{"type": "Property", "value": 400.0, "observedAt": "2026-01-01T10:00:00Z"},
					map[string]any{"type": "Property", "value": 500.0, "observedAt": "2026-01-01T10:01:00Z"},
				},
				"state": []any{map[string]any{"type": "Property", "value": "open", "observedAt": "2026-01-01T10:00:00Z"}},
			},
		},
		{
			name:       "hourly aggregation",
			history:    history(),
			path:       base + between + aggregated + "&attrs=co2&aggrMethods=avg,min,max,totalCount",
			wantStatus: http.StatusOK,
			wantBody: map[string]any{
				"id":   "urn:ngsi-ld:Room:K2.05",
				"type": "Room",
				"co2": map[string]any{
					"type": "Property",
					"avg": []any{
						[]any{450.0, "2026-01-01T10:00:00Z", "2026-01-01T11:00:00Z"},
						[]any{700.0, "2026-01-01T12:00:00Z", "2026-01-01T13:00:00Z"},
					},
					"min": []any{
						[]any{400.0, "2026-01-01T10:00:00Z", "2026-01-01T11:00:00Z"},
						[]any{700.0, "2026-01-01T12:00:00Z", "2026-01-01T13:00:00Z"},
					},
					"max": []any{
						[]any{500.0, "2026-01-01T10:00:00Z", "2026-01-01T11:00:00Z"},
						[]any{700.0, "2026-01-01T12:00:00Z", "2026-01-01T13:00:00Z"},
					},
					"totalCount": []any{
						[]any{2.0, "2026-01-01T10:00:00Z", "2026-01-01T11:00:00Z"},
						[]any{1.0, "2026-01-01T12:00:00Z", "2026-01-01T13:00:00Z"},
					},
				},
			},
		},
		{
			name:       "one method and no buckets",
			history:    history(),
			path:       base + between + aggregated + "&attrs=humidity&aggrMethods=avg",
			wantStatus: http.StatusOK,
			wantBody: map[string]any{
				"id":       "urn:ngsi-ld:Room:K2.05",
				"type":     "Room",
				"humidity": map[string]any{"type": "Property", "avg": []any{}},
			},
		},
		{
			name:       "time range passed to the store",
			history:    history(),
			path:       "/ngsi-ld/v1/temporal/entities/urn:ngsi-ld:Room:K2.05?timerel=between&timeAt=2026-01-01T11:00:00%2B01:00&endTimeAt=2026-01-01T13:00:00Z&attrs=co2",
			wantStatus: http.StatusOK,
			wantCalls:  []rangeCall{{id: room, property: "co2", from: t0, to: t0.Add(3 * time.Hour), limit: 10_000}},
		},
		{
			name:       "values read in pages",
			history:    history(),
			path:       base + between + "&attrs=half,co2",
			wantStatus: http.StatusOK,
			wantCalls:  append(halfCalls, rangeCall{id: room, property: "co2", from: t0, to: t0.Add(3 * time.Hour), limit: 10_000}),
		},
		{name: "exactly the point budget across attributes", history: history(), path: base + between + "&attrs=half,rest", wantStatus: http.StatusOK},
		{name: "one point over the budget across attributes", history: history(), path: base + between + "&attrs=half,over", wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "hourly values within the budget", history: history(), path: base + between + aggregated + "&aggrMethods=avg,min,max,totalCount&attrs=year1,year2", wantStatus: http.StatusOK},
		{name: "hourly values over the budget", history: history(), path: base + between + aggregated + "&aggrMethods=avg,min,max,totalCount&attrs=year1,year2,year3", wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "exactly the text budget", history: history(), path: base + between + "&attrs=fits", wantStatus: http.StatusOK},
		{name: "one text over the budget", history: history(), path: base + between + "&attrs=texts", wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "text over the budget across attributes", history: history(), path: base + between + "&attrs=fits,state", wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{
			name:       "hourly range passed to the store",
			history:    history(),
			path:       base + between + aggregated + "&attrs=co2&aggrMethods=avg",
			wantStatus: http.StatusOK,
			wantCalls:  []rangeCall{{id: room, property: "co2", from: t0, to: t0.Add(3 * time.Hour)}},
		},
		{name: "raw range of exactly 7 days", history: history(), path: base + "?timerel=between&timeAt=2026-01-01T00:00:00Z&endTimeAt=2026-01-08T00:00:00Z&attrs=co2", wantStatus: http.StatusOK},
		{name: "hourly range of exactly 400 days", history: history(), path: base + "?timerel=between&timeAt=2026-01-01T00:00:00Z&endTimeAt=2027-02-05T00:00:00Z&attrs=co2&aggrMethods=avg" + aggregated, wantStatus: http.StatusOK},
		{name: "too many points", history: history(), path: base + between + "&attrs=many", wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "too many points across attributes", history: history(), path: base + between + "&attrs=half,co2,many", wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "reserved attr id", history: history(), path: base + between + "&attrs=id", wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "reserved attr @context", history: history(), path: base + between + "&attrs=%40context", wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "attr listed twice", history: history(), path: base + between + "&attrs=co2,co2", wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "method listed twice", history: history(), path: base + between + aggregated + "&attrs=co2&aggrMethods=avg,avg", wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "empty range", history: history(), path: base + "?timerel=between&timeAt=2026-01-01T10:00:00Z&endTimeAt=2026-01-01T10:00:00Z&attrs=co2", wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "bad endTimeAt", history: history(), path: base + "?timerel=between&timeAt=2026-01-01T10:00:00Z&endTimeAt=soon&attrs=co2", wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "timerel after", history: history(), path: base + "?timerel=after&timeAt=2026-01-01T10:00:00Z&attrs=co2", wantStatus: http.StatusNotImplemented, wantErrorType: problemBase + "OperationNotSupported"},
		{name: "unknown entity", history: &fakeHistory{err: fmt.Errorf("x: %w", store.ErrNotFound)}, path: base + between + "&attrs=co2", wantStatus: http.StatusNotFound, wantErrorType: problemBase + "ResourceNotFound"},
		{name: "store failure", history: &fakeHistory{err: errors.New("disk on fire")}, path: base + between + "&attrs=co2", wantStatus: http.StatusInternalServerError, wantErrorType: problemBase + "InternalError", wantLog: "disk on fire"},
		{name: "invalid id", history: history(), path: "/ngsi-ld/v1/temporal/entities/room" + between + "&attrs=co2", wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "no attrs", history: history(), path: base + between, wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "empty attr", history: history(), path: base + between + "&attrs=co2,", wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "too many attrs", history: history(), path: base + between + "&attrs=" + strings.Repeat("a,", 16) + "a", wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "no timerel", history: history(), path: base + "?timeAt=2026-01-01T10:00:00Z&endTimeAt=2026-01-01T13:00:00Z&attrs=co2", wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "timerel before", history: history(), path: base + "?timerel=before&timeAt=2026-01-01T10:00:00Z&attrs=co2", wantStatus: http.StatusNotImplemented, wantErrorType: problemBase + "OperationNotSupported"},
		{name: "bad timeAt", history: history(), path: base + "?timerel=between&timeAt=yesterday&endTimeAt=2026-01-01T13:00:00Z&attrs=co2", wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "missing endTimeAt", history: history(), path: base + "?timerel=between&timeAt=2026-01-01T10:00:00Z&attrs=co2", wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "end before start", history: history(), path: base + "?timerel=between&timeAt=2026-01-01T13:00:00Z&endTimeAt=2026-01-01T10:00:00Z&attrs=co2", wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "raw range too long", history: history(), path: base + "?timerel=between&timeAt=2026-01-01T00:00:00Z&endTimeAt=2026-01-09T00:00:00Z&attrs=co2", wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "hourly range too long", history: history(), path: base + "?timerel=between&timeAt=2026-01-01T00:00:00Z&endTimeAt=2027-03-01T00:00:00Z&attrs=co2&aggrMethods=avg" + aggregated, wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "other period", history: history(), path: base + between + "&attrs=co2&options=aggregatedValues&aggrMethods=avg&aggrPeriodDuration=P1D", wantStatus: http.StatusNotImplemented, wantErrorType: problemBase + "OperationNotSupported"},
		{name: "no period", history: history(), path: base + between + "&attrs=co2&options=aggregatedValues&aggrMethods=avg", wantStatus: http.StatusNotImplemented, wantErrorType: problemBase + "OperationNotSupported"},
		{name: "no methods", history: history(), path: base + between + aggregated + "&attrs=co2", wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "unknown method", history: history(), path: base + between + aggregated + "&attrs=co2&aggrMethods=median", wantStatus: http.StatusBadRequest, wantErrorType: problemBase + "BadRequestData"},
		{name: "other option", history: history(), path: base + between + "&attrs=co2&options=temporalValues", wantStatus: http.StatusNotImplemented, wantErrorType: problemBase + "OperationNotSupported"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			handler := api.New(api.Config{Entities: &fakeStore{}, History: tt.history, Logger: slog.New(slog.NewTextHandler(&logs, nil))})
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tt.wantStatus, rec.Body)
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
			if !strings.Contains(logs.String(), tt.wantLog) {
				t.Errorf("logs = %q, want them to contain %q", logs.String(), tt.wantLog)
			}
			if strings.Contains(rec.Body.String(), "disk on fire") {
				t.Errorf("body leaks the internal error: %s", rec.Body)
			}
			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("body is not JSON: %v; body: %s", err, rec.Body)
			}
			if tt.wantErrorType != "" {
				if body["type"] != tt.wantErrorType {
					t.Errorf("problem type = %v, want %q; body: %s", body["type"], tt.wantErrorType, rec.Body)
				}
				return
			}
			if tt.wantBody != nil && !reflect.DeepEqual(body, tt.wantBody) {
				t.Errorf("body = %v, want %v", body, tt.wantBody)
			}
			if tt.wantCalls == nil {
				return
			}
			if len(tt.history.calls) != len(tt.wantCalls) {
				t.Fatalf("store calls = %+v, want %+v", tt.history.calls, tt.wantCalls)
			}
			for i, want := range tt.wantCalls {
				got := tt.history.calls[i]
				if got.id != want.id || got.property != want.property || !got.from.Equal(want.from) || !got.to.Equal(want.to) || got.limit != want.limit {
					t.Errorf("call %d = %+v, want %+v", i, got, want)
				}
			}
		})
	}
}

// blockingHistory holds every Range call until release is closed, so a test can fill the query slots.
type blockingHistory struct {
	fakeHistory
	entered chan struct{}
	release chan struct{}
}

func (b *blockingHistory) Range(ctx context.Context, _ core.EntityID, _ string, _, _ time.Time, _ int) ([]store.Point, error) {
	b.entered <- struct{}{}
	select {
	case <-b.release:
	case <-ctx.Done():
	}
	return nil, nil
}

func TestGetTemporalEntityLimitsConcurrentQueries(t *testing.T) {
	history := &blockingHistory{entered: make(chan struct{}), release: make(chan struct{})}
	handler := api.New(api.Config{Entities: &fakeStore{}, History: history, Logger: slog.New(slog.DiscardHandler)})
	url := "/ngsi-ld/v1/temporal/entities/urn:ngsi-ld:Room:K2.05?timerel=between&timeAt=2026-01-01T10:00:00Z&endTimeAt=2026-01-01T11:00:00Z&attrs=co2"
	serve := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, url, nil))
		return rec
	}

	done := make(chan int, 2)
	for range 2 {
		go func() { done <- serve().Code }()
		<-history.entered
	}
	busy := serve()
	if busy.Code != http.StatusServiceUnavailable || busy.Header().Get("Retry-After") == "" {
		t.Errorf("third query: status %d, Retry-After %q; want 503 with Retry-After", busy.Code, busy.Header().Get("Retry-After"))
	}
	close(history.release)
	for range 2 {
		if code := <-done; code != http.StatusOK {
			t.Errorf("held query status = %d, want 200", code)
		}
	}
	go func() { <-history.entered }()
	if code := serve().Code; code != http.StatusOK {
		t.Errorf("query after release: status %d, want 200", code)
	}
}

// stuckWriter is a reader that takes nothing of the answer until release is closed.
type stuckWriter struct {
	*httptest.ResponseRecorder
	writing chan struct{}
	release chan struct{}
}

func (s stuckWriter) Write(body []byte) (int, error) {
	s.writing <- struct{}{}
	<-s.release
	return s.ResponseRecorder.Write(body)
}

func TestSlowReadersLeaveHistoryToOthers(t *testing.T) {
	const maxAnswers = 8
	handler := api.New(api.Config{Entities: &fakeStore{}, History: emptyHistory{}, Logger: slog.New(slog.DiscardHandler)})
	url := "/ngsi-ld/v1/temporal/entities/urn:ngsi-ld:Room:K2.05?timerel=between&timeAt=2026-01-01T10:00:00Z&endTimeAt=2026-01-01T11:00:00Z&attrs=co2"
	status := func() int {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, url, nil))
		return rec.Code
	}
	writing, release := make(chan struct{}), make(chan struct{})
	var readers sync.WaitGroup
	for i := range maxAnswers {
		if code := status(); code != http.StatusOK {
			t.Errorf("query beside %d slow readers = %d, want 200", i, code)
		}
		readers.Go(func() {
			handler.ServeHTTP(stuckWriter{httptest.NewRecorder(), writing, release}, httptest.NewRequest(http.MethodGet, url, nil))
		})
		<-writing
	}
	if code := status(); code != http.StatusServiceUnavailable {
		t.Errorf("query beside %d slow readers = %d, want 503", maxAnswers, code)
	}
	close(release)
	readers.Wait()
	if code := status(); code != http.StatusOK {
		t.Errorf("query after the slow readers = %d, want 200", code)
	}
}

// emptyHistory is safe for concurrent use, unlike fakeHistory, which records its calls.
type emptyHistory struct{ store.HistoryStore }

func (emptyHistory) Range(context.Context, core.EntityID, string, time.Time, time.Time, int) ([]store.Point, error) {
	return nil, nil
}
