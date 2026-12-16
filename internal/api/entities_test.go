package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/api"
)

// queryTwin has a building anchored at 50 N 4 E, two floors, a local room on each and a GPS sensor far away.
func queryTwin(t *testing.T) *fakeStore {
	t.Helper()
	at := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	number := func(n float64) core.Property { return core.Property{Value: core.NumberValue(n), ObservedAt: at} }
	partOf := func(id string) map[string]core.EntityID {
		return map[string]core.EntityID{core.IsPartOf: mustParseID(t, id)}
	}
	const building, floor1, floor2 = "urn:ngsi-ld:Building:K", "urn:ngsi-ld:Floor:1", "urn:ngsi-ld:Floor:2"
	f := &fakeStore{entities: make(map[core.EntityID]core.Entity)}
	for _, e := range []core.Entity{
		{ID: mustParseID(t, building), Anchor: core.Anchor{Origin: core.GPS{Lat: 50, Lon: 4}, FloorHeight: 3}},
		{ID: mustParseID(t, floor1), Relationships: partOf(building)},
		{ID: mustParseID(t, floor2), Relationships: partOf(building)},
		{
			ID: mustParseID(t, "urn:ngsi-ld:Room:1"), Relationships: partOf(floor1),
			Place:      core.Place{Kind: core.PlaceLocal, Local: core.Local{X: 1, Y: 1}},
			Properties: map[string]core.Property{"co2": number(400), "name": {Value: core.TextValue(`Lab "A"; left`), ObservedAt: at}},
		},
		{
			ID: mustParseID(t, "urn:ngsi-ld:Room:2"), Relationships: partOf(floor2),
			Place:      core.Place{Kind: core.PlaceLocal, Local: core.Local{X: 5, Y: 5}},
			Properties: map[string]core.Property{"co2": number(1200), "open": {Value: core.BoolValue(true), ObservedAt: at}},
		},
		{
			ID:         mustParseID(t, "urn:ngsi-ld:Sensor:far"),
			Place:      core.Place{Kind: core.PlaceGPS, GPS: core.GPS{Lat: -10, Lon: 20}},
			Properties: map[string]core.Property{"co2": {Value: core.TextValue("broken"), ObservedAt: at}},
		},
	} {
		f.entities[e.ID] = e
	}
	return f
}

func query(t *testing.T, entities *fakeStore, grants []core.Grant, parameters string) (*httptest.ResponseRecorder, []string) {
	t.Helper()
	cfg := api.Config{Entities: entities, History: &fakeHistory{}, Logger: slog.New(slog.DiscardHandler)}
	if grants != nil {
		cfg.GrantsOf = func(*http.Request) ([]core.Grant, bool) { return grants, true }
	}
	recorder := httptest.NewRecorder()
	target := "/ngsi-ld/v1/entities?" + parameters
	api.New(cfg).ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, http.NoBody))
	var found []struct {
		ID string `json:"id"`
	}
	if recorder.Code == http.StatusOK {
		if err := json.Unmarshal(recorder.Body.Bytes(), &found); err != nil {
			t.Fatalf("body %s: %v", recorder.Body, err)
		}
	}
	ids := make([]string, 0, len(found))
	for _, e := range found {
		ids = append(ids, strings.TrimPrefix(e.ID, "urn:ngsi-ld:"))
	}
	return recorder, ids
}

func TestQueryEntities(t *testing.T) {
	const aroundBuilding = "georel=within&geometry=Polygon&coordinates=[[[3.9,49.9],[4.1,49.9],[4.1,50.1],[3.9,50.1],[3.9,49.9]]]"
	all := []string{"Building:K", "Floor:1", "Floor:2", "Room:1", "Room:2", "Sensor:far"}
	q := func(expression string) string { return "q=" + url.QueryEscape(expression) }
	tests := []struct {
		name       string
		parameters string
		want       []string
	}{
		{"everything", "", all},
		{"one type", "type=Room", []string{"Room:1", "Room:2"}},
		{"two types", "type=Room,Floor", []string{"Floor:1", "Floor:2", "Room:1", "Room:2"}},
		{"unknown type", "type=Roof", nil},
		{"attribute exists", q("open"), []string{"Room:2"}},
		{"greater", q("co2>400"), []string{"Room:2"}},
		{"at least", q("co2>=400"), []string{"Room:1", "Room:2"}},
		{"less", q("co2<1200"), []string{"Room:1"}},
		{"at most", q("co2<=400"), []string{"Room:1"}},
		{"different, only where it exists", q("co2!=400"), []string{"Room:2", "Sensor:far"}},
		{"text with a quote and a semicolon", q(`name=="Lab \"A\"; left";co2==400`), []string{"Room:1"}},
		{"text with a JSON escape", q(`name!="a\/b"`), []string{"Room:1"}},
		{"boolean", q("open==true"), []string{"Room:2"}},
		{"children", q("isPartOf==urn:ngsi-ld:Floor:1"), []string{"Room:1"}},
		{"children, quoted", q(`isPartOf=="urn:ngsi-ld:Building:K"`), []string{"Floor:1", "Floor:2"}},
		{"both terms", q("co2>0;open"), []string{"Room:2"}},
		{"area with local places", aroundBuilding, []string{"Room:1", "Room:2"}},
		{"area drawn the other way", "georel=within&geometry=Polygon&coordinates=[[[21,-9],[21,-11],[19,-11],[19,-9],[21,-9]]]", []string{"Sensor:far"}},
		{"first page", "limit=2", all[:2]},
		{"last page", "limit=4&offset=4", all[4:]},
		{"past the end", "offset=100", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder, got := query(t, queryTwin(t), nil, tt.parameters)
			if recorder.Code != http.StatusOK || !slices.Equal(got, tt.want) && len(got)+len(tt.want) > 0 {
				t.Errorf("status %d, entities %v, want %v; body %s", recorder.Code, got, tt.want, recorder.Body)
			}
		})
	}
}

func TestQueryEntitiesPagesByDefault(t *testing.T) {
	entities := &fakeStore{entities: make(map[core.EntityID]core.Entity)}
	for i := range 21 {
		id := mustParseID(t, "urn:ngsi-ld:Room:"+strconv.Itoa(i))
		entities.entities[id] = core.Entity{ID: id}
	}
	recorder, got := query(t, entities, nil, "count=true")
	if count := recorder.Header().Get("NGSILD-Results-Count"); len(got) != 20 || count != "21" {
		t.Errorf("%d entities of %s, want 20 of 21", len(got), count)
	}
}

// blockingLister holds every List call until its context ends or release is closed.
type blockingLister struct {
	fakeStore
	entered, release chan struct{}
}

func (b *blockingLister) List(ctx context.Context) ([]core.Entity, error) {
	b.entered <- struct{}{}
	<-b.release
	return nil, nil
}

// slowWriter holds the answer back until release is closed.
type slowWriter struct {
	*httptest.ResponseRecorder
	entered, release chan struct{}
}

func (s slowWriter) Write(p []byte) (int, error) {
	close(s.entered)
	<-s.release
	return s.ResponseRecorder.Write(p)
}

func TestQueryEntitiesRunsOneAtATime(t *testing.T) {
	entities := &blockingLister{entered: make(chan struct{}, 3), release: make(chan struct{})}
	handler := api.New(api.Config{Entities: entities, History: &fakeHistory{}, Logger: slog.New(slog.DiscardHandler)})
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/ngsi-ld/v1/entities", http.NoBody)
	first := slowWriter{httptest.NewRecorder(), make(chan struct{}), make(chan struct{})}
	done := make(chan struct{})
	go func() {
		handler.ServeHTTP(first, request)
		close(done)
	}()
	<-entities.entered
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	busy := httptest.NewRecorder()
	handler.ServeHTTP(busy, request.WithContext(ctx))
	if busy.Code != http.StatusServiceUnavailable || busy.Header().Get("Retry-After") == "" {
		t.Errorf("second query = %d, want 503 with Retry-After", busy.Code)
	}
	close(entities.release)
	<-first.entered
	third := httptest.NewRecorder()
	handler.ServeHTTP(third, request)
	if third.Code != http.StatusOK {
		t.Errorf("query while the first answer is being read = %d, want 200", third.Code)
	}
	close(first.release)
	<-done
}

func TestQueryEntitiesKeepsToTheGrants(t *testing.T) {
	onFloor1 := []core.Grant{{Role: core.RoleViewer, Under: mustParseID(t, "urn:ngsi-ld:Floor:1")}}
	recorder, got := query(t, queryTwin(t), onFloor1, "count=true")
	if want := []string{"Floor:1", "Room:1"}; !slices.Equal(got, want) {
		t.Errorf("entities = %v, want %v", got, want)
	}
	if count := recorder.Header().Get("NGSILD-Results-Count"); count != "2" {
		t.Errorf("count = %q, want only what may be read", count)
	}
	recorder, got = query(t, queryTwin(t), []core.Grant{{Role: core.RoleViewer}}, "count=true&limit=0")
	if count := recorder.Header().Get("NGSILD-Results-Count"); count != "6" || len(got) != 0 {
		t.Errorf("count = %q with %v, want 6 without entities", count, got)
	}
}

func TestAreaQueriesDoNotUseHiddenAnchors(t *testing.T) {
	onRoom1 := []core.Grant{{Role: core.RoleViewer, Under: mustParseID(t, "urn:ngsi-ld:Room:1")}}
	const wholeWorld = "georel=within&geometry=Polygon&coordinates=[[[-180,-90],[180,-90],[180,90],[-180,90],[-180,-90]]]"
	if _, got := query(t, queryTwin(t), onRoom1, wholeWorld); len(got) != 0 {
		t.Errorf("entities = %v, want none: the anchor of the building is hidden", got)
	}
	onBuilding := []core.Grant{{Role: core.RoleViewer, Under: mustParseID(t, "urn:ngsi-ld:Building:K")}}
	if _, got := query(t, queryTwin(t), onBuilding, wholeWorld); !slices.Equal(got, []string{"Room:1", "Room:2"}) {
		t.Errorf("entities = %v, want the rooms placed from the readable building", got)
	}
}

func TestQueryEntitiesRefuses(t *testing.T) {
	q := func(expression string) string { return "q=" + url.QueryEscape(expression) }
	tests := []struct {
		name       string
		parameters string
		want       int
	}{
		{"unsupported parameter", "attrs=co2", http.StatusNotImplemented},
		{"or", q("co2>1|open"), http.StatusNotImplemented},
		{"group", q("(co2>1)"), http.StatusNotImplemented},
		{"range", q("co2==1..5"), http.StatusNotImplemented},
		{"pattern", q("name~=Lab"), http.StatusNotImplemented},
		{"near", "georel=near&geometry=Point&coordinates=[4,50]", http.StatusNotImplemented},
		{"area without georel", "geometry=Polygon&coordinates=[]", http.StatusBadRequest},
		{"altitude", "georel=within&geometry=Polygon&coordinates=[[[0,0,1],[1,0,1],[1,1,1],[0,1,1],[0,0,1]]]", http.StatusNotImplemented},
		{"raw semicolon", "q=co2%3E400;open", http.StatusBadRequest},
		{"bad escape", "q=co2%3E1000%zz", http.StatusBadRequest},
		{"raw semicolon in type", "type=Room;Floor", http.StatusBadRequest},
		{"type with or", "type=Room%7CFloor", http.StatusNotImplemented},
		{"type group", "type=(Room)", http.StatusNotImplemented},
		{"time", q("seen>2026-01-01T00:00:00Z"), http.StatusNotImplemented},
		{"date", q("seen>2026-01-01"), http.StatusNotImplemented},
		{"URI", q("near==https://example.org/a"), http.StatusNotImplemented},
		{"attribute path", q(`co2.unitCode=="ppm"`), http.StatusNotImplemented},
		{"triangle", "georel=within&geometry=Polygon&coordinates=[[[0,0],[1,0],[0,1],[0,0]]]", http.StatusNotImplemented},
		{"slanted", "georel=within&geometry=Polygon&coordinates=[[[0,0],[1,0],[2,1],[0,1],[0,0]]]", http.StatusNotImplemented},
		{"not closed", "georel=within&geometry=Polygon&coordinates=[[[0,0],[1,0],[1,1],[0,1],[0,2]]]", http.StatusNotImplemented},
		{"out of the world", "georel=within&geometry=Polygon&coordinates=[[[0,0],[181,0],[181,1],[0,1],[0,0]]]", http.StatusBadRequest},
		{"coordinates not JSON", "georel=within&geometry=Polygon&coordinates=here", http.StatusBadRequest},
		{"point without a latitude", "georel=within&geometry=Polygon&coordinates=[[[0],[1,0],[1,1],[0,1],[0]]]", http.StatusBadRequest},
		{"empty type", "type=", http.StatusBadRequest},
		{"empty q", "q=", http.StatusBadRequest},
		{"trailing semicolon", q("co2>1;"), http.StatusBadRequest},
		{"no value", q("co2>"), http.StatusBadRequest},
		{"bare word", q("name==Lab"), http.StatusBadRequest},
		{"not a number", q("co2>NaN"), http.StatusBadRequest},
		{"open text", q(`name=="Lab`), http.StatusBadRequest},
		{"order of booleans", q("open>true"), http.StatusBadRequest},
		{"too many terms", q(strings.Repeat("co2>1;", 16) + "co2>1"), http.StatusBadRequest},
		{"parameter twice", "type=Room&type=Floor", http.StatusBadRequest},
		{"limit too high", "limit=1001", http.StatusBadRequest},
		{"negative limit", "limit=-1", http.StatusBadRequest},
		{"limit zero without count", "limit=0", http.StatusBadRequest},
		{"negative offset", "offset=-1", http.StatusBadRequest},
		{"count not a boolean", "count=yes", http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if recorder, _ := query(t, queryTwin(t), nil, tt.parameters); recorder.Code != tt.want {
				t.Errorf("status = %d, want %d; body %s", recorder.Code, tt.want, recorder.Body)
			}
		})
	}
	if recorder, _ := query(t, &fakeStore{err: errors.New("disk on fire")}, nil, ""); recorder.Code != http.StatusInternalServerError || strings.Contains(recorder.Body.String(), "disk") {
		t.Errorf("broken store = %d %s, want 500 without details", recorder.Code, recorder.Body)
	}
}

func TestOutsideTheSubsetNeedsALogin(t *testing.T) {
	handler := api.New(api.Config{
		Entities: &fakeStore{}, History: &fakeHistory{}, Logger: slog.New(slog.DiscardHandler),
		GrantsOf: func(*http.Request) ([]core.Grant, bool) { return nil, false },
	})
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/ngsi-ld/v1/types", http.NoBody))
	if recorder.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", recorder.Code)
	}
}

func TestOutsideTheSubsetIsNotImplemented(t *testing.T) {
	handler := api.New(api.Config{Entities: &fakeStore{}, History: &fakeHistory{}, Logger: slog.New(slog.DiscardHandler)})
	for _, route := range []string{"POST /ngsi-ld/v1/entities", "PATCH /ngsi-ld/v1/entities/urn:ngsi-ld:Room:1/attrs", "GET /ngsi-ld/v1/types"} {
		method, path, _ := strings.Cut(route, " ")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), method, path, http.NoBody))
		if recorder.Code != http.StatusNotImplemented || !strings.Contains(recorder.Body.String(), "OperationNotSupported") {
			t.Errorf("%s = %d %s, want 501", route, recorder.Code, recorder.Body)
		}
	}
}
