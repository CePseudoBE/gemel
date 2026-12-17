package ingest

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

// PushSource is one input that senders POST to, with the bearer token they must present.
type PushSource struct {
	Token  string
	Source Source
	// Status is updated after each push; nil means not tracked.
	Status *Status
}

// PushConfig holds what NewPushHandler needs to store pushed payloads.
type PushConfig struct {
	// Sources maps each name in the /ingest/{source} path to its push source.
	Sources map[string]PushSource
	Store   store.EntityStore
	History store.HistoryStore
	Now     func() time.Time
	Logger  *slog.Logger
	// ApplyTimeout bounds the history and store writes of each payload, and apart from them each entity lookup; zero means 5 seconds.
	ApplyTimeout time.Duration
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
		if err := errors.Join(ValidateToken(source.Token), source.Source.Validate()); err != nil {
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
	push, ok := h.authorize(name, r.Header.Get("Authorization"))
	if !ok {
		refuse(w)
		return
	}
	logger := h.cfg.Logger.With("source", name)
	receivedAt := h.cfg.Now()
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		push.Status.recordFailure(1, errors.New("content type is not application/json"), receivedAt)
		http.Error(w, "content type must be application/json", http.StatusUnsupportedMediaType)
		return
	}
	payload, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPayloadBytes))
	if err != nil {
		if maxErr := (*http.MaxBytesError)(nil); errors.As(err, &maxErr) {
			push.Status.recordFailure(1, fmt.Errorf("body larger than %d bytes", maxPayloadBytes), receivedAt)
			http.Error(w, fmt.Sprintf("body larger than %d bytes", maxPayloadBytes), http.StatusRequestEntityTooLarge)
			return
		}
		push.Status.recordFailure(1, errors.New("cannot read body"), receivedAt)
		http.Error(w, "cannot read body", http.StatusBadRequest)
		return
	}
	changes, errs := push.Source.Changes(payload, receivedAt)
	for _, err := range errs {
		logger.WarnContext(r.Context(), "invalid reading skipped", "err", err)
	}
	if len(changes) == 0 {
		push.Status.recordFailure(len(errs), errors.Join(errs...), receivedAt)
		http.Error(w, "no valid reading in the payload", http.StatusBadRequest)
		return
	}
	writes := Config{Store: h.cfg.Store, History: h.cfg.History, ApplyTimeout: h.cfg.ApplyTimeout, createEntities: push.Source.Each != nil}
	changes, skipped, err := write(r.Context(), writes, changes)
	// Finding a thousand entities can outlast the server's write timeout, and the sender would never learn that they are stored.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(answerTimeout))
	for _, err := range skipped {
		logger.WarnContext(r.Context(), "invalid reading skipped", "err", err)
	}
	errs = append(errs, skipped...)
	switch {
	case err == nil:
		push.Status.recordFailure(len(errs), errors.Join(errs...), receivedAt)
		push.Status.recordStored(len(changes), receivedAt)
		w.WriteHeader(http.StatusAccepted)
	case errors.Is(err, core.ErrInvalidChange), errors.Is(err, store.ErrNotFound):
		logger.WarnContext(r.Context(), "change rejected, payload skipped", "err", err)
		push.Status.recordFailure(len(errs)+len(changes), err, receivedAt)
		http.Error(w, "the store rejected a reading", http.StatusBadRequest)
	default:
		logger.ErrorContext(r.Context(), "store failed, sender asked to retry", "err", err)
		push.Status.recordFailure(0, err, receivedAt)
		http.Error(w, "store unavailable, retry later", http.StatusServiceUnavailable)
	}
}

// authorize gives an unknown source and a wrong token the same answer, so neither can be probed.
func (h *pushHandler) authorize(name, header string) (PushSource, bool) {
	want, known := h.tokens[name]
	if !bearerMatches(header, want) || !known {
		return PushSource{}, false
	}
	return h.cfg.Sources[name], true
}
