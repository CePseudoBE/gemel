package gemel_test

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel"
	"github.com/CePseudoBE/gemel/core"
)

func TestServeLeadsToUploadedFiles(t *testing.T) {
	cfg := authConfig(t)
	cfg.Assets = &gemel.Assets{Folder: filepath.Join(t.TempDir(), "assets")}
	cfg.Model[0].Place = core.Place{Kind: core.PlaceModelNode, Node: core.ModelNode{Asset: "building-k.glb", Node: "Floor_1"}}
	if err := gemel.Upload(t.Context(), *cfg.Assets, "building-k.glb", strings.NewReader("glTF")); err != nil {
		t.Fatal(err)
	}
	addr, cancel, done := serveInBackground(t, newGemel(t, cfg))
	for _, tt := range []struct {
		path, token string
		want        int
	}{
		{"/api/places/" + floor1URN + "/file", viewerKey, http.StatusOK},
		{"/api/places/" + floor1URN + "/file", "", http.StatusUnauthorized},
		{"/files/building-k.glb", viewerKey, http.StatusForbidden},
	} {
		code, body := getStatus(t, "http://"+addr+tt.path, tt.token)
		if code != tt.want || (body == "glTF") != (tt.want == http.StatusOK) {
			t.Errorf("GET %s = %d %q, want %d", tt.path, code, body, tt.want)
		}
	}
	cancel()
	requireServeReturnsNil(t, done)
}

func TestNewRejectsInvalidAssets(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "assets")
	for name, mutate := range map[string]func(*gemel.Config){
		"neither":     func(c *gemel.Config) { c.Assets = &gemel.Assets{} },
		"both":        func(c *gemel.Config) { c.Assets = &gemel.Assets{Folder: folder, S3: &gemel.S3{}} },
		"S3 settings": func(c *gemel.Config) { c.Assets = &gemel.Assets{S3: &gemel.S3{Bucket: "gemel"}} },
		"model file": func(c *gemel.Config) {
			c.Assets = &gemel.Assets{Folder: folder}
			c.Model[0].Place = core.Place{Kind: core.PlaceModelNode, Node: core.ModelNode{Asset: "my plan.glb", Node: "A"}}
		},
	} {
		cfg := authConfig(t)
		mutate(&cfg)
		if _, err := gemel.New(t.Context(), cfg); !errors.Is(err, gemel.ErrInvalidConfig) {
			t.Errorf("%s: New() error = %v, want ErrInvalidConfig", name, err)
		}
		if _, err := os.Stat(cfg.SQLitePath); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: the model was stored before the config was checked: %v", name, err)
		}
	}
}

func TestAdminManagesFilesOverHTTP(t *testing.T) {
	cfg := authConfig(t)
	cfg.Assets = &gemel.Assets{Folder: filepath.Join(t.TempDir(), "assets")}
	cfg.Model[0].Place = core.Place{Kind: core.PlaceModelNode, Node: core.ModelNode{Asset: "building-k.glb", Node: "Floor_1"}}
	addr, cancel, done := serveInBackground(t, newGemel(t, cfg))
	send := func(method, path, token, body string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, "http://"+addr+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		answer, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(answer)
	}
	const file, floorFile = "/api/files/building-k.glb", "/api/places/" + floor1URN + "/file"
	for _, step := range []struct {
		method, path, token string
		want                int
		contains            string
	}{
		{http.MethodPut, file, viewerKey, http.StatusForbidden, ""},
		{http.MethodGet, floorFile, viewerKey, http.StatusNotFound, ""},
		{http.MethodPut, file, adminKey, http.StatusNoContent, ""},
		{http.MethodGet, floorFile, viewerKey, http.StatusOK, "glTF"},
		{http.MethodGet, "/api/files", adminKey, http.StatusOK, `"building-k.glb"`},
		{http.MethodGet, "/api/places", viewerKey, http.StatusOK, `"Floor_1"`},
		{http.MethodGet, "/api/access", adminKey, http.StatusOK, `"manageFiles":true`},
		{http.MethodDelete, file, adminKey, http.StatusNoContent, ""},
		{http.MethodGet, floorFile, viewerKey, http.StatusNotFound, ""},
	} {
		if code, body := send(step.method, step.path, step.token, "glTF"); code != step.want || !strings.Contains(body, step.contains) {
			t.Errorf("%s %s = %d %q, want %d with %q", step.method, step.path, code, body, step.want, step.contains)
		}
	}
	cancel()
	requireServeReturnsNil(t, done)
}
