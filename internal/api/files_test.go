package api_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/api"
	"github.com/CePseudoBE/gemel/objectstore"
)

// shelf keeps files in memory and hands out links to base.
type shelf struct {
	content map[string]string
	base    string
	err     error
}

func (s *shelf) Put(_ context.Context, key string, r io.Reader) error {
	body, err := io.ReadAll(r)
	if err = errors.Join(err, s.err); err == nil {
		s.content[key] = string(body)
	}
	return err
}

func (s *shelf) SignedURL(_ context.Context, key string, _ time.Duration) (string, error) {
	return s.base + "/" + key + "?signature=s3cret", s.err
}

func (s *shelf) List(context.Context) ([]objectstore.Object, error) {
	var objects []objectstore.Object
	for key, content := range s.content {
		objects = append(objects, objectstore.Object{Key: key, Size: int64(len(content)), ModifiedAt: time.Unix(0, 0).UTC()})
	}
	return objects, s.err
}

func (s *shelf) Delete(_ context.Context, key string) error {
	if err := objectstore.ValidateKey(key); err != nil {
		return err
	}
	delete(s.content, key)
	return s.err
}

func grantsOf(grants ...core.Grant) api.GrantsFunc {
	return func(*http.Request) ([]core.Grant, bool) { return grants, true }
}

func TestManageFiles(t *testing.T) {
	admin := grantsOf(core.Grant{Role: core.RoleAdmin})
	tests := []struct {
		name         string
		grantsOf     api.GrantsFunc
		method, path string
		body         string
		broken       bool
		want         int
		wantFiles    string
	}{
		{"list", admin, http.MethodGet, "/api/files", "", false, http.StatusOK, "old"},
		{"upload", admin, http.MethodPut, "/api/files/k/new.glb", "glTF", false, http.StatusNoContent, "oldglTF"},
		{"replace", admin, http.MethodPut, "/api/files/a.glb", "new", false, http.StatusNoContent, "new"},
		{"upload nothing", admin, http.MethodPut, "/api/files/a.glb", "", false, http.StatusBadRequest, "old"},
		{"upload under a bad name", admin, http.MethodPut, "/api/files/a%20b", "x", false, http.StatusBadRequest, "old"},
		{"upload above the folder", admin, http.MethodPut, "/api/files/..%2Fa.glb", "x", false, http.StatusBadRequest, "old"},
		{"delete", admin, http.MethodDelete, "/api/files/a.glb", "", false, http.StatusNoContent, ""},
		{"delete under a bad name", admin, http.MethodDelete, "/api/files/a%20b", "", false, http.StatusBadRequest, "old"},
		{"broken list", admin, http.MethodGet, "/api/files", "", true, http.StatusInternalServerError, "old"},
		{"broken upload", admin, http.MethodPut, "/api/files/a.glb", "x", true, http.StatusInternalServerError, "old"},
	}
	viewer := grantsOf(core.Grant{Role: core.RoleViewer})
	floorAdmin := grantsOf(core.Grant{Role: core.RoleAdmin, Under: mustParseID(t, "urn:ngsi-ld:Floor:1")})
	nobody := func(*http.Request) ([]core.Grant, bool) { return nil, false }
	for _, sender := range []struct {
		name     string
		grantsOf api.GrantsFunc
		want     int
	}{
		{"open API", nil, http.StatusForbidden},
		{"viewer", viewer, http.StatusForbidden},
		{"admin of one floor", floorAdmin, http.StatusForbidden},
		{"nobody", nobody, http.StatusUnauthorized},
	} {
		for method, path := range map[string]string{http.MethodGet: "/api/files", http.MethodPut: "/api/files/a.glb", http.MethodDelete: "/api/files/a.glb"} {
			test := tests[0]
			test.name, test.grantsOf, test.method, test.path, test.body, test.want = sender.name+" "+method, sender.grantsOf, method, path, "x", sender.want
			tests = append(tests, test)
		}
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := &shelf{content: map[string]string{"a.glb": "old"}}
			if tt.broken {
				files.err = errors.New("disk on fire")
			}
			handler := api.New(api.Config{Entities: &fakeStore{}, Files: files, GrantsOf: tt.grantsOf, Logger: slog.New(slog.DiscardHandler)})
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), tt.method, tt.path, strings.NewReader(tt.body)))
			if recorder.Code != tt.want {
				t.Errorf("answer = %d %s, want %d", recorder.Code, recorder.Body, tt.want)
			}
			if got := files.content["a.glb"] + files.content["k/new.glb"]; got != tt.wantFiles {
				t.Errorf("files hold %q, want %q", got, tt.wantFiles)
			}
			if listed := `[{"name":"a.glb","size":3,"modifiedAt":"1970-01-01T00:00:00Z"}]`; tt.name == "list" && recorder.Body.String() != listed {
				t.Errorf("list = %s, want %s", recorder.Body, listed)
			}
		})
	}
}

// blockedReader holds an upload open until it is closed.
type blockedReader struct{ started, release chan struct{} }

func (b blockedReader) Read([]byte) (int, error) {
	b.started <- struct{}{}
	<-b.release
	return 0, io.EOF
}

func TestUploadsAreBounded(t *testing.T) {
	handler := api.New(api.Config{
		Entities: &fakeStore{}, Files: &shelf{content: map[string]string{}}, GrantsOf: grantsOf(core.Grant{Role: core.RoleAdmin}), Logger: slog.New(slog.DiscardHandler),
	})
	upload := func(body io.Reader) int {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/api/files/a.glb", body))
		return recorder.Code
	}
	blocked := blockedReader{started: make(chan struct{}), release: make(chan struct{})}
	done := make(chan int)
	for range 2 {
		go func() { done <- upload(blocked) }()
		<-blocked.started
	}
	if got := upload(strings.NewReader("x")); got != http.StatusServiceUnavailable {
		t.Errorf("third upload = %d, want 503", got)
	}
	close(blocked.release)
	for range 2 {
		<-done
	}
	if got := upload(strings.NewReader("x")); got != http.StatusNoContent {
		t.Errorf("upload after the others = %d, want 204", got)
	}
}

func TestUploadRefusesBadSizes(t *testing.T) {
	files := &shelf{content: map[string]string{"a.glb": "old"}}
	handler := api.New(api.Config{
		Entities: &fakeStore{}, Files: files, GrantsOf: grantsOf(core.Grant{Role: core.RoleAdmin}), Logger: slog.New(slog.DiscardHandler),
	})
	for _, tt := range []struct {
		name   string
		length int64
		want   int
	}{
		{"declared too large", 1<<30 + 1, http.StatusRequestEntityTooLarge},
		{"empty without a length", -1, http.StatusBadRequest},
	} {
		request := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/api/files/a.glb", http.NoBody)
		request.ContentLength = tt.length
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != tt.want || files.content["a.glb"] != "old" {
			t.Errorf("%s: answer = %d, file = %q, want %d and the old file", tt.name, recorder.Code, files.content["a.glb"], tt.want)
		}
	}
}

func TestRelaysAreBounded(t *testing.T) {
	const room = "urn:ngsi-ld:Room:1"
	id := mustParseID(t, room)
	entities := &fakeStore{entities: map[core.EntityID]core.Entity{
		id: {ID: id, Place: core.Place{Kind: core.PlaceModelNode, Node: core.ModelNode{Asset: "k.glb", Node: "R1"}}},
	}}
	const relays = 32
	started, release := make(chan struct{}, relays+1), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		started <- struct{}{}
		<-release
		_, _ = w.Write([]byte("glTF"))
	}))
	defer server.Close()
	handler := api.New(api.Config{Entities: entities, Files: &shelf{base: server.URL}, Logger: slog.New(slog.DiscardHandler)})
	download := func() int {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/places/"+room+"/file", http.NoBody))
		return recorder.Code
	}
	done := make(chan int)
	for range relays {
		go func() { done <- download() }()
	}
	for range relays {
		<-started
	}
	got := make(chan int, 1)
	go func() { got <- download() }()
	select {
	case code := <-got:
		if code != http.StatusServiceUnavailable {
			t.Errorf("download above the limit = %d, want 503", code)
		}
	case <-started:
		t.Error("a download above the limit reached the file server")
	}
	close(release)
	for range relays {
		if code := <-done; code != http.StatusOK {
			t.Errorf("download = %d, want 200", code)
		}
	}
}

func TestAccessTellsWhatTheViewerMayOffer(t *testing.T) {
	admin := grantsOf(core.Grant{Role: core.RoleAdmin})
	for _, tt := range []struct {
		name     string
		grantsOf api.GrantsFunc
		files    api.Files
		want     string
	}{
		{"open API", nil, &shelf{}, `{"login":false,"manageFiles":false}`},
		{"viewer", grantsOf(core.Grant{Role: core.RoleViewer}), &shelf{}, `{"login":true,"manageFiles":false}`},
		{"admin", admin, &shelf{}, `{"login":true,"manageFiles":true}`},
		{"admin without assets", admin, nil, `{"login":true,"manageFiles":false}`},
	} {
		handler := api.New(api.Config{Entities: &fakeStore{}, Files: tt.files, GrantsOf: tt.grantsOf, Logger: slog.New(slog.DiscardHandler)})
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/access", http.NoBody))
		if recorder.Body.String() != tt.want {
			t.Errorf("%s: access = %s, want %s", tt.name, recorder.Body, tt.want)
		}
	}
}

func TestListPlacesHidesWhatTheSenderMayNotRead(t *testing.T) {
	floor, room, other := mustParseID(t, "urn:ngsi-ld:Floor:1"), mustParseID(t, "urn:ngsi-ld:Room:1"), mustParseID(t, "urn:ngsi-ld:Room:2")
	node := func(name string) core.Place {
		return core.Place{Kind: core.PlaceModelNode, Node: core.ModelNode{Asset: "k.glb", Node: name}}
	}
	entities := &fakeStore{entities: map[core.EntityID]core.Entity{
		floor: {ID: floor},
		room:  {ID: room, Place: node("R1"), Relationships: map[string]core.EntityID{core.IsPartOf: floor}},
		other: {ID: other, Place: node("R2")},
	}}
	const room1 = `"urn:ngsi-ld:Room:1":{"node":{"asset":"k.glb","node":"R1","hasFile":true}}`
	for _, tt := range []struct {
		name     string
		grantsOf api.GrantsFunc
		want     string
	}{
		{"open API", nil, "{" + room1 + `,"urn:ngsi-ld:Room:2":{"node":{"asset":"k.glb","node":"R2","hasFile":true}}}`},
		{"one floor", grantsOf(core.Grant{Role: core.RoleViewer, Under: floor}), "{" + room1 + "}"},
	} {
		handler := api.New(api.Config{Entities: entities, Files: &shelf{}, GrantsOf: tt.grantsOf, Logger: slog.New(slog.DiscardHandler)})
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/places", http.NoBody))
		if recorder.Code != http.StatusOK || recorder.Body.String() != tt.want {
			t.Errorf("%s: places = %d %s, want %s", tt.name, recorder.Code, recorder.Body, tt.want)
		}
	}
}

func TestFilesOfAnotherServerArePassedOn(t *testing.T) {
	const room = "urn:ngsi-ld:Room:1"
	id := mustParseID(t, room)
	entities := &fakeStore{entities: map[core.EntityID]core.Entity{
		id: {ID: id, Place: core.Place{Kind: core.PlaceModelNode, Node: core.ModelNode{Asset: "k.glb", Node: "R1"}}},
	}}
	for _, tt := range []struct {
		name   string
		answer http.HandlerFunc
		want   int
		body   string
	}{
		{"file", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Set-Cookie", "a=b")
			_, _ = w.Write([]byte("glTF"))
		}, http.StatusOK, "glTF"},
		{"missing", http.NotFound, http.StatusNotFound, "not uploaded"},
		{"refused", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "bucket secrets", http.StatusForbidden) }, http.StatusBadGateway, "cannot be read"},
		{"redirect", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/elsewhere", http.StatusFound) }, http.StatusBadGateway, "cannot be read"},
		{"unknown length", func(w http.ResponseWriter, _ *http.Request) { _ = http.NewResponseController(w).Flush() }, http.StatusBadGateway, "cannot be read"},
		{"server down", nil, http.StatusBadGateway, "cannot be read"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("signature") != "s3cret" || r.Header.Get("Cookie")+r.Header.Get("Authorization") != "" {
					t.Errorf("file server got %s with %v, want the link without the login of the reader", r.URL, r.Header)
				}
				tt.answer(w, r)
			}))
			defer server.Close()
			if tt.answer == nil {
				server.Close()
			}
			var logs bytes.Buffer
			handler := api.New(api.Config{Entities: entities, Files: &shelf{base: server.URL}, Logger: slog.New(slog.NewTextHandler(&logs, nil))})
			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/places/"+room+"/file", http.NoBody)
			request.Header.Set("Cookie", "session=1")
			request.Header.Set("Authorization", "Bearer key")
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)

			if recorder.Code != tt.want || !strings.Contains(recorder.Body.String(), tt.body) {
				t.Errorf("answer = %d %s, want %d with %q", recorder.Code, recorder.Body, tt.want, tt.body)
			}
			header := recorder.Header()
			if tt.want == http.StatusOK && (header.Get("Content-Type") != "application/octet-stream" || header.Get("X-Content-Type-Options") != "nosniff" || header.Get("Set-Cookie") != "") {
				t.Errorf("headers = %v, want an inert download", header)
			}
			if all := logs.String() + recorder.Body.String() + header.Get("Location"); strings.Contains(all, "s3cret") {
				t.Errorf("the signed link leaks: %s", all)
			}
		})
	}
}
