package s3_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/CePseudoBE/gemel/internal/objectstore/s3"
)

func TestNewRejectsInvalidConfig(t *testing.T) {
	valid := s3.Config{
		Endpoint: "https://s3.eu-west-3.amazonaws.com", Region: "eu-west-3", Bucket: "gemel", AccessKey: "access", SecretKey: "s3cret",
	}
	if _, err := s3.New(valid); err != nil {
		t.Fatalf("New() error = %v", err)
	}
	tests := []struct {
		name   string
		mutate func(*s3.Config)
	}{
		{"no endpoint", func(c *s3.Config) { c.Endpoint = "" }},
		{"endpoint without a scheme", func(c *s3.Config) { c.Endpoint = "s3.test:9000" }},
		{"endpoint with the bucket", func(c *s3.Config) { c.Endpoint = "https://s3.test/gemel" }},
		{"endpoint with keys", func(c *s3.Config) { c.Endpoint = "https://access:s3cret@s3.test" }},
		{"no region", func(c *s3.Config) { c.Region = "" }},
		{"no bucket", func(c *s3.Config) { c.Bucket = "" }},
		{"bucket with a folder", func(c *s3.Config) { c.Bucket = "gemel/models" }},
		{"bucket in upper case", func(c *s3.Config) { c.Bucket = "Gemel" }},
		{"no access key", func(c *s3.Config) { c.AccessKey = "" }},
		{"no secret key", func(c *s3.Config) { c.SecretKey = "" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := valid
			tt.mutate(&cfg)
			if _, err := s3.New(cfg); !errors.Is(err, s3.ErrInvalidConfig) || strings.Contains(err.Error(), "s3cret") {
				t.Errorf("New() error = %v, want ErrInvalidConfig without the secret", err)
			}
		})
	}
}
