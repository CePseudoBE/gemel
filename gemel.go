// Package gemel is a self-hostable digital twin runtime and the only place that wires adapters together.
package gemel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"slices"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/api"
	"github.com/CePseudoBE/gemel/internal/ingest"
	"github.com/CePseudoBE/gemel/internal/store/sqlite"
	"github.com/CePseudoBE/gemel/internal/web"
	"github.com/CePseudoBE/gemel/store"
)

const (
	readHeaderTimeout = 5 * time.Second
	readTimeout       = 10 * time.Second
	writeTimeout      = 10 * time.Second
	idleTimeout       = 120 * time.Second
	shutdownTimeout   = 10 * time.Second
)

// ErrInvalidConfig reports a Config with a missing or inconsistent field.
var ErrInvalidConfig = errors.New("invalid gemel config")

// Mapping feeds the readings published on Topic into one property of an entity.
type Mapping struct {
	Topic    string
	EntityID core.EntityID
	Property string
	Unit     string
}

// Config describes the store, the MQTT source and the entities Gemel serves.
type Config struct {
	SQLitePath string
	BrokerURL  string
	// Model holds the entities of a building model, created at startup before Entities; a stored entity is
	// kept as it is, with a warning when its relationships, place or anchor differ from the model.
	Model []core.Entity
	// Entities are created at startup if they do not exist yet.
	Entities []core.EntityID
	Mappings []Mapping
	// Logger defaults to slog.Default() when nil.
	Logger *slog.Logger
	// Now is the clock that receives readings and checks the model; nil means time.Now.
	Now func() time.Time
}

// Gemel is a configured runtime, ready to Serve.
type Gemel struct {
	store  *sqlite.Store
	logger *slog.Logger
	ingest ingest.Config
}

func (cfg Config) validate(now time.Time) error {
	switch {
	case cfg.SQLitePath == "":
		return fmt.Errorf("%w: no SQLite path", ErrInvalidConfig)
	case cfg.BrokerURL == "":
		return fmt.Errorf("%w: no broker URL", ErrInvalidConfig)
	case len(cfg.Mappings) == 0:
		return fmt.Errorf("%w: no mappings", ErrInvalidConfig)
	}
	for _, e := range cfg.Model {
		if err := errors.Join(core.ValidateEntity(e), core.ValidateNotFuture(e, now)); err != nil {
			return fmt.Errorf("%w: model entity %s: %w", ErrInvalidConfig, e.ID, err)
		}
	}
	if _, err := core.OrderByPartOf(cfg.Model); err != nil {
		return fmt.Errorf("%w: model: %w", ErrInvalidConfig, err)
	}
	topics := make(map[string]bool, len(cfg.Mappings))
	for _, m := range cfg.Mappings {
		if err := errors.Join(core.ValidatePropertyName(m.Property), core.ValidateUnit(m.Unit)); err != nil {
			return fmt.Errorf("%w: topic %q: %w", ErrInvalidConfig, m.Topic, err)
		}
		switch {
		case m.Topic == "":
			return fmt.Errorf("%w: mapping with no topic", ErrInvalidConfig)
		case topics[m.Topic]:
			return fmt.Errorf("%w: topic %q mapped twice", ErrInvalidConfig, m.Topic)
		case !slices.Contains(cfg.Entities, m.EntityID) && !slices.ContainsFunc(cfg.Model, func(e core.Entity) bool { return e.ID == m.EntityID }):
			return fmt.Errorf("%w: topic %q maps to undeclared entity %s", ErrInvalidConfig, m.Topic, m.EntityID)
		}
		if i := slices.IndexFunc(cfg.Model, func(e core.Entity) bool { return e.ID == m.EntityID }); i >= 0 {
			if err := core.ValidateChangeName(cfg.Model[i], m.Property); err != nil {
				return fmt.Errorf("%w: topic %q: %w", ErrInvalidConfig, m.Topic, err)
			}
		}
		topics[m.Topic] = true
	}
	return nil
}

// New opens the SQLite store and creates the declared entities; it does not connect to the broker.
func New(ctx context.Context, cfg Config) (*Gemel, error) {
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	if err := cfg.validate(now()); err != nil {
		return nil, err
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	entities, err := sqlite.Open(ctx, cfg.SQLitePath)
	if err != nil {
		return nil, fmt.Errorf("open store %s: %w", cfg.SQLitePath, err)
	}
	if err := createModel(ctx, entities, cfg.Model, logger); err != nil {
		return nil, errors.Join(err, entities.Close())
	}
	for _, id := range cfg.Entities {
		err := entities.Create(ctx, core.Entity{ID: id})
		if err != nil && !errors.Is(err, store.ErrAlreadyExists) {
			return nil, errors.Join(fmt.Errorf("create entity %s: %w", id, err), entities.Close())
		}
	}
	if err := checkMappingsAgainstStore(ctx, entities, cfg.Mappings); err != nil {
		return nil, errors.Join(err, entities.Close())
	}
	mappings := make(map[string]ingest.Mapping, len(cfg.Mappings))
	for _, m := range cfg.Mappings {
		mappings[m.Topic] = ingest.Mapping{EntityID: m.EntityID, Property: m.Property, Unit: m.Unit}
	}
	return &Gemel{
		store:  entities,
		logger: logger,
		ingest: ingest.Config{
			BrokerURL: cfg.BrokerURL,
			Mappings:  mappings,
			Store:     entities,
			History:   entities,
			Now:       now,
			Logger:    logger,
		},
	}, nil
}

// checkMappingsAgainstStore catches mappings that clash with a stored entity kept over a changed model file.
func checkMappingsAgainstStore(ctx context.Context, entities store.EntityStore, mappings []Mapping) error {
	for _, m := range mappings {
		e, err := entities.Get(ctx, m.EntityID)
		if err != nil {
			return fmt.Errorf("read mapped entity %s: %w", m.EntityID, err)
		}
		if err := core.ValidateChangeName(e, m.Property); err != nil {
			return fmt.Errorf("%w: topic %q: %w", ErrInvalidConfig, m.Topic, err)
		}
	}
	return nil
}

// createModel checks every parent outside the model before writing, so a bad model leaves nothing behind.
func createModel(ctx context.Context, entities store.EntityStore, model []core.Entity, logger *slog.Logger) error {
	ordered, err := core.OrderByPartOf(model)
	if err != nil {
		return fmt.Errorf("%w: model: %w", ErrInvalidConfig, err)
	}
	for _, e := range ordered {
		parent, ok := e.Relationships[core.IsPartOf]
		if !ok || slices.ContainsFunc(model, func(m core.Entity) bool { return m.ID == parent }) {
			continue
		}
		if _, err := entities.Get(ctx, parent); errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("%w: model entity %s: parent %s must be in the model or already stored", ErrInvalidConfig, e.ID, parent)
		} else if err != nil {
			return fmt.Errorf("read parent %s: %w", parent, err)
		}
	}
	for _, e := range ordered {
		err := entities.Create(ctx, e)
		switch {
		case err == nil:
		case errors.Is(err, store.ErrAlreadyExists):
			if err := warnIfChanged(ctx, entities, e, logger); err != nil {
				return err
			}
		case errors.Is(err, store.ErrNotFound):
			return fmt.Errorf("%w: model entity %s: parent must be in the model or already stored: %w", ErrInvalidConfig, e.ID, err)
		default:
			return fmt.Errorf("create model entity %s: %w", e.ID, err)
		}
	}
	return nil
}

// warnIfChanged reports a model edit that startup does not apply, since only Create exists for relationships and places.
func warnIfChanged(ctx context.Context, entities store.EntityStore, model core.Entity, logger *slog.Logger) error {
	stored, err := entities.Get(ctx, model.ID)
	if err != nil {
		return fmt.Errorf("read model entity %s: %w", model.ID, err)
	}
	if !maps.Equal(stored.Relationships, model.Relationships) || stored.Place != model.Place || stored.Anchor != model.Anchor {
		logger.WarnContext(ctx, "stored entity differs from the model file, keeping the stored one", "id", model.ID.String())
	}
	return nil
}

// Serve runs the HTTP API on l and the MQTT ingest until ctx is cancelled or one of them fails.
func (g *Gemel) Serve(ctx context.Context, l net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	routes := http.NewServeMux()
	routes.Handle("/ngsi-ld/", api.New(g.store, g.store, g.logger))
	routes.Handle("/", web.Handler())
	server := &http.Server{
		Handler:           routes,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		ErrorLog:          slog.NewLogLogger(g.logger.Handler(), slog.LevelError),
	}
	ingestDone := make(chan error, 1)
	go func() {
		ingestDone <- ingest.Run(ctx, g.ingest)
		cancel()
	}()
	httpDone := make(chan error, 1)
	go func() {
		httpDone <- server.Serve(l)
		cancel()
	}()
	<-ctx.Done()

	// ctx is already cancelled, so Shutdown needs its own deadline to drain in-flight requests.
	shutdownCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer stop()
	shutdownErr := server.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		// Handlers still running after the deadline would use the store after Close.
		shutdownErr = errors.Join(shutdownErr, server.Close())
	}
	httpErr := <-httpDone
	if errors.Is(httpErr, http.ErrServerClosed) {
		httpErr = nil
	}
	return errors.Join(httpErr, shutdownErr, <-ingestDone)
}

// Close closes the store; call it after Serve has returned.
func (g *Gemel) Close() error {
	return g.store.Close()
}
