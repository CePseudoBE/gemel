package ingest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

const (
	maxPayloadBytes         = 64 << 10
	connectTimeout          = 10 * time.Second
	disconnectQuiesceMillis = 250
	defaultApplyTimeout     = 5 * time.Second
	defaultRedeliveryDelay  = 5 * time.Second
	answerTimeout           = 5 * time.Second
	maxReconnectInterval    = 30 * time.Second
	maxMQTTStringBytes      = 65535
	// subscriptionRefused is the MQTT 3.1.1 SUBACK failure code, which paho reports without an error.
	subscriptionRefused = 0x80
)

// ErrInvalidConfig reports a Config with a missing or invalid field.
var ErrInvalidConfig = errors.New("invalid ingest config")

// Config holds what Run needs to feed MQTT readings into a store.
type Config struct {
	BrokerURL string
	// ClientID names the persistent MQTT session, so it must stay the same across restarts and be unique per broker.
	ClientID string
	// Mappings maps each exact MQTT topic to the mapping of its payloads.
	Mappings map[string]Mapping
	// Sources maps each exact MQTT topic to the source of its payloads; a topic is in Mappings or Sources, not both.
	Sources map[string]Source
	Store   store.EntityStore
	// History receives each reading before Store, so a redelivered message never leaves a current value without its history.
	// A redelivered payload without observedAt gets a new receive time, so only payloads with observedAt replay exactly.
	History store.HistoryStore
	Now     func() time.Time
	Logger  *slog.Logger
	// ApplyTimeout bounds the history and store writes of each message, and apart from them each entity lookup; zero means 5 seconds.
	ApplyTimeout time.Duration
	// Statuses maps a topic to the status its messages update; a topic without one is not tracked.
	Statuses map[string]*Status
	// createEntities is set for the writes of an Each source, whose entity IDs come from the payload.
	createEntities bool
	// RedeliveryDelay is the pause before the new session that redelivers a message whose write failed; zero means 5 seconds.
	// A delay shorter than ApplyTimeout may retry while a slow write still holds the old connection.
	RedeliveryDelay time.Duration
}

func (cfg Config) validate() error {
	switch {
	case cfg.ClientID == "" || len(cfg.ClientID) > maxMQTTStringBytes || !utf8.ValidString(cfg.ClientID):
		return fmt.Errorf("%w: client ID must be 1 to %d bytes of UTF-8", ErrInvalidConfig, maxMQTTStringBytes)
	case len(cfg.Mappings) == 0 && len(cfg.Sources) == 0:
		return fmt.Errorf("%w: no mappings or sources", ErrInvalidConfig)
	case cfg.Store == nil:
		return fmt.Errorf("%w: no store", ErrInvalidConfig)
	case cfg.History == nil:
		return fmt.Errorf("%w: no history store", ErrInvalidConfig)
	case cfg.Now == nil:
		return fmt.Errorf("%w: no clock", ErrInvalidConfig)
	case cfg.Logger == nil:
		return fmt.Errorf("%w: no logger", ErrInvalidConfig)
	case cfg.ApplyTimeout < 0:
		return fmt.Errorf("%w: negative apply timeout", ErrInvalidConfig)
	case cfg.RedeliveryDelay < 0:
		return fmt.Errorf("%w: negative redelivery delay", ErrInvalidConfig)
	}
	if err := ValidateBrokerURL(cfg.BrokerURL); err != nil {
		return err
	}
	for topic := range cfg.Mappings {
		if err := ValidateTopic(topic); err != nil {
			return err
		}
	}
	for topic, source := range cfg.Sources {
		if err := ValidateTopic(topic); err != nil {
			return err
		}
		if _, ok := cfg.Mappings[topic]; ok {
			return fmt.Errorf("%w: topic %q is in both mappings and sources", ErrInvalidConfig, topic)
		}
		if err := source.Validate(); err != nil {
			return fmt.Errorf("topic %q: %w", topic, err)
		}
	}
	return nil
}

// ValidateBrokerURL reports a broker URL that the MQTT client cannot read or would read wrongly, wrapping ErrInvalidConfig.
func ValidateBrokerURL(brokerURL string) error {
	// The MQTT client also takes an address without a scheme.
	if !strings.Contains(brokerURL, "://") {
		brokerURL = "tcp://" + brokerURL
	}
	u, err := url.Parse(brokerURL)
	// An unescaped '/', '?' or '#' in the password moves the rest of it, and the '@', out of the host part.
	if err != nil || strings.Contains(u.Path+u.RawQuery+u.Fragment, "@") {
		// The parse error would quote the password.
		return fmt.Errorf("%w: the broker URL cannot be read; URL-escape special characters in the password", ErrInvalidConfig)
	}
	return nil
}

// ValidateTopic reports a topic that is not one exact MQTT topic, wrapping ErrInvalidConfig.
func ValidateTopic(topic string) error {
	switch {
	case topic == "" || len(topic) > maxMQTTStringBytes:
		return fmt.Errorf("%w: topic must be 1 to %d bytes", ErrInvalidConfig, maxMQTTStringBytes)
	case !utf8.ValidString(topic) || strings.ContainsRune(topic, 0):
		return fmt.Errorf("%w: topic %q is not valid UTF-8 without NUL", ErrInvalidConfig, topic)
	case strings.ContainsAny(topic, "+#"):
		return fmt.Errorf("%w: topic %q has a wildcard; each topic must be exact", ErrInvalidConfig, topic)
	}
	return nil
}

// Run subscribes to every mapped topic and applies each reading until ctx is cancelled.
func Run(ctx context.Context, cfg Config) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	if cfg.ApplyTimeout == 0 {
		cfg.ApplyTimeout = defaultApplyTimeout
	}
	if cfg.RedeliveryDelay == 0 {
		cfg.RedeliveryDelay = defaultRedeliveryDelay
	}
	routes := cfg.routes()
	// A failed write leaves its message unacknowledged, and MQTT 3.1.1 only redelivers on a new session.
	newSession := make(chan struct{}, 1)
	requestNewSession := func() {
		select {
		case newSession <- struct{}{}:
		default:
		}
	}
	options := mqtt.NewClientOptions().
		AddBroker(cfg.BrokerURL).
		SetClientID(cfg.ClientID).
		SetCleanSession(false).
		SetAutoAckDisabled(true).
		SetAutoReconnect(true).
		SetConnectTimeout(connectTimeout).
		SetMaxReconnectInterval(maxReconnectInterval).
		SetOnConnectHandler(func(client mqtt.Client) {
			cfg.Logger.InfoContext(ctx, "connected to the MQTT broker")
			subscribe(ctx, client, cfg.Logger, routes)
		}).
		SetConnectionLostHandler(func(_ mqtt.Client, err error) {
			cfg.Logger.WarnContext(ctx, "connection to the MQTT broker lost, reconnecting", "err", err)
			for _, status := range cfg.Statuses {
				status.recordFailure(0, fmt.Errorf("connection to the MQTT broker lost: %w", err), cfg.Now())
			}
		}).
		// A topic left over from an earlier config would otherwise fill the broker's in-flight window.
		SetDefaultPublishHandler(func(_ mqtt.Client, message mqtt.Message) {
			cfg.Logger.WarnContext(ctx, "no mapping or source for topic, message skipped", "topic", message.Topic())
			message.Ack()
		})
	client := mqtt.NewClient(options)
	// Routes go in before Connect because a resumed session redelivers unacknowledged messages right away.
	for topic, parse := range routes {
		client.AddRoute(topic, func(_ mqtt.Client, message mqtt.Message) {
			logger := cfg.Logger.With("topic", topic)
			status := cfg.Statuses[topic]
			if len(message.Payload()) > maxPayloadBytes {
				logger.WarnContext(ctx, "payload too large, message skipped", "bytes", len(message.Payload()))
				status.recordFailure(1, fmt.Errorf("payload of %d bytes is over the %d-byte limit", len(message.Payload()), maxPayloadBytes), cfg.Now())
				message.Ack()
				return
			}
			routeCfg := cfg
			routeCfg.createEntities = cfg.Sources[topic].Each != nil
			if handle(ctx, routeCfg, logger, status, true, message.Payload(), parse) {
				message.Ack()
				return
			}
			requestNewSession()
		})
	}
	if err := connect(ctx, client); err != nil {
		// The broker URL can hold a password, so it stays out of the error.
		return fmt.Errorf("connect to MQTT broker: %w", err)
	}
	for {
		select {
		case <-ctx.Done():
			client.Disconnect(disconnectQuiesceMillis)
			return nil
		case <-newSession:
		}
		// Waiting before the disconnect lets the messages already received be handled in order.
		select {
		case <-ctx.Done():
			client.Disconnect(disconnectQuiesceMillis)
			return nil
		case <-time.After(cfg.RedeliveryDelay):
		}
		client.Disconnect(disconnectQuiesceMillis)
		if err := connect(ctx, client); err != nil && ctx.Err() == nil {
			cfg.Logger.WarnContext(ctx, "reconnect for redelivery failed, retrying", "err", err)
			requestNewSession()
		}
	}
}

func connect(ctx context.Context, client mqtt.Client) error {
	token := client.Connect()
	select {
	case <-token.Done():
		return token.Error()
	case <-ctx.Done():
		// The caller sees ctx cancelled and disconnects, which also ends this connection attempt.
		return nil
	}
}

type parseFunc func(payload []byte, receivedAt time.Time) ([]core.Change, []error)

func (cfg Config) routes() map[string]parseFunc {
	routes := make(map[string]parseFunc, len(cfg.Mappings)+len(cfg.Sources))
	for topic, mapping := range cfg.Mappings {
		routes[topic] = func(payload []byte, receivedAt time.Time) ([]core.Change, []error) {
			change, err := mapping.Change(payload, receivedAt)
			if err != nil {
				return nil, []error{err}
			}
			return []core.Change{change}, nil
		}
	}
	for topic, source := range cfg.Sources {
		routes[topic] = source.Changes
	}
	return routes
}

// subscribe runs on every connection in case the broker lost the session.
func subscribe(ctx context.Context, client mqtt.Client, logger *slog.Logger, routes map[string]parseFunc) {
	for topic := range routes {
		token := client.Subscribe(topic, 1, nil)
		token.Wait()
		if err := token.Error(); err != nil {
			logger.ErrorContext(ctx, "subscribe failed", "topic", topic, "err", err)
			continue
		}
		if result, ok := token.(*mqtt.SubscribeToken); ok && result.Result()[topic] == subscriptionRefused {
			logger.ErrorContext(ctx, "subscription refused by the broker", "topic", topic)
		}
	}
}

// handle reports whether the message is done with: stored, or skipped because it can never be stored.
// retried says whether a failed write comes back (MQTT redelivery) or is lost (the next poll fetches new data).
func handle(ctx context.Context, cfg Config, logger *slog.Logger, status *Status, retried bool, payload []byte, parse parseFunc) bool {
	if ctx.Err() != nil {
		return false
	}
	receivedAt := cfg.Now()
	changes, errs := parse(payload, receivedAt)
	if len(changes) == 0 {
		logger.WarnContext(ctx, "invalid payload, message skipped", "err", errors.Join(errs...))
		status.recordFailure(len(errs), errors.Join(errs...), receivedAt)
		return true
	}
	for _, err := range errs {
		logger.WarnContext(ctx, "invalid reading skipped", "err", err)
	}
	changes, skipped, err := write(ctx, cfg, changes)
	for _, err := range skipped {
		logger.WarnContext(ctx, "invalid reading skipped", "err", err)
	}
	errs = append(errs, skipped...)
	switch {
	case err == nil:
		status.recordFailure(len(errs), errors.Join(errs...), receivedAt)
		status.recordStored(len(changes), receivedAt)
		return true
	case ctx.Err() != nil:
		return false
	case errors.Is(err, core.ErrInvalidChange), errors.Is(err, store.ErrNotFound):
		logger.WarnContext(ctx, "change rejected, message skipped", "err", err)
		status.recordFailure(len(errs)+len(changes), err, receivedAt)
		return true
	case retried:
		logger.ErrorContext(ctx, "store failed, message left for redelivery", "err", err)
		status.recordFailure(0, err, receivedAt)
		return false
	default:
		logger.ErrorContext(ctx, "store failed, readings lost until the next poll", "err", err)
		status.recordFailure(len(errs)+len(changes), err, receivedAt)
		return false
	}
}

// write stores changes; for an Each source it first creates the missing entities and leaves out,
// as skipped, the changes their entity cannot take, so one bad element never drops the others.
func write(ctx context.Context, cfg Config, changes []core.Change) ([]core.Change, []error, error) {
	if !cfg.createEntities {
		return changes, nil, appendThenApply(ctx, cfg, changes)
	}
	kept, skipped, err := prepareEntities(ctx, cfg, changes)
	if err != nil {
		return nil, skipped, err
	}
	if len(kept) == 0 {
		return nil, skipped, fmt.Errorf("%w: no reading the entities can take", core.ErrInvalidChange)
	}
	return kept, skipped, appendThenApply(ctx, cfg, kept)
}

func prepareEntities(ctx context.Context, cfg Config, changes []core.Change) ([]core.Change, []error, error) {
	known := make(map[core.EntityID]core.Entity)
	var kept []core.Change
	var skipped []error
	for _, c := range changes {
		entity, ok := known[c.EntityID]
		if !ok {
			var err error
			if entity, err = getOrCreate(ctx, cfg, c.EntityID); err != nil {
				return nil, skipped, err
			}
			known[c.EntityID] = entity
		}
		if err := core.ValidateChangeName(entity, c.Name); err != nil {
			skipped = append(skipped, fmt.Errorf("%w: %s.%s: %w", ErrInvalidPayload, c.EntityID, c.Name, err))
			continue
		}
		kept = append(kept, c)
	}
	return kept, skipped, nil
}

// getOrCreate has its own timeout, since a payload can name too many entities for one.
func getOrCreate(ctx context.Context, cfg Config, id core.EntityID) (core.Entity, error) {
	ctx, cancel := context.WithTimeout(ctx, cfg.ApplyTimeout)
	defer cancel()
	entity, err := cfg.Store.Get(ctx, id)
	if !errors.Is(err, store.ErrNotFound) {
		if err != nil {
			return core.Entity{}, fmt.Errorf("read entity %s: %w", id, err)
		}
		return entity, nil
	}
	entity = core.Entity{ID: id}
	if err := cfg.Store.Create(ctx, entity); err != nil && !errors.Is(err, store.ErrAlreadyExists) {
		return core.Entity{}, fmt.Errorf("create entity %s: %w", id, err)
	}
	return entity, nil
}

func appendThenApply(ctx context.Context, cfg Config, changes []core.Change) error {
	ctx, cancel := context.WithTimeout(ctx, cfg.ApplyTimeout)
	defer cancel()
	if err := cfg.History.Append(ctx, changes); err != nil {
		return fmt.Errorf("append to history: %w", err)
	}
	if err := cfg.Store.Apply(ctx, changes); err != nil {
		return fmt.Errorf("apply: %w", err)
	}
	return nil
}
