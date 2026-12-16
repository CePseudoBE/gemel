package auth

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
)

const testPassword = "correct horse battery"

func newAuth(t *testing.T) *Auth {
	t.Helper()
	hash, err := HashPassword(testPassword)
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(Config{
		PublicURL: "https://twin.test",
		Users:     []User{{Name: "ada", PasswordHash: hash, Grants: []core.Grant{{Role: core.RoleViewer}}}},
		Now:       time.Now,
		Logger:    slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestUnknownNameCostsAsMuchAsAWrongPassword(t *testing.T) {
	a := newAuth(t)
	cost := func(name string) time.Duration {
		start := time.Now()
		if _, ok, err := a.checkPassword(t.Context(), name, "a wrong password"); ok || err != nil {
			t.Fatalf("checkPassword(%q) = %v, %v, want a refusal", name, ok, err)
		}
		return time.Since(start)
	}
	// Skipping the hash would make an unknown name thousands of times faster, so a wide margin is enough.
	if known, unknown := cost("ada"), cost("bob"); unknown < known/10 {
		t.Errorf("an unknown name took %s and a known one %s", unknown, known)
	}
}

func TestLoginWaitsForAPasswordCheckSlot(t *testing.T) {
	a := newAuth(t)
	for range maxPasswordChecks {
		select {
		case a.passwordChecks <- struct{}{}:
		default:
			t.Fatal("fewer slots than maxPasswordChecks")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, name := range []string{"ada", "bob"} {
		body := strings.NewReader("name=" + name + "&password=" + testPassword)
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/login", body)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		recorder := httptest.NewRecorder()
		a.login(recorder, req)
		if recorder.Code != http.StatusServiceUnavailable || recorder.Header().Get("Set-Cookie") != "" {
			t.Errorf("login of %q without a free slot = %d, want 503 without a cookie", name, recorder.Code)
		}
	}
}

func TestLongPasswordIsRefusedWithoutHashing(t *testing.T) {
	long := strings.Repeat("a", maxPasswordLen+1)
	salt := make([]byte, saltLen)
	key, err := deriveKey(long, salt)
	if err != nil {
		t.Fatal(err)
	}
	if matches, err := (passwordHash{salt: salt, key: key}).matches(long); matches || err != nil {
		t.Errorf("matches() = %v, %v, want a refusal even with the right key", matches, err)
	}
}

func TestCreateForgetsExpiredSessions(t *testing.T) {
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	s := newSessions(func() time.Time { return now })
	s.create(Identity{Name: "ada"})
	now = now.Add(sessionTTL)
	s.create(Identity{Name: "bob"})
	if len(s.byHash) != 1 {
		t.Errorf("%d sessions kept, want only the new one", len(s.byHash))
	}
}
