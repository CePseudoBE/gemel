package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

const (
	maxAttrs = 16
	// The point budget covers the whole response, whatever the number of attributes.
	maxPoints = 100_000
	// One text can be as large as hundreds of numbers, so texts have a budget of their own.
	maxTextBytes = 8 << 20
	// Reading in pages stops at the text budget before the rest is in memory.
	pageSize = 10_000
	// Raw points are one row each, so their range is kept short; hourly rollups stay small over a year.
	maxRawRange    = 7 * 24 * time.Hour
	maxHourlyRange = 400 * 24 * time.Hour
	// http.Server's WriteTimeout does not cancel the request context, so store reads get their own deadline.
	queryTimeout = 5 * time.Second
	// SQLite has one connection, so long history reads would starve ingest writes past their timeout.
	maxHistoryQueries = 2
	// maxHistoryAnswers is how many answers may be in memory, most of them waiting for a slow reader.
	maxHistoryAnswers = 8
)

var (
	aggregationMethods = []string{"avg", "min", "max", "totalCount"}
	// errUnsupported marks a valid NGSI-LD request that Gemel does not implement, answered with 501.
	errUnsupported   = errors.New("not supported")
	errTooManyPoints = fmt.Errorf("more than %d points, narrow the time range or the attributes", maxPoints)
	errTooMuchText   = fmt.Errorf("more than %d MB of text, narrow the time range or the attributes", maxTextBytes>>20)
)

// budget is what one answer may still hold.
type budget struct {
	points, textBytes int
}

func (b *budget) spendPoints(n int) error {
	if b.points -= n; b.points < 0 {
		return errTooManyPoints
	}
	return nil
}

func (b *budget) spendText(n int) error {
	if b.textBytes -= n; b.textBytes < 0 {
		return errTooMuchText
	}
	return nil
}

type temporalQuery struct {
	attrs      []string
	from, to   time.Time
	aggregated bool
	methods    []string
}

func (h handler) getTemporalEntity(w http.ResponseWriter, r *http.Request, id core.EntityID) {
	ctx := r.Context()
	select {
	case h.answerSlots <- struct{}{}:
		defer func() { <-h.answerSlots }()
	default:
		h.writeBusy(ctx, w, "Too many history queries")
		return
	}
	values, err := parseQueryString(r)
	if err != nil {
		h.refuseQuery(ctx, w, err)
		return
	}
	q, err := parseTemporalQuery(values)
	if err != nil {
		h.refuseQuery(ctx, w, err)
		return
	}
	body, err := h.encodedHistory(ctx, id, q)
	switch {
	case err == nil:
		h.writeBody(ctx, w, http.StatusOK, body)
	case errors.Is(err, errBusy):
		h.writeBusy(ctx, w, "Too many history queries")
	case errors.Is(err, errTooManyPoints), errors.Is(err, errTooMuchText):
		h.writeJSON(ctx, w, http.StatusBadRequest, badRequest(err.Error()))
	case errors.Is(err, store.ErrNotFound):
		h.writeJSON(ctx, w, http.StatusNotFound, notFound(id))
	default:
		h.Logger.ErrorContext(ctx, "read history", "id", id.String(), "err", err)
		h.writeJSON(ctx, w, http.StatusInternalServerError, internalError)
	}
}

// encodedHistory frees the query slot before the answer is written, so that a slow reader does not keep others from the store.
func (h handler) encodedHistory(ctx context.Context, id core.EntityID, q temporalQuery) ([]byte, error) {
	select {
	case h.historySlots <- struct{}{}:
		defer func() { <-h.historySlots }()
	default:
		return nil, errBusy
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	body, err := h.temporalBody(ctx, id, q)
	if err != nil {
		return nil, err
	}
	return json.Marshal(body)
}

func (h handler) temporalBody(ctx context.Context, id core.EntityID, q temporalQuery) (map[string]any, error) {
	body := map[string]any{"id": id.String(), "type": id.Type()}
	left := &budget{points: maxPoints, textBytes: maxTextBytes}
	read := h.points
	if q.aggregated {
		read = h.hourly
	}
	for _, attr := range q.attrs {
		value, err := read(ctx, id, attr, q, left)
		if err != nil {
			return nil, fmt.Errorf("attribute %s: %w", attr, err)
		}
		body[attr] = value
	}
	return body, nil
}

func (h handler) points(ctx context.Context, id core.EntityID, attr string, q temporalQuery, left *budget) (any, error) {
	instances := []property{}
	for from := q.from; ; {
		// One more than the budget tells a full budget apart from an overflow.
		limit := min(pageSize, left.points+1)
		points, err := h.History.Range(ctx, id, attr, from, q.to, limit)
		if err != nil {
			return nil, err
		}
		if err := left.spendPoints(len(points)); err != nil {
			return nil, err
		}
		for _, p := range points {
			text, _ := p.Value.Text()
			if err := left.spendText(len(text)); err != nil {
				return nil, err
			}
			instances = append(instances, property{
				Type:       "Property",
				Value:      jsonValue(p.Value),
				ObservedAt: p.ObservedAt.UTC().Format(time.RFC3339Nano),
			})
		}
		if len(points) < limit {
			return instances, nil
		}
		from = points[len(points)-1].ObservedAt.Add(time.Nanosecond)
	}
}

func (h handler) hourly(ctx context.Context, id core.EntityID, attr string, q temporalQuery, left *budget) (any, error) {
	buckets, err := h.History.Hourly(ctx, id, attr, q.from, q.to)
	if err != nil {
		return nil, err
	}
	if err := left.spendPoints(len(buckets) * len(q.methods)); err != nil {
		return nil, err
	}
	aggregated := map[string]any{"type": "Property"}
	for _, method := range q.methods {
		aggregated[method] = make([][3]any, 0, len(buckets))
	}
	for _, b := range buckets {
		start := b.Hour.UTC().Format(time.RFC3339)
		end := b.Hour.Add(time.Hour).UTC().Format(time.RFC3339)
		for _, method := range q.methods {
			aggregated[method] = append(aggregated[method].([][3]any), [3]any{bucketValue(b, method), start, end})
		}
	}
	return aggregated, nil
}

func bucketValue(b core.HourlyBucket, method string) any {
	switch method {
	case "avg":
		return b.Avg
	case "min":
		return b.Min
	case "max":
		return b.Max
	case "totalCount":
		return b.Count
	}
	return nil
}

func parseTemporalQuery(values url.Values) (temporalQuery, error) {
	var q temporalQuery
	switch options := values.Get("options"); options {
	case "":
	case "aggregatedValues":
		q.aggregated = true
	default:
		return q, fmt.Errorf("%w: options=%q", errUnsupported, options)
	}
	if q.aggregated {
		if period := values.Get("aggrPeriodDuration"); period != "PT1H" {
			return q, fmt.Errorf("%w: aggrPeriodDuration %q, only PT1H", errUnsupported, period)
		}
		methods, err := splitList(values.Get("aggrMethods"), "aggrMethods", len(aggregationMethods))
		if err != nil {
			return q, err
		}
		for _, m := range methods {
			if !slices.Contains(aggregationMethods, m) {
				return q, fmt.Errorf("aggrMethods: unknown method %q", m)
			}
		}
		q.methods = methods
	}
	switch timerel := values.Get("timerel"); timerel {
	case "between":
	case "before", "after":
		return q, fmt.Errorf("%w: timerel=%q, only between", errUnsupported, timerel)
	default:
		return q, errors.New("timerel=between with timeAt and endTimeAt is required")
	}
	var err error
	if q.from, err = time.Parse(time.RFC3339Nano, values.Get("timeAt")); err != nil {
		return q, errors.New("timeAt must be an RFC 3339 date-time")
	}
	if q.to, err = time.Parse(time.RFC3339Nano, values.Get("endTimeAt")); err != nil {
		return q, errors.New("endTimeAt must be an RFC 3339 date-time")
	}
	limit := maxRawRange
	if q.aggregated {
		limit = maxHourlyRange
	}
	if !q.from.Before(q.to) || q.to.Sub(q.from) > limit {
		return q, fmt.Errorf("endTimeAt must be after timeAt and at most %s later", limit)
	}
	if q.attrs, err = splitList(values.Get("attrs"), "attrs", maxAttrs); err != nil {
		return q, err
	}
	for _, attr := range q.attrs {
		if err := core.ValidatePropertyName(attr); err != nil {
			return q, fmt.Errorf("attrs: %w", err)
		}
	}
	return q, nil
}

// splitList rejects duplicates, since each item costs a store read and the response keeps only one.
func splitList(list, name string, limit int) ([]string, error) {
	if list == "" {
		return nil, fmt.Errorf("%s is required", name)
	}
	items := strings.SplitN(list, ",", limit+1)
	if len(items) > limit {
		return nil, fmt.Errorf("%s: at most %d items", name, limit)
	}
	for i, item := range items {
		if item == "" {
			return nil, fmt.Errorf("%s: empty item", name)
		}
		if slices.Contains(items[:i], item) {
			return nil, fmt.Errorf("%s: %q listed twice", name, item)
		}
	}
	return items, nil
}

func badRequest(detail string) problem {
	return problem{Type: problemTypeBase + "BadRequestData", Title: "Bad request", Detail: detail}
}
