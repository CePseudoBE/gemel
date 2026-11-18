package api

import (
	"context"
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
	// Raw points are one row each, so their range is kept short; hourly rollups stay small over a year.
	maxRawRange    = 7 * 24 * time.Hour
	maxHourlyRange = 400 * 24 * time.Hour
	// http.Server's WriteTimeout does not cancel the request context, so store reads get their own deadline.
	queryTimeout = 5 * time.Second
	// SQLite has one connection, so long history reads would starve ingest writes past their timeout.
	maxHistoryQueries = 2
)

var (
	aggregationMethods = []string{"avg", "min", "max", "totalCount"}
	// errUnsupported marks a valid NGSI-LD request that Gemel does not implement, answered with 501.
	errUnsupported   = errors.New("not supported")
	errTooManyPoints = fmt.Errorf("more than %d points, narrow the time range or the attributes", maxPoints)
)

type temporalQuery struct {
	attrs      []string
	from, to   time.Time
	aggregated bool
	methods    []string
}

func (h handler) getTemporalEntity(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	select {
	case h.historySlots <- struct{}{}:
		defer func() { <-h.historySlots }()
	default:
		w.Header().Set("Retry-After", "1")
		h.writeJSON(ctx, w, http.StatusServiceUnavailable, problem{
			Type: "about:blank", Title: "Too many history queries", Detail: "retry in a moment",
		})
		return
	}
	id, err := core.ParseEntityID(r.PathValue("id"))
	if err != nil {
		h.writeJSON(ctx, w, http.StatusBadRequest, badRequest("entity ID must be urn:ngsi-ld:<Type>:<id>"))
		return
	}
	q, err := parseTemporalQuery(r.URL.Query())
	if errors.Is(err, errUnsupported) {
		h.writeJSON(ctx, w, http.StatusNotImplemented, problem{
			Type: problemTypeBase + "OperationNotSupported", Title: "Not implemented", Detail: err.Error(),
		})
		return
	}
	if err != nil {
		h.writeJSON(ctx, w, http.StatusBadRequest, badRequest(err.Error()))
		return
	}
	body, err := h.temporalBody(ctx, id, q)
	switch {
	case err == nil:
		h.writeJSON(ctx, w, http.StatusOK, body)
	case errors.Is(err, errTooManyPoints):
		h.writeJSON(ctx, w, http.StatusBadRequest, badRequest(err.Error()))
	case errors.Is(err, store.ErrNotFound):
		h.writeJSON(ctx, w, http.StatusNotFound, problem{
			Type: problemTypeBase + "ResourceNotFound", Title: "Entity not found", Detail: id.String(),
		})
	default:
		h.logger.ErrorContext(ctx, "read history", "id", id.String(), "err", err)
		h.writeJSON(ctx, w, http.StatusInternalServerError, internalError)
	}
}

func (h handler) temporalBody(ctx context.Context, id core.EntityID, q temporalQuery) (map[string]any, error) {
	body := map[string]any{"id": id.String(), "type": id.Type()}
	budget := maxPoints
	for _, attr := range q.attrs {
		var (
			value any
			used  int
			err   error
		)
		if q.aggregated {
			value, used, err = h.hourly(ctx, id, attr, q)
		} else {
			value, used, err = h.points(ctx, id, attr, q, budget)
		}
		if err != nil {
			return nil, fmt.Errorf("attribute %s: %w", attr, err)
		}
		if budget -= used; budget < 0 {
			return nil, errTooManyPoints
		}
		body[attr] = value
	}
	return body, nil
}

func (h handler) points(ctx context.Context, id core.EntityID, attr string, q temporalQuery, budget int) (any, int, error) {
	// One more than the budget tells a full budget apart from an overflow.
	points, err := h.history.Range(ctx, id, attr, q.from, q.to, budget+1)
	if err != nil {
		return nil, 0, err
	}
	instances := make([]property, 0, len(points))
	for _, p := range points {
		instances = append(instances, property{
			Type:       "Property",
			Value:      jsonValue(p.Value),
			ObservedAt: p.ObservedAt.UTC().Format(time.RFC3339Nano),
		})
	}
	return instances, len(points), nil
}

func (h handler) hourly(ctx context.Context, id core.EntityID, attr string, q temporalQuery) (any, int, error) {
	buckets, err := h.history.Hourly(ctx, id, attr, q.from, q.to)
	if err != nil {
		return nil, 0, err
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
	return aggregated, len(buckets) * len(q.methods), nil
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
	items := strings.Split(list, ",")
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
