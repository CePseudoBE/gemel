// Package gemel is a self-hostable digital twin runtime and the only place that wires adapters together.
package gemel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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
	// Entities are created at startup if they do not exist yet.
	Entities []core.EntityID
	Mappings []Mapping
	// Logger defaults to slog.Default() when nil.
	Logger *slog.Logger
}

// Gemel is a configured runtime, ready to Serve.
type Gemel struct {
	store  *sqlite.Store
	logger *slog.Logger
	ingest ingest.Config
}

func (cfg Config) validate() error {
	switch {
	case cfg.SQLitePath == "":
		return fmt.Errorf("%w: no SQLite path", ErrInvalidConfig)
	case cfg.BrokerURL == "":
		return fmt.Errorf("%w: no broker URL", ErrInvalidConfig)
	case len(cfg.Mappings) == 0:
		return fmt.Errorf("%w: no mappings", ErrInvalidConfig)
	}
	topics := make(map[string]bool, len(cfg.Mappings))
	for _, m := range cfg.Mappings {
		if err := core.ValidatePropertyName(m.Property); err != nil {
			return fmt.Errorf("%w: topic %q: %w", ErrInvalidConfig, m.Topic, err)
		}
		switch {
		case m.Topic == "":
			return fmt.Errorf("%w: mapping with no topic", ErrInvalidConfig)
		case topics[m.Topic]:
			return fmt.Errorf("%w: topic %q mapped twice", ErrInvalidConfig, m.Topic)
		case !slices.Contains(cfg.Entities, m.EntityID):
			return fmt.Errorf("%w: topic %q maps to undeclared entity %s", ErrInvalidConfig, m.Topic, m.EntityID)
		}
		topics[m.Topic] = true
	}
	return nil
}

// New opens the SQLite store and creates the declared entities; it does not connect to the broker.
func New(ctx context.Context, cfg Config) (*Gemel, error) {
	if err := cfg.validate(); err != nil {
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
	for _, id := range cfg.Entities {
		err := entities.Create(ctx, core.Entity{ID: id})
		if err != nil && !errors.Is(err, store.ErrAlreadyExists) {
			return nil, errors.Join(fmt.Errorf("create entity %s: %w", id, err), entities.Close())
		}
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
			Now:       time.Now,
			Logger:    logger,
		},
	}, nil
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
