package ingest

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"net/http"
	"strings"
	"unicode"
)

// minTokenLen keeps bearer tokens long enough that guessing a random one is not practical.
const minTokenLen = 16

// ValidateToken reports a bearer token that is too short or holds spaces or control characters.
func ValidateToken(token string) error {
	if len(token) < minTokenLen || strings.ContainsFunc(token, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return fmt.Errorf("%w: token must be at least %d characters without spaces", ErrInvalidConfig, minTokenLen)
	}
	return nil
}

// bearerMatches compares hashes so that the time taken does not depend on the token length.
func bearerMatches(header string, want [sha256.Size]byte) bool {
	scheme, token, found := strings.Cut(header, " ")
	got := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(got[:], want[:]) == 1 && found && strings.EqualFold(scheme, "Bearer")
}

func refuse(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

// RequireBearer serves next only to requests that carry token as a bearer token; others get the push 401.
func RequireBearer(token string, next http.Handler) (http.Handler, error) {
	if err := ValidateToken(token); err != nil {
		return nil, err
	}
	want := sha256.Sum256([]byte(token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !bearerMatches(r.Header.Get("Authorization"), want) {
			refuse(w)
			return
		}
		next.ServeHTTP(w, r)
	}), nil
}
