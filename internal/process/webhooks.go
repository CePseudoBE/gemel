package process

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/CePseudoBE/gemel/bus"
	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

const (
	webhookTimeout = 10 * time.Second
	storeTimeout   = 5 * time.Second
	// webhookQueue is how many notifications wait for one endpoint before the oldest are dropped.
	webhookQueue = 1000
)

// WebhookConfig holds what Webhooks needs; every field but Transport is required.
type WebhookConfig struct {
	Store  store.SubscriptionStore
	Events bus.EventBus
	// Render turns an entity into its JSON form.
	Render func(core.Entity) map[string]any
	Now    func() time.Time
	Logger *slog.Logger
	// Transport is http.DefaultTransport when nil.
	Transport http.RoundTripper
}

// Webhooks keeps subscriptions and calls their endpoints, each from its own goroutine so that a slow one delays no other.
type Webhooks struct {
	cfg    WebhookConfig
	client *http.Client

	mu sync.Mutex
	// listen starts the calls for one subscription, under the context given to StartWebhooks.
	listen  func(core.Subscription) error
	stops   map[core.EntityID]context.CancelFunc
	running sync.WaitGroup
}

// StartWebhooks listens at once for every stored subscription, until ctx is done.
func StartWebhooks(ctx context.Context, cfg WebhookConfig) (*Webhooks, error) {
	subscriptions, err := cfg.Store.ListSubscriptions(ctx)
	if err != nil {
		return nil, fmt.Errorf("start webhooks: %w", err)
	}
	w := &Webhooks{
		cfg: cfg,
		client: &http.Client{
			Transport: cfg.Transport,
			Timeout:   webhookTimeout,
			// Following a redirect would send the data to an address that nobody subscribed.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		stops: make(map[core.EntityID]context.CancelFunc),
	}
	w.listen = func(s core.Subscription) error { return w.start(ctx, s) }
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, s := range subscriptions {
		if err := w.listen(s); err != nil {
			return nil, err
		}
	}
	return w, nil
}

// Wait returns once the context of StartWebhooks is done and the last call has ended.
func (w *Webhooks) Wait(ctx context.Context) {
	<-ctx.Done()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.running.Wait()
}

// start needs w.mu.
func (w *Webhooks) start(ctx context.Context, s core.Subscription) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("start subscription %s: %w", s.ID, err)
	}
	ctx, stop := context.WithCancel(ctx)
	logger := w.cfg.Logger.With("subscription", s.ID.String())
	// Only matching changes wait for a slow endpoint, so that the rest of the twin cannot push them out.
	queue := make(chan []map[string]any, webhookQueue)
	run, err := bus.Listen(ctx, w.cfg.Events,
		func(ctx context.Context, event bus.Event) {
			if data := w.matching(s, event.Changes); len(data) > 0 {
				enqueue(ctx, logger, queue, data)
			}
		},
		func(ctx context.Context) { logger.ErrorContext(ctx, "webhook is too slow and missed changes") })
	if err != nil {
		stop()
		return fmt.Errorf("start subscription %s: %w", s.ID, err)
	}
	w.stops[s.ID] = stop
	w.running.Go(func() {
		defer close(queue)
		if err := run(); err != nil {
			logger.ErrorContext(ctx, "webhook stopped", "err", err)
		}
	})
	w.running.Go(func() {
		for data := range queue {
			if ctx.Err() != nil {
				return
			}
			w.notify(ctx, logger, s, data)
		}
	})
	return nil
}

// enqueue drops the oldest notification of a full queue, since the newest values matter most; it must be the only sender.
func enqueue(ctx context.Context, logger *slog.Logger, queue chan []map[string]any, data []map[string]any) {
	select {
	case queue <- data:
		return
	default:
	}
	select {
	case <-queue:
		logger.WarnContext(ctx, "webhook is too slow: dropped its oldest notification")
	default:
	}
	queue <- data
}

// Create stores s and starts calling its endpoint.
func (w *Webhooks) Create(ctx context.Context, s core.Subscription) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.stops) >= core.MaxSubscriptions {
		return core.ErrTooManySubscriptions
	}
	// A sender who leaves during the write must not separate what is stored from what is called.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancel()
	if err := w.cfg.Store.CreateSubscription(ctx, s); err != nil {
		return err
	}
	if err := w.listen(s); err != nil {
		return err
	}
	w.cfg.Logger.InfoContext(ctx, "webhook created", "subscription", s.ID.String(), "host", hostOf(s.Endpoint))
	return nil
}

// Delete forgets the subscription with id, also in the middle of a call.
func (w *Webhooks) Delete(ctx context.Context, id core.EntityID) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancel()
	err := w.cfg.Store.DeleteSubscription(ctx, id)
	// A delete that was stored but answered with an error is missing on the next try, which must still stop the calls.
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if stop, ok := w.stops[id]; ok {
		stop()
		delete(w.stops, id)
		w.cfg.Logger.InfoContext(ctx, "webhook deleted", "subscription", id.String())
	}
	return err
}

// List returns every subscription, ordered by ID.
func (w *Webhooks) List(ctx context.Context) ([]core.Subscription, error) {
	return w.cfg.Store.ListSubscriptions(ctx)
}

func (w *Webhooks) notify(ctx context.Context, logger *slog.Logger, s core.Subscription, data []map[string]any) {
	body, err := json.Marshal(map[string]any{
		"id":             "urn:ngsi-ld:Notification:" + rand.Text(),
		"type":           "Notification",
		"subscriptionId": s.ID,
		"notifiedAt":     w.cfg.Now().UTC().Format(time.RFC3339Nano),
		"data":           data,
	})
	if err != nil {
		logger.ErrorContext(ctx, "encode notification", "err", err)
		return
	}
	for _, pause := range []time.Duration{time.Second, 5 * time.Second, 0} {
		retry, err := w.call(ctx, s.Endpoint, body)
		if err == nil || ctx.Err() != nil {
			return
		}
		if !retry || pause == 0 {
			logger.WarnContext(ctx, "notification not delivered", "err", err)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
	}
}

// matching returns the entities that s asks for, each with its changed properties only.
func (w *Webhooks) matching(s core.Subscription, changes []core.Change) []map[string]any {
	changed := make(map[core.EntityID]core.Entity)
	var order []core.EntityID
	for _, c := range changes {
		if !s.Matches(c) {
			continue
		}
		e, ok := changed[c.EntityID]
		if !ok {
			e.ID = c.EntityID
			order = append(order, c.EntityID)
		}
		// Stored changes are valid, and Apply keeps the newest when a batch holds one property twice.
		if applied, err := core.Apply(e, c); err == nil {
			e = applied
		}
		changed[c.EntityID] = e
	}
	data := make([]map[string]any, 0, len(order))
	for _, id := range order {
		data = append(data, w.cfg.Render(changed[id]))
	}
	return data
}

// call reports whether another try could succeed, and keeps the path and query of the endpoint out of its errors.
func (w *Webhooks) call(ctx context.Context, endpoint string, body []byte) (retry bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return false, errors.New("build request")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := w.client.Do(req)
	if err != nil {
		return true, withoutEndpoint(err)
	}
	defer resp.Body.Close()
	// Reading a short answer to its end lets the connection serve the next call.
	_, _ = io.CopyN(io.Discard, resp.Body, 64<<10)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests, fmt.Errorf("status %d", resp.StatusCode)
	}
	return false, nil
}

// hostOf leaves out the path and query of an endpoint, which often hold a secret.
func hostOf(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	return u.Host
}

// withoutEndpoint keeps only errors made on this side, since others quote what the server sent, such as the path it was called on.
func withoutEndpoint(err error) error {
	if certErr, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return certErr
	}
	// url.Error is a net.Error itself and holds the whole URL.
	if urlErr, ok := errors.AsType[*url.Error](err); ok {
		err = urlErr.Err
	}
	if netErr, ok := errors.AsType[net.Error](err); ok {
		return netErr
	}
	return errors.New("no valid HTTP answer")
}
