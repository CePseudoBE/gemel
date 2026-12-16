package gemel

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

const (
	readyTimeout = 2 * time.Second
	// readyReuse keeps a flood of anonymous probes off the store.
	readyReuse = time.Second
)

// readiness answers 200 while the store answers.
type readiness struct {
	store  store.EntityStore
	logger *slog.Logger
	now    func() time.Time

	mu        sync.Mutex
	checkedAt time.Time
	err       error
}

func (p *readiness) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := p.check(r.Context()); err != nil {
		http.Error(w, "the store does not answer", http.StatusServiceUnavailable)
	}
}

func (p *readiness) check(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.now().Sub(p.checkedAt) < readyReuse {
		return p.err
	}
	// The answer serves other probes too, so it must not depend on this sender staying connected.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), readyTimeout)
	defer cancel()
	_, p.err = p.store.Get(ctx, core.EntityID{})
	// No entity has the empty ID, so "not found" proves that the store answers.
	if errors.Is(p.err, store.ErrNotFound) {
		p.err = nil
	}
	if p.err != nil {
		p.logger.ErrorContext(ctx, "store is not ready", "err", p.err)
	}
	p.checkedAt = p.now()
	return p.err
}
