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
	"os"
	"slices"
	"strings"
	"time"

	"github.com/CePseudoBE/gemel/bus"
	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/api"
	"github.com/CePseudoBE/gemel/internal/auth"
	busmemory "github.com/CePseudoBE/gemel/internal/bus/memory"
	"github.com/CePseudoBE/gemel/internal/ingest"
	"github.com/CePseudoBE/gemel/internal/process"
	"github.com/CePseudoBE/gemel/internal/store/postgres"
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

// Source feeds the JSON payloads of one input into several entity properties; exactly one input is set.
type Source struct {
	// Name identifies the source in logs and status: 1 to 64 letters, digits, '.', '_' or '-'.
	Name string
	MQTT *MQTTSource
	Pull *PullSource
	Push *PushSource
	// Readings map fixed paths to fixed entities; Each, set instead, takes the entities from the payload.
	Readings []Reading
	Each     *Each
}

// Each reads a JSON array of entities of one type, creating unknown ones, with one property per measurement.
type Each struct {
	// Type is the only entity type an element may name, so a feed cannot write to other entities.
	Type string
	// EntityID is a path to the element's NGSI-LD URN, used as the entity ID.
	EntityID string
	// ObservedAt is a path to an RFC 3339 string or Unix seconds; empty means the receive time.
	ObservedAt string
	// Measurements is a path to a map from property name to {"value": <number>, "unit": "<unit>"}.
	Measurements string
}

func (e Each) toIngest() (*ingest.Each, error) {
	entityID, err := ingest.ParsePath(e.EntityID)
	if err != nil {
		return nil, fmt.Errorf("each entity: %w", err)
	}
	measurements, err := ingest.ParsePath(e.Measurements)
	if err != nil {
		return nil, fmt.Errorf("each measurements: %w", err)
	}
	each := &ingest.Each{Type: e.Type, EntityID: entityID, Measurements: measurements}
	if e.ObservedAt != "" {
		if each.ObservedAt, err = ingest.ParsePath(e.ObservedAt); err != nil {
			return nil, fmt.Errorf("each observedAt: %w", err)
		}
	}
	return each, nil
}

// Collector is custom Go code that brings data in, for sources a source file cannot describe.
type Collector interface {
	// Collect runs until ctx is cancelled and must return soon after, or Serve cannot stop. emit stores
	// changes, history first, and returns the store error so Collect can retry. Gemel restarts Collect
	// with a growing pause when it returns or panics.
	Collect(ctx context.Context, emit func(context.Context, []core.Change) error) error
}

// PushSource receives the payloads that senders POST to /ingest/{name} with "Authorization: Bearer <Token>".
type PushSource struct {
	// Token is at least 16 characters without spaces and is never logged.
	Token string
}

// PullSource fetches one HTTP JSON API at startup and then after every Interval.
type PullSource struct {
	URL string
	// Interval is the pause between polls, from 10 seconds to 24 hours.
	Interval time.Duration
	// Timeout bounds each request; zero means 10 seconds.
	Timeout time.Duration
	// Headers are sent with every request and never logged, so they may carry API keys.
	Headers map[string]string
}

func (p PullSource) headers() http.Header {
	headers := make(http.Header, len(p.Headers))
	for name, value := range p.Headers {
		headers[http.CanonicalHeaderKey(name)] = []string{value}
	}
	return headers
}

// MQTTSource receives the payloads published on one exact topic.
type MQTTSource struct {
	Topic string
}

// Reading maps one value of a source payload to one entity property.
type Reading struct {
	EntityID core.EntityID
	Property string
	Unit     string
	// Type is "number" (the default when empty), "text" or "bool".
	Type string
	// Value is a dotted path to the value, such as "current.temperature_2m" or "items.0.value".
	Value string
	// ObservedAt is a dotted path to an RFC 3339 string or Unix seconds; empty means the receive time.
	ObservedAt string
}

const (
	maxSourceNameLen = 64
	sourceNameChars  = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-"
)

func validSourceName(name string) bool {
	return len(name) > 0 && len(name) <= maxSourceNameLen &&
		!strings.ContainsFunc(name, func(r rune) bool { return !strings.ContainsRune(sourceNameChars, r) })
}

func (s Source) toIngest() (ingest.Source, error) {
	readings := make([]ingest.Reading, 0, len(s.Readings))
	for _, r := range s.Readings {
		value, err := ingest.ParsePath(r.Value)
		if err != nil {
			return ingest.Source{}, fmt.Errorf("reading %s.%s value: %w", r.EntityID, r.Property, err)
		}
		var observedAt ingest.Path
		if r.ObservedAt != "" {
			if observedAt, err = ingest.ParsePath(r.ObservedAt); err != nil {
				return ingest.Source{}, fmt.Errorf("reading %s.%s observedAt: %w", r.EntityID, r.Property, err)
			}
		}
		readings = append(readings, ingest.Reading{
			EntityID: r.EntityID, Property: r.Property, Unit: r.Unit, Kind: ingest.Kind(r.Type), Value: value, ObservedAt: observedAt,
		})
	}
	source := ingest.Source{Readings: readings}
	if s.Each != nil {
		each, err := s.Each.toIngest()
		if err != nil {
			return ingest.Source{}, err
		}
		source.Each = each
	}
	return source, source.Validate()
}

func (s Source) validateInput(topics map[string]bool) error {
	if s.Push != nil {
		return ingest.ValidateToken(s.Push.Token)
	}
	if s.Pull != nil {
		if len(s.Pull.headers()) != len(s.Pull.Headers) {
			return errors.New("a pull header is declared twice with different case")
		}
		return ingest.ValidatePull(s.Pull.URL, s.Pull.Interval, s.Pull.Timeout, s.Pull.headers())
	}
	if err := ingest.ValidateTopic(s.MQTT.Topic); err != nil {
		return err
	}
	if topics[s.MQTT.Topic] {
		return fmt.Errorf("topic %q mapped twice", s.MQTT.Topic)
	}
	topics[s.MQTT.Topic] = true
	return nil
}

func inputCount(s Source) int {
	count := 0
	for _, set := range []bool{s.MQTT != nil, s.Pull != nil, s.Push != nil} {
		if set {
			count++
		}
	}
	return count
}

func (cfg Config) usesMQTT() bool {
	return len(cfg.Mappings) > 0 || slices.ContainsFunc(cfg.Sources, func(s Source) bool { return s.MQTT != nil })
}

// target is one entity property that a mapping or a source reading writes.
type target struct {
	origin   string
	entityID core.EntityID
	property string
	unit     string
}

func (cfg Config) targets() []target {
	var targets []target
	for _, m := range cfg.Mappings {
		targets = append(targets, target{origin: fmt.Sprintf("topic %q", m.Topic), entityID: m.EntityID, property: m.Property, unit: m.Unit})
	}
	for _, s := range cfg.Sources {
		for _, r := range s.Readings {
			targets = append(targets, target{origin: fmt.Sprintf("source %q", s.Name), entityID: r.EntityID, property: r.Property, unit: r.Unit})
		}
	}
	return targets
}

// User logs in with a name and the hash of a password, written by "gemel hash-password".
type User = auth.User

// APIKey lets a script read with "Authorization: Bearer <Token>".
type APIKey = auth.APIKey

// OIDC lets people log in through an OpenID Connect provider.
type OIDC = auth.OIDC

// Auth lists who may read entities and their history; each needs at least one grant.
type Auth struct {
	// PublicURL is the address users type, such as "https://twin.example.org"; http is accepted only for localhost.
	PublicURL string
	Users     []User
	// APIKeys have tokens of at least 16 characters without spaces, which are never logged.
	APIKeys []APIKey
	OIDC    *OIDC
}

// newAuth returns nil when cfg has no Auth, which leaves the API open.
func (cfg Config) newAuth(now func() time.Time, logger *slog.Logger) (*auth.Auth, error) {
	if cfg.Auth == nil {
		return nil, nil
	}
	for _, k := range cfg.Auth.APIKeys {
		if err := ingest.ValidateToken(k.Token); err != nil {
			return nil, fmt.Errorf("%w: API key %q: %w", ErrInvalidConfig, k.Name, err)
		}
		if k.Token == cfg.StatusToken {
			return nil, fmt.Errorf("%w: API key %q has the status token", ErrInvalidConfig, k.Name)
		}
	}
	a, err := auth.New(auth.Config{
		PublicURL: cfg.Auth.PublicURL, Users: cfg.Auth.Users, APIKeys: cfg.Auth.APIKeys, OIDC: cfg.Auth.OIDC,
		Now: now, Logger: logger,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	return a, nil
}

// Config describes the store, the inputs and the entities Gemel serves.
type Config struct {
	// SQLitePath is the database file, created if missing; set either SQLitePath or PostgresURL.
	SQLitePath string
	// PostgresURL is a "postgres://" connection URL; it may hold a password and is never logged.
	PostgresURL string
	// BrokerURL is required only when a mapping or a source reads MQTT.
	BrokerURL string
	// ClientID names the persistent MQTT session, so unacknowledged readings survive a restart; empty means "gemel-<hostname>".
	ClientID string
	// Model holds the entities of a building model, created at startup before Entities; a stored entity is
	// kept as it is, with a warning when its relationships, place or anchor differ from the model.
	Model []core.Entity
	// Entities are created at startup if they do not exist yet.
	Entities []core.EntityID
	Mappings []Mapping
	// Sources feed several properties from each payload; a topic belongs to one mapping or one source.
	Sources []Source
	// StatusToken, when set, serves GET /api/sources to requests with "Authorization: Bearer <StatusToken>";
	// without it the endpoint does not exist. It is at least 16 characters without spaces and is never logged.
	StatusToken string
	// Auth restricts who may read; nil leaves entities and history open to everyone who can reach the server.
	// With Auth, GET /api/sources also answers admins of the whole twin.
	Auth *Auth
	// Collectors maps a name, unique among sources and collectors, to custom Go code that brings data in.
	Collectors map[string]Collector
	// Harvesters maps a name to custom Go code that derives new values from stored changes.
	Harvesters map[string]Harvester
	// Alerts derive true or false properties from limits.
	Alerts []Alert
	// Assets keeps the 3D files that the places of the model name; nil serves no file.
	Assets *Assets
	// Logger defaults to slog.Default() when nil.
	Logger *slog.Logger
	// Now is the clock that receives readings and checks the model; nil means time.Now.
	Now func() time.Time
}

type closableStore interface {
	store.EntityStore
	store.EntityLister
	store.HistoryStore
	store.SubscriptionStore
	Close() error
}

// Gemel is a configured runtime, ready to Serve.
type Gemel struct {
	store  publishingStore
	events bus.EventBus
	logger *slog.Logger
	now    func() time.Time
	// assets is nil when no files are kept.
	assets *openAssets
	// mqtt is nil when no mapping or source reads MQTT.
	mqtt       *ingest.Config
	pulls      []ingest.PullConfig
	collectors []ingest.CollectorConfig
	harvesters []process.Config
	// push is nil when no source is pushed to.
	push http.Handler
	// status is nil when neither a status token nor auth is set.
	status   http.Handler
	statuses []*ingest.Status
	// auth and login are nil when the API is open.
	auth  *auth.Auth
	login http.Handler
}

func (cfg Config) validate(now time.Time) error {
	switch {
	case (cfg.SQLitePath == "") == (cfg.PostgresURL == ""):
		return fmt.Errorf("%w: set exactly one of a SQLite path and a Postgres URL", ErrInvalidConfig)
	case cfg.BrokerURL == "" && cfg.usesMQTT():
		return fmt.Errorf("%w: no broker URL", ErrInvalidConfig)
	case len(cfg.Mappings) == 0 && len(cfg.Sources) == 0 && len(cfg.Collectors) == 0:
		return fmt.Errorf("%w: no mappings, sources or collectors", ErrInvalidConfig)
	}
	if cfg.PostgresURL != "" {
		if err := postgres.ValidateURL(cfg.PostgresURL); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidConfig, err)
		}
	}
	if cfg.usesMQTT() {
		if err := ingest.ValidateBrokerURL(cfg.BrokerURL); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidConfig, err)
		}
	}
	for _, e := range cfg.Model {
		if err := errors.Join(core.ValidateEntity(e), core.ValidateNotFuture(e, now)); err != nil {
			return fmt.Errorf("%w: model entity %s: %w", ErrInvalidConfig, e.ID, err)
		}
	}
	if cfg.Assets != nil {
		if err := errors.Join(cfg.Assets.validate(), validateModelFiles(cfg.Model)); err != nil {
			return err
		}
	}
	if _, err := core.OrderByPartOf(cfg.Model); err != nil {
		return fmt.Errorf("%w: model: %w", ErrInvalidConfig, err)
	}
	if err := cfg.validateInputs(); err != nil {
		return err
	}
	if err := cfg.validateTargets(); err != nil {
		return err
	}
	return cfg.validateHarvesters()
}

// validateInputs checks that every topic and source name is valid and used once.
func (cfg Config) validateInputs() error {
	if cfg.StatusToken != "" {
		if err := ingest.ValidateToken(cfg.StatusToken); err != nil {
			return fmt.Errorf("%w: status token: %w", ErrInvalidConfig, err)
		}
	}
	topics := make(map[string]bool, len(cfg.Mappings)+len(cfg.Sources))
	for _, m := range cfg.Mappings {
		if err := ingest.ValidateTopic(m.Topic); err != nil {
			return fmt.Errorf("%w: mapping: %w", ErrInvalidConfig, err)
		}
		if topics[m.Topic] {
			return fmt.Errorf("%w: topic %q mapped twice", ErrInvalidConfig, m.Topic)
		}
		topics[m.Topic] = true
	}
	names := make(map[string]bool, len(cfg.Sources))
	for _, s := range cfg.Sources {
		switch {
		case !validSourceName(s.Name):
			return fmt.Errorf("%w: source name %q must be 1 to %d letters, digits, '.', '_' or '-'", ErrInvalidConfig, s.Name, maxSourceNameLen)
		case names[s.Name]:
			return fmt.Errorf("%w: source %q declared twice", ErrInvalidConfig, s.Name)
		case s.Name == mappingsStatusName && len(cfg.Mappings) > 0:
			return fmt.Errorf("%w: source name %q is taken by the mappings", ErrInvalidConfig, s.Name)
		case inputCount(s) != 1:
			return fmt.Errorf("%w: source %q needs exactly one input", ErrInvalidConfig, s.Name)
		}
		if err := s.validateInput(topics); err != nil {
			return fmt.Errorf("%w: source %q: %w", ErrInvalidConfig, s.Name, err)
		}
		if _, err := s.toIngest(); err != nil {
			return fmt.Errorf("%w: source %q: %w", ErrInvalidConfig, s.Name, err)
		}
		names[s.Name] = true
	}
	for name, c := range cfg.Collectors {
		switch {
		case !validSourceName(name):
			return fmt.Errorf("%w: collector name %q must be 1 to %d letters, digits, '.', '_' or '-'", ErrInvalidConfig, name, maxSourceNameLen)
		case names[name], name == mappingsStatusName && len(cfg.Mappings) > 0:
			return fmt.Errorf("%w: collector %q has the name of a source", ErrInvalidConfig, name)
		case c == nil:
			return fmt.Errorf("%w: collector %q is nil", ErrInvalidConfig, name)
		}
	}
	return nil
}

// validateTargets checks that every mapped property can be written on a declared entity.
func (cfg Config) validateTargets() error {
	for _, t := range cfg.targets() {
		if err := errors.Join(core.ValidatePropertyName(t.property), core.ValidateUnit(t.unit)); err != nil {
			return fmt.Errorf("%w: %s: %w", ErrInvalidConfig, t.origin, err)
		}
		if !slices.Contains(cfg.Entities, t.entityID) && !slices.ContainsFunc(cfg.Model, func(e core.Entity) bool { return e.ID == t.entityID }) {
			return fmt.Errorf("%w: %s maps to undeclared entity %s", ErrInvalidConfig, t.origin, t.entityID)
		}
		if i := slices.IndexFunc(cfg.Model, func(e core.Entity) bool { return e.ID == t.entityID }); i >= 0 {
			if err := core.ValidateChangeName(cfg.Model[i], t.property); err != nil {
				return fmt.Errorf("%w: %s: %w", ErrInvalidConfig, t.origin, err)
			}
		}
	}
	return nil
}

func openStore(ctx context.Context, cfg Config) (closableStore, error) {
	if cfg.PostgresURL != "" {
		s, err := postgres.Open(ctx, cfg.PostgresURL)
		if err != nil {
			return nil, fmt.Errorf("open Postgres store: %w", err)
		}
		return s, nil
	}
	s, err := sqlite.Open(ctx, cfg.SQLitePath)
	if err != nil {
		return nil, fmt.Errorf("open store %s: %w", cfg.SQLitePath, err)
	}
	return s, nil
}

// New opens the store and creates the declared entities; it does not connect to the broker.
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
	access, err := cfg.newAuth(now, logger)
	if err != nil {
		return nil, err
	}
	opened, err := openStore(ctx, cfg)
	if err != nil {
		return nil, err
	}
	events := busmemory.New()
	entities := publishingStore{closableStore: opened, events: events, logger: logger}
	if err := createModel(ctx, entities, cfg.Model, logger); err != nil {
		return nil, errors.Join(err, entities.Close())
	}
	for _, id := range cfg.Entities {
		err := entities.Create(ctx, core.Entity{ID: id})
		if err != nil && !errors.Is(err, store.ErrAlreadyExists) {
			return nil, errors.Join(fmt.Errorf("create entity %s: %w", id, err), entities.Close())
		}
	}
	if err := errors.Join(checkTargetsAgainstStore(ctx, entities, cfg.targets()), checkAlertsAgainstStore(ctx, entities, cfg.Alerts)); err != nil {
		return nil, errors.Join(err, entities.Close())
	}
	g := &Gemel{store: entities, events: events, logger: logger, now: now, auth: access}
	g.wireHarvesters(cfg, now)
	if err := errors.Join(g.wireInputs(cfg, now), g.wireAccess(cfg.StatusToken)); err != nil {
		return nil, errors.Join(err, entities.Close())
	}
	if cfg.Assets != nil {
		if g.assets, err = cfg.Assets.open(now, logger); err != nil {
			return nil, errors.Join(err, entities.Close())
		}
	}
	return g, nil
}

// wireAccess builds the login and status handlers; call it after wireInputs, which registers the statuses.
func (g *Gemel) wireAccess(statusToken string) error {
	status := ingest.StatusHandler(g.statuses)
	if statusToken != "" {
		withToken, err := ingest.RequireBearer(statusToken, status)
		if err != nil {
			return fmt.Errorf("%w: status token: %w", ErrInvalidConfig, err)
		}
		g.status = withToken
	}
	if g.auth == nil {
		return nil
	}
	login, err := g.auth.Handler()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	g.login = login
	g.status = forAdmins(g.auth, status, g.status)
	return nil
}

// forAdmins serves next to admins of the whole twin and leaves unknown senders to withToken, if any.
func forAdmins(a *auth.Auth, next, withToken http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		identity, known := a.Identify(r)
		switch {
		case known && core.CanReadSources(identity.Grants):
			next.ServeHTTP(w, r)
		case known:
			http.Error(w, "forbidden", http.StatusForbidden)
		case withToken != nil:
			withToken.ServeHTTP(w, r)
		default:
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		}
	})
}

func (g *Gemel) wireHarvesters(cfg Config, now func() time.Time) {
	harvests := make(map[string]process.HarvestFunc, len(cfg.Harvesters)+1)
	for name, h := range cfg.Harvesters {
		harvests[name] = h.Harvest
	}
	if len(cfg.Alerts) > 0 {
		harvests[alertsName] = checkAlerts(cfg.Alerts)
	}
	for name, harvest := range harvests {
		g.harvesters = append(g.harvesters, process.Config{
			Name: name, Harvest: harvest, Events: g.events, Store: g.store.closableStore, History: g.store, Now: now, Logger: g.logger,
		})
	}
}

// wireInputs builds the collectors, the push handler and their statuses from a validated cfg.
func (g *Gemel) wireInputs(cfg Config, now func() time.Time) error {
	mappings := make(map[string]ingest.Mapping, len(cfg.Mappings))
	for _, m := range cfg.Mappings {
		mappings[m.Topic] = ingest.Mapping{EntityID: m.EntityID, Property: m.Property, Unit: m.Unit}
	}
	statuses := make(map[string]*ingest.Status, len(cfg.Mappings)+len(cfg.Sources))
	if len(cfg.Mappings) > 0 {
		mappingStatus := g.newStatus(mappingsStatusName, "mqtt")
		for _, m := range cfg.Mappings {
			statuses[m.Topic] = mappingStatus
		}
	}
	sources := make(map[string]ingest.Source, len(cfg.Sources))
	pushes := make(map[string]ingest.PushSource)
	for _, s := range cfg.Sources {
		source, err := s.toIngest()
		if err != nil {
			return fmt.Errorf("%w: source %q: %w", ErrInvalidConfig, s.Name, err)
		}
		switch {
		case s.Pull != nil:
			g.pulls = append(g.pulls, ingest.PullConfig{
				Name: s.Name, URL: s.Pull.URL, Headers: s.Pull.headers(), Interval: s.Pull.Interval, Timeout: s.Pull.Timeout,
				Source: source, Store: g.store, History: g.store, Now: now, Logger: g.logger, Status: g.newStatus(s.Name, "pull"),
			})
		case s.Push != nil:
			pushes[s.Name] = ingest.PushSource{Token: s.Push.Token, Source: source, Status: g.newStatus(s.Name, "push")}
		default:
			sources[s.MQTT.Topic] = source
			statuses[s.MQTT.Topic] = g.newStatus(s.Name, "mqtt")
		}
	}
	if len(pushes) > 0 {
		push, err := ingest.NewPushHandler(ingest.PushConfig{Sources: pushes, Store: g.store, History: g.store, Now: now, Logger: g.logger})
		if err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidConfig, err)
		}
		g.push = push
	}
	for name, c := range cfg.Collectors {
		g.collectors = append(g.collectors, ingest.CollectorConfig{
			Name: name, Collect: c.Collect,
			Store: g.store, History: g.store, Now: now, Logger: g.logger, Status: g.newStatus(name, "collector"),
		})
	}
	if cfg.usesMQTT() {
		g.mqtt = &ingest.Config{
			BrokerURL: cfg.BrokerURL,
			ClientID:  clientID(cfg.ClientID),
			Mappings:  mappings,
			Sources:   sources,
			Statuses:  statuses,
			Store:     g.store,
			History:   g.store,
			Now:       now,
			Logger:    g.logger,
		}
	}
	return nil
}

// mappingsStatusName reports every mapping together, since mappings have no name of their own.
const mappingsStatusName = "mappings"

func (g *Gemel) newStatus(name, kind string) *ingest.Status {
	status := ingest.NewStatus(name, kind)
	g.statuses = append(g.statuses, status)
	return status
}

func clientID(configured string) string {
	if configured != "" {
		return configured
	}
	host, err := os.Hostname()
	if err != nil || host == "" {
		return "gemel"
	}
	return "gemel-" + host
}

// checkTargetsAgainstStore catches targets that clash with a stored entity kept over a changed model file.
func checkTargetsAgainstStore(ctx context.Context, entities store.EntityStore, targets []target) error {
	for _, t := range targets {
		e, err := entities.Get(ctx, t.entityID)
		if err != nil {
			return fmt.Errorf("read mapped entity %s: %w", t.entityID, err)
		}
		if err := core.ValidateChangeName(e, t.property); err != nil {
			return fmt.Errorf("%w: %s: %w", ErrInvalidConfig, t.origin, err)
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

func (g *Gemel) routes(stop <-chan struct{}, webhooks *process.Webhooks) http.Handler {
	routes := http.NewServeMux()
	var grantsOf api.GrantsFunc
	if g.auth != nil {
		grantsOf = func(r *http.Request) ([]core.Grant, bool) {
			identity, known := g.auth.Identify(r)
			return identity.Grants, known
		}
		routes.Handle("/login", g.login)
		routes.Handle("/login/", g.login)
		routes.Handle("/logout", g.login)
	}
	config := api.Config{
		Entities: g.store, History: g.store, GrantsOf: grantsOf, Events: g.events, Subscriptions: webhooks,
		Stop: stop, Logger: g.logger,
	}
	if g.assets != nil {
		config.Files = g.assets
		if g.assets.files != nil {
			routes.Handle("GET /files/", g.assets.files)
		}
	}
	handler := api.New(config)
	routes.Handle("/ngsi-ld/", handler)
	routes.Handle("/api/stream", handler)
	routes.Handle("/api/places/", handler)
	if g.push != nil {
		routes.Handle("POST /ingest/{source}", g.push)
	}
	if g.status != nil {
		routes.Handle("GET /api/sources", g.status)
	}
	routes.HandleFunc("GET /healthz", func(http.ResponseWriter, *http.Request) {})
	routes.Handle("GET /readyz", &readiness{store: g.store, logger: g.logger, now: g.now})
	routes.Handle("/", web.Handler())
	return routes
}

// startWebhooks returns nil without auth, since nobody could then delete a subscription that sends data out.
func (g *Gemel) startWebhooks(ctx context.Context) (*process.Webhooks, error) {
	stored, err := g.store.ListSubscriptions(ctx)
	if err != nil {
		return nil, fmt.Errorf("read subscriptions: %w", err)
	}
	if g.auth != nil {
		if len(stored) > 0 {
			g.logger.InfoContext(ctx, "calling the stored subscriptions", "subscriptions", len(stored))
		}
		return process.StartWebhooks(ctx, process.WebhookConfig{
			Store: g.store, Events: g.events, Render: api.Normalized, Now: g.now, Logger: g.logger,
		})
	}
	if len(stored) > 0 {
		g.logger.WarnContext(ctx, "no auth is configured: the stored subscriptions are not called", "subscriptions", len(stored))
	}
	return nil, nil
}

// Serve runs the HTTP API and push ingest on l, the MQTT ingest, every pull source, collector and harvester until ctx is cancelled or one of them fails.
func (g *Gemel) Serve(ctx context.Context, l net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if addr, ok := l.Addr().(*net.TCPAddr); g.auth == nil && ok && !addr.IP.IsLoopback() {
		g.logger.WarnContext(ctx, "no auth is configured: anyone who can reach this address reads every entity", "addr", addr.String())
	}
	webhooks, err := g.startWebhooks(ctx)
	if err != nil {
		return errors.Join(err, l.Close())
	}
	server := &http.Server{
		Handler:           g.routes(ctx.Done(), webhooks),
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		ErrorLog:          slog.NewLogLogger(g.logger.Handler(), slog.LevelError),
	}
	var workers []func() error
	if webhooks != nil {
		workers = append(workers, func() error {
			webhooks.Wait(ctx)
			return nil
		})
	}
	for _, harvester := range g.harvesters {
		run, err := process.Subscribe(ctx, harvester)
		if err != nil {
			return errors.Join(err, l.Close())
		}
		workers = append(workers, run)
	}
	if g.mqtt != nil {
		workers = append(workers, func() error { return ingest.Run(ctx, *g.mqtt) })
	}
	for _, pull := range g.pulls {
		workers = append(workers, func() error { return ingest.Poll(ctx, pull) })
	}
	for _, collector := range g.collectors {
		workers = append(workers, func() error { return ingest.RunCollector(ctx, collector) })
	}
	workersDone := make(chan error, len(workers))
	for _, work := range workers {
		go func() {
			workersDone <- work()
			cancel()
		}()
	}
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
		closeErr := server.Close()
		if errors.Is(shutdownErr, context.DeadlineExceeded) {
			g.logger.WarnContext(ctx, "cut off requests that were still running, such as a long download")
			shutdownErr = nil
		}
		shutdownErr = errors.Join(shutdownErr, closeErr)
	}
	httpErr := <-httpDone
	if errors.Is(httpErr, http.ErrServerClosed) {
		httpErr = nil
	}
	errs := []error{httpErr, shutdownErr}
	for range workers {
		errs = append(errs, <-workersDone)
	}
	return errors.Join(errs...)
}

// Close closes the store; call it after Serve has returned.
func (g *Gemel) Close() error {
	if g.assets != nil {
		return errors.Join(g.store.Close(), g.assets.close())
	}
	return g.store.Close()
}
