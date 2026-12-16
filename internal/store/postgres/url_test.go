package postgres_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/CePseudoBE/gemel/internal/store/postgres"
)

func TestValidateURL(t *testing.T) {
	for _, url := range []string{
		"postgres://gemel:s3cret@localhost:5433/gemel",
		"postgresql://gemel:pa%40s3cret@db/gemel?sslmode=verify-full",
		"postgres:///gemel?host=/run/postgresql",
	} {
		if err := postgres.ValidateURL(url); err != nil {
			t.Errorf("ValidateURL(%q) error = %v", url, err)
		}
	}
	for _, url := range []string{
		"postgres://gemel:s3cret@localhost:port/gemel",
		"postgres://gemel:s3cret%zz@localhost/gemel",
		"postgres://gemel:s3cret@localhost/gemel?sslmode=maybe",
		"password=s3cret nonsense",
		"host=db password=s3cret",
		`"postgres://gemel:s3cret@db/gemel?sslmode=disable"`,
		"Postgres://gemel:s3cret@db/gemel?sslmode=disable",
		"postgresql+asyncpg://gemel:s3cret@db/gemel?sslmode=disable",
		"postgres://gemel:pa@s3cret@db/gemel",
		"postgres://gemel:12/s3cret@db/gemel",
		"postgres://gemel:pa@s3cret@db,other/gemel",
		" ",
		"",
	} {
		err := postgres.ValidateURL(url)
		if !errors.Is(err, postgres.ErrInvalidURL) || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("ValidateURL() error = %v, want ErrInvalidURL without the password", err)
		}
	}
}
