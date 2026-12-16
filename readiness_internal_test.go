package gemel

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

type countingStore struct {
	store.EntityStore
	reads int
}

func (s *countingStore) Get(ctx context.Context, _ core.EntityID) (core.Entity, error) {
	s.reads++
	if err := ctx.Err(); err != nil {
		return core.Entity{}, err
	}
	return core.Entity{}, store.ErrNotFound
}

func TestReadinessAsksTheStoreOncePerSecond(t *testing.T) {
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	counting := &countingStore{}
	probe := &readiness{store: counting, logger: slog.New(slog.DiscardHandler), now: func() time.Time { return now }}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	for _, ctx := range []context.Context{gone, t.Context()} {
		recorder := httptest.NewRecorder()
		probe.ServeHTTP(recorder, httptest.NewRequestWithContext(ctx, http.MethodGet, "/readyz", http.NoBody))
		if recorder.Code != http.StatusOK {
			t.Errorf("status = %d, want 200", recorder.Code)
		}
	}
	if counting.reads != 1 {
		t.Errorf("%d reads in the same second, want 1", counting.reads)
	}
	now = now.Add(time.Second)
	probe.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/readyz", http.NoBody))
	if counting.reads != 2 {
		t.Errorf("%d reads a second later, want 2", counting.reads)
	}
}
