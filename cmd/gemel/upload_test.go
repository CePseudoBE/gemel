package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel"
)

func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestUpload(t *testing.T) {
	configPath := writeFile(t, "gemel.yaml", validYAML+"assets: {folder: models}\n")
	plan := writeFile(t, "plan.glb", "glTF")
	var stdout strings.Builder
	if err := upload(t.Context(), []string{"-config", configPath, "building-k.glb", plan}, &stdout, noEnv); err != nil {
		t.Fatal(err)
	}
	if stdout.String() != "uploaded building-k.glb\n" {
		t.Errorf("output = %q", stdout.String())
	}
	if files, err := os.ReadDir(filepath.Join(filepath.Dir(configPath), "models")); err != nil || len(files) != 1 {
		t.Errorf("files beside the config = %v, %v, want one", files, err)
	}

	noAssets := writeFile(t, "gemel.yaml", validYAML)
	for name, args := range map[string][]string{
		"no file":         {"-config", configPath, "building-k.glb"},
		"missing file":    {"-config", configPath, "building-k.glb", plan + ".missing"},
		"bad name":        {"-config", configPath, "../building-k.glb", plan},
		"no assets":       {"-config", noAssets, "building-k.glb", plan},
		"missing config":  {"-config", configPath + ".missing", "building-k.glb", plan},
		"unknown setting": {"-confg", configPath, "building-k.glb", plan},
	} {
		if err := upload(t.Context(), args, io.Discard, noEnv); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestLoadConfigExpandsS3Keys(t *testing.T) {
	path := writeFile(t, "gemel.yaml", validYAML+"assets:\n  s3: {endpoint: http://localhost:9100, region: us-east-1, bucket: gemel, accessKey: \"${KEY}\", secretKey: \"${SECRET}\"}\n")
	cfg, err := loadConfig(path, time.Now(), func(name string) (string, bool) { return "value of " + name, true })
	if err != nil {
		t.Fatal(err)
	}
	want := gemel.S3{Endpoint: "http://localhost:9100", Region: "us-east-1", Bucket: "gemel", AccessKey: "value of KEY", SecretKey: "value of SECRET"}
	if *cfg.Gemel.Assets.S3 != want {
		t.Errorf("S3 = %+v, want %+v", *cfg.Gemel.Assets.S3, want)
	}
	if _, err := loadConfig(path, time.Now(), noEnv); !errors.Is(err, gemel.ErrInvalidConfig) {
		t.Errorf("without the variables: %v, want ErrInvalidConfig", err)
	}
}
