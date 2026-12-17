package ingest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/CePseudoBE/gemel/store"
)

const (
	// MinPullInterval keeps a misconfigured source from hammering a public API.
	MinPullInterval    = 10 * time.Second
	maxPullInterval    = 24 * time.Hour
	defaultPullTimeout = 10 * time.Second
	maxPullBytes       = 1 << 20
	maxPullRedirects   = 3
	// headerNameChars are the RFC 9110 token characters.
	headerNameChars = "!#$%&'*+-.^_`|~0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
)

// PullConfig holds what Poll needs to feed one HTTP API into a store.
type PullConfig struct {
	// Name identifies the source in logs, since the URL may hold a key and is never logged.
	Name    string
	URL     string
	Headers http.Header
	// Interval is the time between the end of one poll and the start of the next.
	Interval time.Duration
	// Timeout bounds each request; zero means 10 seconds.
	Timeout time.Duration
	Source  Source
	Store   store.EntityStore
	History store.HistoryStore
	Now     func() time.Time
	// After waits between polls; nil means time.After.
	After  func(d time.Duration) <-chan time.Time
	Logger *slog.Logger
	// ApplyTimeout bounds the history and store writes of each response, and apart from them each entity lookup; zero means 5 seconds.
	ApplyTimeout time.Duration
	// Status is updated after each poll; nil means not tracked.
	Status *Status
}

// ValidatePull reports a pull target that Poll would refuse, wrapping ErrInvalidConfig.
func ValidatePull(rawURL string, interval, timeout time.Duration, headers http.Header) error {
	target, err := url.Parse(rawURL)
	switch {
	case err != nil, target.Scheme != "http" && target.Scheme != "https", target.Hostname() == "":
		return fmt.Errorf("%w: pull URL must be an absolute http or https URL", ErrInvalidConfig)
	case target.User != nil:
		return fmt.Errorf("%w: pull URL must not hold credentials; use a header", ErrInvalidConfig)
	case interval < MinPullInterval || interval > maxPullInterval:
		return fmt.Errorf("%w: pull interval must be between %s and %s", ErrInvalidConfig, MinPullInterval, maxPullInterval)
	case timeout < 0 || timeout > interval:
		return fmt.Errorf("%w: pull timeout must be between 0 and the interval", ErrInvalidConfig)
	}
	return ValidateHeaders(headers)
}

func (cfg PullConfig) validate() error {
	if err := ValidatePull(cfg.URL, cfg.Interval, cfg.Timeout, cfg.Headers); err != nil {
		return err
	}
	switch {
	case cfg.Name == "":
		return fmt.Errorf("%w: pull source with no name", ErrInvalidConfig)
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
	return cfg.Source.Validate()
}

// ValidateHeaders reports a header name that is not an HTTP token or a value with a control character.
func ValidateHeaders(headers http.Header) error {
	for name, values := range headers {
		if name == "" || strings.ContainsFunc(name, func(r rune) bool { return !strings.ContainsRune(headerNameChars, r) }) {
			return fmt.Errorf("%w: header name %q is not an HTTP token", ErrInvalidConfig, name)
		}
		if http.CanonicalHeaderKey(name) == "Host" {
			return fmt.Errorf("%w: the Host header comes from the URL", ErrInvalidConfig)
		}
		for _, value := range values {
			if strings.ContainsFunc(value, func(r rune) bool { return r < ' ' && r != '\t' || r == 0x7f }) {
				return fmt.Errorf("%w: header %q has a control character", ErrInvalidConfig, name)
			}
		}
	}
	return nil
}

// Poll fetches cfg.URL at once and then after every Interval, storing the readings of each response, until ctx is cancelled.
func Poll(ctx context.Context, cfg PullConfig) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = defaultPullTimeout
	}
	if cfg.ApplyTimeout == 0 {
		cfg.ApplyTimeout = defaultApplyTimeout
	}
	if cfg.After == nil {
		cfg.After = time.After
	}
	client := &http.Client{Timeout: cfg.Timeout, CheckRedirect: checkRedirect}
	logger := cfg.Logger.With("source", cfg.Name)
	writes := Config{
		Store: cfg.Store, History: cfg.History, Now: cfg.Now, Logger: logger, ApplyTimeout: cfg.ApplyTimeout,
		createEntities: cfg.Source.Each != nil,
	}
	for {
		if payload, err := fetch(ctx, client, cfg); err != nil {
			if ctx.Err() == nil {
				logger.WarnContext(ctx, "pull failed, next poll still scheduled", "err", err)
				cfg.Status.recordFailure(0, err, cfg.Now())
			}
		} else {
			handle(ctx, writes, logger, cfg.Status, false, payload, cfg.Source.Changes)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-cfg.After(cfg.Interval):
		}
	}
}

// checkRedirect keeps configured headers, which may hold keys, on the configured host and off plain HTTP.
func checkRedirect(req *http.Request, via []*http.Request) error {
	first := via[0].URL
	switch {
	case len(via) > maxPullRedirects:
		return fmt.Errorf("more than %d redirects", maxPullRedirects)
	case req.URL.Host != first.Host:
		return errors.New("redirect to another host")
	case first.Scheme == "https" && req.URL.Scheme != "https":
		return errors.New("redirect from https to plain http")
	}
	return nil
}

// fetch keeps the URL path and query, where keys usually go, out of its errors; the host may still appear.
func fetch(ctx context.Context, client *http.Client, cfg PullConfig) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.URL, http.NoBody)
	if err != nil {
		return nil, errors.New("build request")
	}
	for name, values := range cfg.Headers {
		req.Header[http.CanonicalHeaderKey(name)] = values
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		if urlErr := (*url.Error)(nil); errors.As(err, &urlErr) {
			return nil, urlErr.Err
		}
		return nil, errors.New("request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" && !strings.HasSuffix(mediaType, "+json") {
		return nil, errors.New("content type is not JSON")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPullBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	if len(body) > maxPullBytes {
		return nil, fmt.Errorf("body larger than %d bytes", maxPullBytes)
	}
	return body, nil
}
