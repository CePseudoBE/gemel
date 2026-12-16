package gemel_test

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
