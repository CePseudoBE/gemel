package postgres_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/CePseudoBE/gemel/internal/store/postgres"
)

func TestValidateURL(t *testing.T) {
	if err := postgres.ValidateURL("postgres://gemel:s3cret@localhost:5433/gemel"); err != nil {
		t.Errorf("ValidateURL() error = %v", err)
	}
	for _, url := range []string{
		"postgres://gemel:s3cret@localhost:port/gemel",
		"postgres://gemel:s3cret%zz@localhost/gemel",
		"postgres://gemel:s3cret@localhost/gemel?sslmode=maybe",
		"password=s3cret nonsense",
	} {
		err := postgres.ValidateURL(url)
		if !errors.Is(err, postgres.ErrInvalidURL) || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("ValidateURL() error = %v, want ErrInvalidURL without the password", err)
		}
	}
}
