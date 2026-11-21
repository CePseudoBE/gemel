package ingest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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
	// subscriptionRefused is the MQTT 3.1.1 SUBACK failure code, which paho reports without an error.
	subscriptionRefused = 0x80
)

// ErrInvalidConfig reports a Config with a missing or invalid field.
var ErrInvalidConfig = errors.New("invalid ingest config")

// Config holds what Run needs to feed MQTT readings into a store.
type Config struct {
	BrokerURL string
	// Mappings maps each exact MQTT topic to the mapping of its payloads.
	Mappings map[string]Mapping
	// Sources maps each exact MQTT topic to the source of its payloads; a topic is in Mappings or Sources, not both.
	Sources map[string]Source
	Store   store.EntityStore
	// History receives each reading before Store, so a redelivered message never leaves a current value without its history.
	History store.HistoryStore
	Now     func() time.Time
	Logger  *slog.Logger
	// ApplyTimeout bounds the history and store writes of each reading; zero means 5 seconds.
	ApplyTimeout time.Duration
}

func (cfg Config) validate() error {
	switch {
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

const maxTopicBytes = 65535

// ValidateTopic reports a topic that is not one exact MQTT topic, wrapping ErrInvalidConfig.
func ValidateTopic(topic string) error {
	switch {
	case topic == "" || len(topic) > maxTopicBytes:
		return fmt.Errorf("%w: topic must be 1 to %d bytes", ErrInvalidConfig, maxTopicBytes)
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
	options := mqtt.NewClientOptions().
		AddBroker(cfg.BrokerURL).
		SetCleanSession(true).
		SetAutoReconnect(true).
		SetConnectTimeout(connectTimeout).
		SetOnConnectHandler(func(client mqtt.Client) { subscribe(ctx, client, cfg) })
	client := mqtt.NewClient(options)
	token := client.Connect()
	select {
	case <-token.Done():
	case <-ctx.Done():
		client.Disconnect(disconnectQuiesceMillis)
		return nil
	}
	if err := token.Error(); err != nil {
		return fmt.Errorf("connect to MQTT broker %s: %w", cfg.BrokerURL, err)
	}
	<-ctx.Done()
	client.Disconnect(disconnectQuiesceMillis)
	return nil
}

// subscribe runs on every connection because a clean session drops subscriptions on reconnect.
func subscribe(ctx context.Context, client mqtt.Client, cfg Config) {
	for topic, mapping := range cfg.Mappings {
		subscribeTopic(ctx, client, cfg, topic, func(payload []byte, receivedAt time.Time) ([]core.Change, []error) {
			change, err := mapping.Change(payload, receivedAt)
			if err != nil {
				return nil, []error{err}
			}
			return []core.Change{change}, nil
		})
	}
	for topic, source := range cfg.Sources {
		subscribeTopic(ctx, client, cfg, topic, source.Changes)
	}
}

type parseFunc func(payload []byte, receivedAt time.Time) ([]core.Change, []error)

func subscribeTopic(ctx context.Context, client mqtt.Client, cfg Config, topic string, parse parseFunc) {
	token := client.Subscribe(topic, 1, func(_ mqtt.Client, message mqtt.Message) {
		handle(ctx, cfg, topic, message.Payload(), parse)
	})
	token.Wait()
	if err := token.Error(); err != nil {
		cfg.Logger.ErrorContext(ctx, "subscribe failed", "topic", topic, "err", err)
		return
	}
	if result, ok := token.(*mqtt.SubscribeToken); ok && result.Result()[topic] == subscriptionRefused {
		cfg.Logger.ErrorContext(ctx, "subscription refused by the broker", "topic", topic)
	}
}

func handle(ctx context.Context, cfg Config, topic string, payload []byte, parse parseFunc) {
	if ctx.Err() != nil {
		return
	}
	logger := cfg.Logger.With("topic", topic)
	if len(payload) > maxPayloadBytes {
		logger.WarnContext(ctx, "payload too large, message skipped", "bytes", len(payload))
		return
	}
	changes, errs := parse(payload, cfg.Now())
	if len(changes) == 0 {
		logger.WarnContext(ctx, "invalid payload, message skipped", "err", errors.Join(errs...))
		return
	}
	for _, err := range errs {
		logger.WarnContext(ctx, "invalid reading skipped", "err", err)
	}
	applyCtx, cancel := context.WithTimeout(ctx, cfg.ApplyTimeout)
	defer cancel()
	err := appendThenApply(applyCtx, cfg, changes)
	switch {
	case err == nil, ctx.Err() != nil:
	case errors.Is(err, core.ErrInvalidChange), errors.Is(err, store.ErrNotFound):
		logger.WarnContext(ctx, "change rejected, message skipped", "err", err)
	default:
		logger.ErrorContext(ctx, "store failed, message dropped", "err", err)
	}
}

func appendThenApply(ctx context.Context, cfg Config, changes []core.Change) error {
	if err := cfg.History.Append(ctx, changes); err != nil {
		return fmt.Errorf("append to history: %w", err)
	}
	if err := cfg.Store.Apply(ctx, changes); err != nil {
		return fmt.Errorf("apply: %w", err)
	}
	return nil
}
