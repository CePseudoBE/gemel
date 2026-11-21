package ingest

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

// minPushTokenLen keeps push tokens long enough that guessing a random one is not practical.
const minPushTokenLen = 16

// PushSource is one input that senders POST to, with the bearer token they must present.
type PushSource struct {
	Token  string
	Source Source
}

// PushConfig holds what NewPushHandler needs to store pushed payloads.
type PushConfig struct {
	// Sources maps each name in the /ingest/{source} path to its push source.
	Sources map[string]PushSource
	Store   store.EntityStore
	History store.HistoryStore
	Now     func() time.Time
	Logger  *slog.Logger
	// ApplyTimeout bounds the history and store writes of each payload; zero means 5 seconds.
	ApplyTimeout time.Duration
}

// ValidatePushToken reports a token that is too short or holds spaces or control characters.
func ValidatePushToken(token string) error {
	if len(token) < minPushTokenLen || strings.ContainsFunc(token, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return fmt.Errorf("%w: push token must be at least %d characters without spaces", ErrInvalidConfig, minPushTokenLen)
	}
	return nil
}

func (cfg PushConfig) validate() error {
	switch {
	case len(cfg.Sources) == 0:
		return fmt.Errorf("%w: no push sources", ErrInvalidConfig)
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
	for name, source := range cfg.Sources {
		if err := errors.Join(ValidatePushToken(source.Token), source.Source.Validate()); err != nil {
			return fmt.Errorf("push source %q: %w", name, err)
		}
	}
	return nil
}

type pushHandler struct {
	cfg PushConfig
	// tokens holds hashes so that comparing them takes the same time whatever the token length.
	tokens map[string][sha256.Size]byte
}

// NewPushHandler returns the handler of POST /ingest/{source}; the path value "source" names the push source.
func NewPushHandler(cfg PushConfig) (http.Handler, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if cfg.ApplyTimeout == 0 {
		cfg.ApplyTimeout = defaultApplyTimeout
	}
	tokens := make(map[string][sha256.Size]byte, len(cfg.Sources))
	for name, source := range cfg.Sources {
		tokens[name] = sha256.Sum256([]byte(source.Token))
	}
	return &pushHandler{cfg: cfg, tokens: tokens}, nil
}

func (h *pushHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("source")
	source, ok := h.authorize(name, r.Header.Get("Authorization"))
	if !ok {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	logger := h.cfg.Logger.With("source", name)
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		http.Error(w, "content type must be application/json", http.StatusUnsupportedMediaType)
		return
	}
	payload, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPayloadBytes))
	if err != nil {
		if maxErr := (*http.MaxBytesError)(nil); errors.As(err, &maxErr) {
			http.Error(w, fmt.Sprintf("body larger than %d bytes", maxPayloadBytes), http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "cannot read body", http.StatusBadRequest)
		return
	}
	changes, errs := source.Changes(payload, h.cfg.Now())
	for _, err := range errs {
		logger.WarnContext(r.Context(), "invalid reading skipped", "err", err)
	}
	if len(changes) == 0 {
		http.Error(w, "no valid reading in the payload", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), h.cfg.ApplyTimeout)
	defer cancel()
	writes := Config{Store: h.cfg.Store, History: h.cfg.History}
	switch err := appendThenApply(ctx, writes, changes); {
	case err == nil:
		w.WriteHeader(http.StatusAccepted)
	case errors.Is(err, core.ErrInvalidChange), errors.Is(err, store.ErrNotFound):
		logger.WarnContext(r.Context(), "change rejected, payload skipped", "err", err)
		http.Error(w, "the store rejected a reading", http.StatusBadRequest)
	default:
		logger.ErrorContext(r.Context(), "store failed, sender asked to retry", "err", err)
		http.Error(w, "store unavailable, retry later", http.StatusServiceUnavailable)
	}
}

// authorize gives an unknown source and a wrong token the same answer, so neither can be probed.
func (h *pushHandler) authorize(name, header string) (Source, bool) {
	scheme, token, found := strings.Cut(header, " ")
	ok := found && strings.EqualFold(scheme, "Bearer")
	got := sha256.Sum256([]byte(token))
	want, known := h.tokens[name]
	if subtle.ConstantTimeCompare(got[:], want[:]) != 1 || !ok || !known {
		return Source{}, false
	}
	return h.cfg.Sources[name].Source, true
}
