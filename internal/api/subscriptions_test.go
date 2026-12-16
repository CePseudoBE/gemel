package api_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/api"
	"github.com/CePseudoBE/gemel/store"
)

type fakeSubscriptions struct {
	stored []core.Subscription
}

func (f *fakeSubscriptions) Create(_ context.Context, s core.Subscription) error {
	if slices.ContainsFunc(f.stored, func(other core.Subscription) bool { return other.ID == s.ID }) {
		return store.ErrAlreadyExists
	}
	if len(f.stored) == 2 {
		return core.ErrTooManySubscriptions
	}
	f.stored = append(f.stored, s)
	return nil
}

func (f *fakeSubscriptions) Delete(_ context.Context, id core.EntityID) error {
	i := slices.IndexFunc(f.stored, func(s core.Subscription) bool { return s.ID == id })
	if i < 0 {
		return store.ErrNotFound
	}
	f.stored = slices.Delete(f.stored, i, i+1)
	return nil
}

func (f *fakeSubscriptions) List(context.Context) ([]core.Subscription, error) { return f.stored, nil }

const (
	subscriptionsPath = "/ngsi-ld/v1/subscriptions"
	subscriptionJSON  = `{"id":"urn:ngsi-ld:Subscription:1","type":"Subscription","entities":[{"type":"Room","id":"urn:ngsi-ld:Room:1"},{"type":"Floor"}],"watchedAttributes":["co2"],"notification":{"endpoint":{"uri":"https://example.test/hook"}}}`
)

func TestSubscriptionRoutes(t *testing.T) {
	admin := func(*http.Request) ([]core.Grant, bool) { return []core.Grant{{Role: core.RoleAdmin}}, true }
	handler := api.New(api.Config{Entities: &fakeStore{}, History: &fakeHistory{}, Subscriptions: &fakeSubscriptions{}, GrantsOf: admin, Logger: slog.New(slog.DiscardHandler)})
	replace := func(old, with string) string { return strings.Replace(subscriptionJSON, old, with, 1) }
	steps := []struct {
		name, route, body string
		want              int
		contains          string
	}{
		{"nothing yet", "GET " + subscriptionsPath, "", http.StatusOK, "[]"},
		{"create", "POST " + subscriptionsPath, subscriptionJSON, http.StatusCreated, subscriptionJSON},
		{"create again", "POST " + subscriptionsPath, subscriptionJSON, http.StatusConflict, "AlreadyExists"},
		{"create without an ID", "POST " + subscriptionsPath, replace(`"id":"urn:ngsi-ld:Subscription:1",`, ""), http.StatusCreated, `"id":"urn:ngsi-ld:Subscription:`},
		{"one too many", "POST " + subscriptionsPath, replace("Subscription:1", "Subscription:3"), http.StatusForbidden, "TooMany"},
		{"read", "GET " + subscriptionsPath + "/urn:ngsi-ld:Subscription:1", "", http.StatusOK, subscriptionJSON},
		{"read missing", "GET " + subscriptionsPath + "/urn:ngsi-ld:Subscription:9", "", http.StatusNotFound, ""},
		{"list", "GET " + subscriptionsPath, "", http.StatusOK, "[" + subscriptionJSON},
		{"delete", "DELETE " + subscriptionsPath + "/urn:ngsi-ld:Subscription:1", "", http.StatusNoContent, ""},
		{"delete again", "DELETE " + subscriptionsPath + "/urn:ngsi-ld:Subscription:1", "", http.StatusNotFound, ""},
		{"delete nonsense", "DELETE " + subscriptionsPath + "/1", "", http.StatusNotFound, ""},
		{"update", "PATCH " + subscriptionsPath + "/urn:ngsi-ld:Subscription:1", "{}", http.StatusNotImplemented, ""},
		{"unsupported member", "POST " + subscriptionsPath, replace(`"type":"Subscription"`, `"type":"Subscription","throttling":5`), http.StatusNotImplemented, ""},
		{"other type", "POST " + subscriptionsPath, replace(`"type":"Subscription"`, `"type":"Alarm"`), http.StatusBadRequest, ""},
		{"bad endpoint", "POST " + subscriptionsPath, replace("https:", "file:"), http.StatusBadRequest, "endpoint"},
		{"not JSON", "POST " + subscriptionsPath, "co2", http.StatusBadRequest, ""},
		{"brace after the document", "POST " + subscriptionsPath, subscriptionJSON + "} x", http.StatusBadRequest, ""},
		{"two documents", "POST " + subscriptionsPath, subscriptionJSON + "{}", http.StatusBadRequest, ""},
		{"too large", "POST " + subscriptionsPath, strings.Repeat(" ", 65<<10) + subscriptionJSON, http.StatusBadRequest, "larger"},
	}
	for _, step := range steps {
		method, path, _ := strings.Cut(step.route, " ")
		request := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(step.body))
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != step.want || !strings.Contains(recorder.Body.String(), step.contains) {
			t.Errorf("%s = %d %s, want %d with %s", step.name, recorder.Code, recorder.Body, step.want, step.contains)
		}
	}
}

func TestSubscriptionLocationLeadsToIt(t *testing.T) {
	admin := func(*http.Request) ([]core.Grant, bool) { return []core.Grant{{Role: core.RoleAdmin}}, true }
	handler := api.New(api.Config{Entities: &fakeStore{}, History: &fakeHistory{}, Subscriptions: &fakeSubscriptions{}, GrantsOf: admin, Logger: slog.New(slog.DiscardHandler)})
	body := strings.Replace(subscriptionJSON, "Subscription:1", "Subscription:a/b", 1)
	create := httptest.NewRequestWithContext(t.Context(), http.MethodPost, subscriptionsPath, strings.NewReader(body))
	create.Header.Set("Content-Type", "application/json")
	created, read := httptest.NewRecorder(), httptest.NewRecorder()
	handler.ServeHTTP(created, create)
	handler.ServeHTTP(read, httptest.NewRequestWithContext(t.Context(), http.MethodGet, created.Header().Get("Location"), http.NoBody))
	if read.Code != http.StatusOK || read.Body.String() != body {
		t.Errorf("GET %s = %d %s", created.Header().Get("Location"), read.Code, read.Body)
	}
}

func TestSubscriptionsAreForAdminsOfTheWholeTwin(t *testing.T) {
	grants := func(g ...core.Grant) api.GrantsFunc {
		return func(*http.Request) ([]core.Grant, bool) { return g, true }
	}
	tests := []struct {
		name        string
		grantsOf    api.GrantsFunc
		contentType string
		want        int
	}{
		{"open API", nil, "application/json", http.StatusForbidden},
		{"nobody", func(*http.Request) ([]core.Grant, bool) { return nil, false }, "application/json", http.StatusUnauthorized},
		{"viewer", grants(core.Grant{Role: core.RoleViewer}), "application/json", http.StatusForbidden},
		{"admin of one floor", grants(core.Grant{Role: core.RoleAdmin, Under: mustParseID(t, "urn:ngsi-ld:Floor:1")}), "application/json", http.StatusForbidden},
		{"admin, form of another site", grants(core.Grant{Role: core.RoleAdmin}), "text/plain", http.StatusUnsupportedMediaType},
		{"admin", grants(core.Grant{Role: core.RoleAdmin}), "application/json", http.StatusCreated},
	}
	for _, tt := range tests {
		subscriptions := &fakeSubscriptions{}
		handler := api.New(api.Config{Entities: &fakeStore{}, History: &fakeHistory{}, Subscriptions: subscriptions, GrantsOf: tt.grantsOf, Logger: slog.New(slog.DiscardHandler)})
		request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, subscriptionsPath, strings.NewReader(subscriptionJSON))
		request.Header.Set("Content-Type", tt.contentType)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != tt.want || (len(subscriptions.stored) == 1) != (tt.want == http.StatusCreated) {
			t.Errorf("%s = %d with %d stored, want %d", tt.name, recorder.Code, len(subscriptions.stored), tt.want)
		}
	}
}
