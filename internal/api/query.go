package api

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/CePseudoBE/gemel/core"
)

const (
	defaultPageSize = 20
	maxPageSize     = 1000
	maxTerms        = 16
	maxTypes        = 16
)

// entityQuery is the supported part of an NGSI-LD entity query; every condition that is set must hold.
type entityQuery struct {
	types         []string
	terms         []term
	area          *area
	limit, offset int
	count         bool
}

// term compares one attribute, or only asks for it when operator is empty.
type term struct {
	name, operator string
	value          core.Value
}

// area is a rectangle in degrees, borders included.
type area struct {
	minLon, minLat, maxLon, maxLat float64
}

func (a area) contains(g core.GPS) bool {
	return g.Lon >= a.minLon && g.Lon <= a.maxLon && g.Lat >= a.minLat && g.Lat <= a.maxLat
}

func parseEntityQuery(values url.Values) (entityQuery, error) {
	q := entityQuery{limit: defaultPageSize}
	for name, given := range values {
		if len(given) > 1 {
			return q, fmt.Errorf("%s given twice", name)
		}
	}
	for name := range values {
		if !slices.Contains([]string{"type", "q", "georel", "geometry", "coordinates", "limit", "offset", "count"}, name) {
			return q, fmt.Errorf("%w: parameter %q", errUnsupported, name)
		}
	}
	var err error
	if values.Has("type") {
		if strings.ContainsAny(values.Get("type"), "|;()") {
			return q, fmt.Errorf("%w: type=%q, only names joined by commas", errUnsupported, values.Get("type"))
		}
		if q.types, err = splitList(values.Get("type"), "type", maxTypes); err != nil {
			return q, err
		}
	}
	if values.Has("q") {
		if q.terms, err = parseTerms(values.Get("q")); err != nil {
			return q, err
		}
	}
	if values.Has("georel") || values.Has("geometry") || values.Has("coordinates") {
		if q.area, err = parseArea(values); err != nil {
			return q, err
		}
	}
	return q, q.parsePage(values)
}

func (q *entityQuery) parsePage(values url.Values) error {
	var err error
	if values.Has("limit") {
		if q.limit, err = strconv.Atoi(values.Get("limit")); err != nil || q.limit < 0 || q.limit > maxPageSize {
			return fmt.Errorf("limit must be 0 to %d", maxPageSize)
		}
	}
	if values.Has("offset") {
		if q.offset, err = strconv.Atoi(values.Get("offset")); err != nil || q.offset < 0 {
			return errors.New("offset must be 0 or more")
		}
	}
	if values.Has("count") {
		if q.count, err = strconv.ParseBool(values.Get("count")); err != nil {
			return errors.New("count must be true or false")
		}
	}
	if q.limit == 0 && !q.count {
		return errors.New("limit=0 needs count=true")
	}
	return nil
}

// parseTerms reads comparisons joined by ";", such as: co2>=1000;name=="Lab; K2.05".
func parseTerms(q string) ([]term, error) {
	var terms []term
	for {
		if len(terms) == maxTerms {
			return nil, fmt.Errorf("q: at most %d terms", maxTerms)
		}
		t, rest, err := parseTerm(q)
		if err != nil {
			return nil, fmt.Errorf("q: %w", err)
		}
		terms = append(terms, t)
		if rest == "" {
			return terms, nil
		}
		q = rest[1:]
	}
}

// parseTerm returns the first term of q and the rest, which is empty or starts with ";".
func parseTerm(q string) (term, string, error) {
	end := strings.IndexAny(q, "=!<>~;|()[]")
	if end < 0 {
		end = len(q)
	}
	t, rest := term{name: q[:end]}, q[end:]
	if strings.HasPrefix(rest, "(") {
		return term{}, "", fmt.Errorf("%w: groups", errUnsupported)
	}
	if err := core.ValidatePropertyName(t.name); err != nil {
		return term{}, "", err
	}
	if strings.Contains(t.name, ".") {
		return term{}, "", fmt.Errorf("%w: %q, only whole attributes, not a path into one", errUnsupported, t.name)
	}
	if rest == "" || rest[0] == ';' {
		return t, rest, nil
	}
	for _, operator := range []string{"==", "!=", ">=", "<=", ">", "<"} {
		if after, ok := strings.CutPrefix(rest, operator); ok {
			t.operator = operator
			var err error
			t.value, rest, err = parseOperand(after)
			if err == nil && operator != "==" && operator != "!=" && isBool(t.value) {
				err = fmt.Errorf("%q does not compare true and false", operator)
			}
			return t, rest, err
		}
	}
	return term{}, "", fmt.Errorf("%w: %q, only comparisons joined by %q", errUnsupported, rest, ";")
}

func isBool(v core.Value) bool {
	_, ok := v.Bool()
	return ok
}

func parseOperand(s string) (core.Value, string, error) {
	if strings.HasPrefix(s, `"`) {
		var text string
		decoder := json.NewDecoder(strings.NewReader(s))
		if err := decoder.Decode(&text); err != nil {
			return core.Value{}, "", errors.New("a text is not a closed JSON string")
		}
		rest := s[decoder.InputOffset():]
		if rest != "" && rest[0] != ';' {
			return core.Value{}, "", fmt.Errorf("%w: %q after a text", errUnsupported, rest)
		}
		return core.TextValue(text), rest, nil
	}
	operand, _, _ := strings.Cut(s, ";")
	rest := s[len(operand):]
	switch operand {
	case "true", "false":
		return core.BoolValue(operand == "true"), rest, nil
	}
	if number, err := strconv.ParseFloat(operand, 64); err == nil && !math.IsNaN(number) && !math.IsInf(number, 0) {
		return core.NumberValue(number), rest, nil
	}
	// Relationships are compared with the bare ID of their target.
	if id, err := core.ParseEntityID(operand); err == nil {
		return core.TextValue(id.String()), rest, nil
	}
	_, notDate := time.Parse(time.DateOnly, operand)
	if strings.ContainsAny(operand, "|()[],:") || strings.Contains(operand, "..") || notDate == nil {
		return core.Value{}, "", fmt.Errorf("%w: %q, only one number, boolean, text or entity ID", errUnsupported, operand)
	}
	return core.Value{}, "", fmt.Errorf("%q must be a number, true, false, an entity ID or a text in double quotes", operand)
}

// parseArea accepts only a rectangle along the meridians, the one shape the store can be searched by without geometry code.
func parseArea(values url.Values) (*area, error) {
	if !values.Has("georel") || !values.Has("geometry") || !values.Has("coordinates") {
		return nil, errors.New("georel, geometry and coordinates go together")
	}
	if values.Get("georel") != "within" || values.Get("geometry") != "Polygon" {
		return nil, fmt.Errorf("%w: only georel=within with geometry=Polygon", errUnsupported)
	}
	var rings [][][]float64
	if err := json.Unmarshal([]byte(values.Get("coordinates")), &rings); err != nil || len(rings) == 0 {
		return nil, errors.New("coordinates must be a GeoJSON polygon")
	}
	ring := rings[0]
	if len(rings) > 1 || len(ring) != 5 {
		return nil, fmt.Errorf("%w: only a rectangle of 5 points, the last one equal to the first", errUnsupported)
	}
	for _, point := range ring {
		if len(point) == 3 {
			return nil, fmt.Errorf("%w: coordinates with an altitude", errUnsupported)
		}
		if len(point) != 2 || math.Abs(point[0]) > 180 || math.Abs(point[1]) > 90 {
			return nil, errors.New("coordinates must be [longitude, latitude] in degrees")
		}
	}
	a := area{minLon: ring[0][0], minLat: ring[0][1], maxLon: ring[2][0], maxLat: ring[2][1]}
	corner := func(i int, lon, lat float64) bool { return ring[i][0] == lon && ring[i][1] == lat }
	lonFirst := corner(1, a.maxLon, a.minLat) && corner(3, a.minLon, a.maxLat)
	latFirst := corner(1, a.minLon, a.maxLat) && corner(3, a.maxLon, a.minLat)
	if !corner(4, a.minLon, a.minLat) || !lonFirst && !latFirst {
		return nil, fmt.Errorf("%w: only a rectangle along the meridians", errUnsupported)
	}
	a.minLon, a.maxLon = min(a.minLon, a.maxLon), max(a.minLon, a.maxLon)
	a.minLat, a.maxLat = min(a.minLat, a.maxLat), max(a.minLat, a.maxLat)
	return &a, nil
}

func (q entityQuery) matches(e core.Entity, parentOf func(core.Entity) (core.Entity, bool)) bool {
	if q.types != nil && !slices.Contains(q.types, e.ID.Type()) {
		return false
	}
	for _, t := range q.terms {
		if !t.matches(e) {
			return false
		}
	}
	if q.area == nil {
		return true
	}
	position, ok := core.Locate(e, parentOf)
	return ok && q.area.contains(position)
}

// matches never holds for an attribute that e does not have, not even with "!=".
func (t term) matches(e core.Entity) bool {
	var value core.Value
	if property, ok := e.Properties[t.name]; ok {
		value = property.Value
	} else if target, ok := e.Relationships[t.name]; ok {
		value = core.TextValue(target.String())
	} else {
		return false
	}
	switch t.operator {
	case "":
		return true
	case "==":
		return value == t.value
	case "!=":
		return value != t.value
	}
	order, ok := compare(value, t.value)
	if !ok {
		return false
	}
	switch t.operator {
	case ">":
		return order > 0
	case ">=":
		return order >= 0
	case "<":
		return order < 0
	default:
		return order <= 0
	}
}

// compare reports false for values that have no common order.
func compare(a, b core.Value) (int, bool) {
	if x, ok := a.Number(); ok {
		y, ok := b.Number()
		return cmp.Compare(x, y), ok
	}
	if x, ok := a.Text(); ok {
		y, ok := b.Text()
		return cmp.Compare(x, y), ok
	}
	return 0, false
}
