package ingest_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/ingest"
	"github.com/CePseudoBE/gemel/store"
)

const (
	testTopic       = "sensors/k205/temperature"
	testDeadline    = 10 * time.Second
	reconnectWindow = 20 * time.Second
	maxPayloadBytes = 64 * 1024
)

var fixedNow = time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

func poll(t *testing.T, deadline time.Duration, what string, cond func() bool) {
	t.Helper()
	timeout := time.After(deadline)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for !cond() {
		select {
		case <-timeout:
			t.Fatalf("timed out after %s waiting for %s", deadline, what)
		case <-ticker.C:
		}
	}
}

type denySubscribe struct{ auth.AllowHook }

func (*denySubscribe) OnACLCheck(_ *mqtt.Client, _ string, write bool) bool { return write }

func startBroker(t *testing.T) (*mqtt.Server, string) {
	t.Helper()
	return startBrokerWithHook(t, new(auth.AllowHook))
}

func startBrokerWithHook(t *testing.T, hook mqtt.Hook) (*mqtt.Server, string) {
	t.Helper()
	srv := mqtt.New(&mqtt.Options{
		InlineClient: true,
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err := srv.AddHook(hook, nil); err != nil {
		t.Fatal(err)
	}
	listener := listeners.NewTCP(listeners.Config{ID: "tcp", Address: "127.0.0.1:0"})
	if err := srv.AddListener(listener); err != nil {
		t.Fatal(err)
	}
	if err := srv.Serve(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv, "tcp://" + listener.Address()
}

func subscriberCount(srv *mqtt.Server, topic string) int {
	return len(srv.Topics.Subscribers(topic).Subscriptions)
}

func waitSubscribed(t *testing.T, srv *mqtt.Server, topic string) {
	t.Helper()
	poll(t, testDeadline, "a subscriber on "+topic, func() bool { return subscriberCount(srv, topic) > 0 })
}

func publish(t *testing.T, srv *mqtt.Server, topic string, payload string) {
	t.Helper()
	if err := srv.Publish(topic, []byte(payload), false, 1); err != nil {
		t.Fatalf("Publish: %v", err)
	}
}

// errBlockUntilDone makes the fake store hang like a stuck database until its ctx is done.
var errBlockUntilDone = errors.New("block until ctx is done")

// callLog records the order of store calls across the entity and history fakes.
type callLog struct {
	mu    sync.Mutex
	calls []string
}

func (l *callLog) add(call string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, call)
}

func (l *callLog) get() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.calls)
}

type fakeHistory struct {
	mu    sync.Mutex
	calls int
	errs  []error
	log   *callLog
}

func (f *fakeHistory) Append(_ context.Context, changes []core.Change) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.log != nil {
		f.log.add(fmt.Sprintf("append %d", len(changes)))
	}
	if len(f.errs) == 0 {
		return nil
	}
	err := f.errs[0]
	f.errs = f.errs[1:]
	return err
}

func (f *fakeHistory) Range(context.Context, core.EntityID, string, time.Time, time.Time, int) ([]store.Point, error) {
	return nil, errors.New("not used")
}

func (f *fakeHistory) Hourly(context.Context, core.EntityID, string, time.Time, time.Time) ([]core.HourlyBucket, error) {
	return nil, errors.New("not used")
}

func (f *fakeHistory) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakeStore struct {
	mu      sync.Mutex
	calls   int
	errs    []error
	applied chan []core.Change
	log     *callLog
}

func newFakeStore(errs ...error) *fakeStore {
	return &fakeStore{errs: errs, applied: make(chan []core.Change, 16)}
}

func (f *fakeStore) Get(context.Context, core.EntityID) (core.Entity, error) {
	return core.Entity{}, errors.New("not used")
}

func (f *fakeStore) Create(context.Context, core.Entity) error {
	return errors.New("not used")
}

func (f *fakeStore) Apply(ctx context.Context, changes []core.Change) error {
	f.mu.Lock()
	f.calls++
	if f.log != nil {
		f.log.add(fmt.Sprintf("apply %d", len(changes)))
	}
	var err error
	if len(f.errs) > 0 {
		err, f.errs = f.errs[0], f.errs[1:]
	}
	f.mu.Unlock()
	f.applied <- changes
	if errors.Is(err, errBlockUntilDone) {
		<-ctx.Done()
		return ctx.Err()
	}
	return err
}

func (f *fakeStore) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeStore) next(t *testing.T) core.Change {
	t.Helper()
	select {
	case changes := <-f.applied:
		if len(changes) != 1 {
			t.Fatalf("Apply received %d changes, want 1", len(changes))
		}
		return changes[0]
	case <-time.After(testDeadline):
		t.Fatal("timed out waiting for Apply")
		return core.Change{}
	}
}

type logRecord struct {
	level slog.Level
	msg   string
	attrs map[string]string
}

type recorder struct {
	mu      *sync.Mutex
	records *[]logRecord
	attrs   map[string]string
}

func newRecorder() *recorder {
	return &recorder{mu: new(sync.Mutex), records: new([]logRecord)}
}

func (r *recorder) Enabled(context.Context, slog.Level) bool { return true }

func (r *recorder) Handle(_ context.Context, rec slog.Record) error {
	attrs := map[string]string{}
	for k, v := range r.attrs {
		attrs[k] = v
	}
	rec.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.String()
		return true
	})
	r.mu.Lock()
	defer r.mu.Unlock()
	*r.records = append(*r.records, logRecord{level: rec.Level, msg: rec.Message, attrs: attrs})
	return nil
}

func (r *recorder) WithAttrs(as []slog.Attr) slog.Handler {
	merged := map[string]string{}
	for k, v := range r.attrs {
		merged[k] = v
	}
	for _, a := range as {
		merged[a.Key] = a.Value.String()
	}
	return &recorder{mu: r.mu, records: r.records, attrs: merged}
}

func (r *recorder) WithGroup(string) slog.Handler { return r }

func (r *recorder) hasLevel(level slog.Level) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rec := range *r.records {
		if rec.level == level {
			return true
		}
	}
	return false
}

func (r *recorder) all() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var b strings.Builder
	for _, rec := range *r.records {
		fmt.Fprintf(&b, "%s %v\n", rec.msg, rec.attrs)
	}
	return b.String()
}

func (r *recorder) hasMessage(level slog.Level, msg string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rec := range *r.records {
		if rec.level == level && rec.msg == msg {
			return true
		}
	}
	return false
}

func (r *recorder) has(level slog.Level, topic string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rec := range *r.records {
		if rec.level == level && rec.attrs["topic"] == topic {
			return true
		}
	}
	return false
}

func (r *recorder) hasErrContaining(level slog.Level, text string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rec := range *r.records {
		if rec.level == level && strings.Contains(rec.attrs["err"], text) {
			return true
		}
	}
	return false
}

func (r *recorder) waitFor(t *testing.T, level slog.Level, topic string) {
	t.Helper()
	poll(t, testDeadline, fmt.Sprintf("a %s log record with topic %q", level, topic), func() bool { return r.has(level, topic) })
}

func testConfig(brokerURL string, st store.EntityStore, logger *slog.Logger, room core.EntityID) ingest.Config {
	return ingest.Config{
		BrokerURL: brokerURL,
		ClientID:  "gemel-test",
		Mappings:  map[string]ingest.Mapping{testTopic: {EntityID: room, Property: "temperature", Unit: "celsius"}},
		Store:     st,
		History:   &fakeHistory{},
		Now:       func() time.Time { return fixedNow },
		Logger:    logger,
	}
}

func startRun(t *testing.T, cfg ingest.Config) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ingest.Run(ctx, cfg) }()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("Run() after cancel = %v, want nil", err)
				}
			case <-time.After(testDeadline):
				t.Error("Run did not return after ctx cancellation")
			}
		})
	}
	t.Cleanup(stop)
	return stop
}

type harness struct {
	srv     *mqtt.Server
	store   *fakeStore
	history *fakeHistory
	log     *recorder
	room    core.EntityID
}

func startHarness(t *testing.T, storeErrs ...error) *harness {
	t.Helper()
	srv, url := startBroker(t)
	h := &harness{
		srv:     srv,
		store:   newFakeStore(storeErrs...),
		history: &fakeHistory{},
		log:     newRecorder(),
		room:    mustParseID(t, "urn:ngsi-ld:Room:K2.05"),
	}
	cfg := testConfig(url, h.store, slog.New(h.log), h.room)
	cfg.History = h.history
	startRun(t, cfg)
	waitSubscribed(t, srv, testTopic)
	return h
}

func TestRunAppliesValidReading(t *testing.T) {
	h := startHarness(t)

	publish(t, h.srv, testTopic, `{"value": 21.5}`)

	got := h.store.next(t)
	if got.EntityID != h.room {
		t.Errorf("EntityID = %v, want %v", got.EntityID, h.room)
	}
	if got.Name != "temperature" {
		t.Errorf("Name = %q, want temperature", got.Name)
	}
	if value, ok := got.Property.Value.Number(); !ok || value != 21.5 {
		t.Errorf("Value = %v, want number 21.5", got.Property.Value)
	}
	if got.Property.Unit != "celsius" {
		t.Errorf("Unit = %q, want celsius", got.Property.Unit)
	}
	if !got.Property.ObservedAt.Equal(fixedNow) {
		t.Errorf("ObservedAt = %v, want %v", got.Property.ObservedAt, fixedNow)
	}
}

func TestRunSkipsUnusablePayloads(t *testing.T) {
	tests := []struct {
		name    string
		payload string
	}{
		{name: "malformed JSON", payload: `{"value": `},
		{name: "missing value", payload: `{"unit": "celsius"}`},
		{name: "one byte over 64 KiB", payload: `{"value": 1}` + strings.Repeat(" ", maxPayloadBytes+1-len(`{"value": 1}`))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := startHarness(t)

			publish(t, h.srv, testTopic, tt.payload)
			publish(t, h.srv, testTopic, `{"value": 2}`)

			got := h.store.next(t)
			if value, _ := got.Property.Value.Number(); value != 2 {
				t.Errorf("first applied value = %v, want 2 (the unusable payload must be skipped)", got.Property.Value)
			}
			h.log.waitFor(t, slog.LevelWarn, testTopic)
			if calls := h.store.callCount(); calls != 1 {
				t.Errorf("Apply calls = %d, want 1", calls)
			}
		})
	}
}

func TestRunAcceptsPayloadOf64KiB(t *testing.T) {
	h := startHarness(t)
	payload := `{"value": 7}` + strings.Repeat(" ", maxPayloadBytes-len(`{"value": 7}`))

	publish(t, h.srv, testTopic, payload)

	got := h.store.next(t)
	if value, _ := got.Property.Value.Number(); value != 7 {
		t.Errorf("Value = %v, want 7", got.Property.Value)
	}
}

func TestRunStoreErrors(t *testing.T) {
	tests := []struct {
		name      string
		storeErr  error
		wantLevel slog.Level
	}{
		{name: "invalid change", storeErr: fmt.Errorf("apply: %w", core.ErrEmptyName), wantLevel: slog.LevelWarn},
		{name: "not found", storeErr: fmt.Errorf("apply: %w", store.ErrNotFound), wantLevel: slog.LevelWarn},
		{name: "other error", storeErr: errors.New("disk on fire"), wantLevel: slog.LevelError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := startHarness(t, tt.storeErr)

			publish(t, h.srv, testTopic, `{"value": 1}`)
			publish(t, h.srv, testTopic, `{"value": 2}`)

			first := h.store.next(t)
			second := h.store.next(t)
			if value, _ := first.Property.Value.Number(); value != 1 {
				t.Errorf("first Apply value = %v, want 1", first.Property.Value)
			}
			if value, _ := second.Property.Value.Number(); value != 2 {
				t.Errorf("second Apply value = %v, want 2 (the failed change must not be retried)", second.Property.Value)
			}
			h.log.waitFor(t, tt.wantLevel, testTopic)
			if calls := h.store.callCount(); calls != 2 {
				t.Errorf("Apply calls = %d, want 2", calls)
			}
			if calls := h.history.callCount(); calls != 2 {
				t.Errorf("Append calls = %d, want 2 (history is written before Apply fails)", calls)
			}
			if tt.wantLevel == slog.LevelWarn && h.log.has(slog.LevelError, testTopic) {
				t.Error("logged at Error level, want Warn only")
			}
		})
	}
}

func TestRunResubscribesAfterReconnect(t *testing.T) {
	h := startHarness(t)
	publish(t, h.srv, testTopic, `{"value": 1}`)
	h.store.next(t)

	var dropped *mqtt.Client
	for _, cl := range h.srv.Clients.GetAll() {
		if !cl.Net.Inline {
			dropped = cl
		}
	}
	if dropped == nil {
		t.Fatal("no ingest client connected to the broker")
	}
	dropped.Stop(errors.New("dropped by the test"))
	// Forget the session's subscription so only a resubscribe on connect can bring messages back.
	h.srv.Topics.Unsubscribe(testTopic, dropped.ID)
	dropped.State.Subscriptions.Delete(testTopic)

	// Paho waits about 1s before its first reconnect attempt, then backs off.
	poll(t, reconnectWindow, "the client to resubscribe on a new connection", func() bool {
		for _, cl := range h.srv.Clients.GetAll() {
			if !cl.Net.Inline && cl != dropped && cl.StopCause() == nil {
				return subscriberCount(h.srv, testTopic) > 0
			}
		}
		return false
	})
	publish(t, h.srv, testTopic, `{"value": 2}`)

	// The drop can beat the first PUBACK, so the resumed session may redeliver value 1 first.
	got := h.store.next(t)
	if value, _ := got.Property.Value.Number(); value == 1 {
		got = h.store.next(t)
	}
	if value, _ := got.Property.Value.Number(); value != 2 {
		t.Errorf("Value after reconnect = %v, want 2", got.Property.Value)
	}
}

func TestRunUnreachableBroker(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	room := mustParseID(t, "urn:ngsi-ld:Room:K2.05")
	cfg := testConfig("tcp://plant:s3cret@"+addr, newFakeStore(), slog.New(newRecorder()), room)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- ingest.Run(ctx, cfg) }()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Run() = nil, want an error for an unreachable broker")
		}
		if strings.Contains(err.Error(), "s3cret") {
			t.Errorf("Run() = %v, want an error without the broker password", err)
		}
	case <-time.After(testDeadline):
		t.Fatal("Run did not return for an unreachable broker")
	}
}

func TestValidateBrokerURL(t *testing.T) {
	for _, valid := range []string{
		"tcp://localhost:1883", "tcp://localhost:1883/", "localhost:1883", ":1883", "ws://localhost/mqtt",
		"tcp://plant:ab%2Fcd@localhost:1883", "plant:secret@localhost:1883",
	} {
		if err := ingest.ValidateBrokerURL(valid); err != nil {
			t.Errorf("ValidateBrokerURL(%q) = %v, want nil", valid, err)
		}
	}
	for _, password := range []string{"ab%zz", "ab/cd", "12/cd", "12#cd", "12?cd"} {
		err := ingest.ValidateBrokerURL("tcp://plant:" + password + "@localhost:1883")
		if !errors.Is(err, ingest.ErrInvalidConfig) {
			t.Errorf("ValidateBrokerURL() with password %q = %v, want ErrInvalidConfig", password, err)
			continue
		}
		if strings.Contains(err.Error(), password) {
			t.Errorf("ValidateBrokerURL() = %v, want an error without the password", err)
		}
	}
}

func TestRunStopsOnContextCancel(t *testing.T) {
	srv, url := startBroker(t)
	room := mustParseID(t, "urn:ngsi-ld:Room:K2.05")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- ingest.Run(ctx, testConfig(url, newFakeStore(), slog.New(newRecorder()), room)) }()
	waitSubscribed(t, srv, testTopic)

	select {
	case err := <-done:
		t.Fatalf("Run returned %v before ctx was cancelled", err)
	default:
	}
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run() = %v, want nil", err)
		}
	case <-time.After(testDeadline):
		t.Fatal("Run did not return after ctx cancellation")
	}
	// The persistent session keeps the subscription, so check the connection itself.
	poll(t, testDeadline, "the client to disconnect from the broker", func() bool {
		for _, cl := range srv.Clients.GetAll() {
			if !cl.Net.Inline && cl.StopCause() == nil {
				return false
			}
		}
		return true
	})
}

func TestRunLogsRefusedSubscription(t *testing.T) {
	_, url := startBrokerWithHook(t, new(denySubscribe))
	log := newRecorder()
	startRun(t, testConfig(url, newFakeStore(), slog.New(log), mustParseID(t, "urn:ngsi-ld:Room:K2.05")))

	log.waitFor(t, slog.LevelError, testTopic)
}

func TestRunRejectsIncompleteConfig(t *testing.T) {
	complete := testConfig("tcp://127.0.0.1:1", newFakeStore(), slog.New(newRecorder()), mustParseID(t, "urn:ngsi-ld:Room:K2.05"))
	tests := []struct {
		name   string
		modify func(*ingest.Config)
	}{
		{name: "no mappings", modify: func(c *ingest.Config) { c.Mappings = nil }},
		{name: "wildcard mapping topic", modify: func(c *ingest.Config) {
			c.Mappings = map[string]ingest.Mapping{"sensors/#": c.Mappings[testTopic]}
		}},
		{name: "no store", modify: func(c *ingest.Config) { c.Store = nil }},
		{name: "no client ID", modify: func(c *ingest.Config) { c.ClientID = "" }},
		{name: "client ID that is not UTF-8", modify: func(c *ingest.Config) { c.ClientID = "gemel\xff" }},
		{name: "no history", modify: func(c *ingest.Config) { c.History = nil }},
		{name: "no clock", modify: func(c *ingest.Config) { c.Now = nil }},
		{name: "no logger", modify: func(c *ingest.Config) { c.Logger = nil }},
		{name: "negative apply timeout", modify: func(c *ingest.Config) { c.ApplyTimeout = -time.Second }},
		{name: "negative redelivery delay", modify: func(c *ingest.Config) { c.RedeliveryDelay = -time.Second }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := complete
			tt.modify(&cfg)
			if err := ingest.Run(t.Context(), cfg); !errors.Is(err, ingest.ErrInvalidConfig) {
				t.Errorf("Run() = %v, want ErrInvalidConfig", err)
			}
		})
	}
}

func TestRunApplyTimeoutUnblocksTheNextMessage(t *testing.T) {
	srv, url := startBroker(t)
	st := newFakeStore(errBlockUntilDone)
	log := newRecorder()
	cfg := testConfig(url, st, slog.New(log), mustParseID(t, "urn:ngsi-ld:Room:K2.05"))
	cfg.ApplyTimeout = 50 * time.Millisecond
	startRun(t, cfg)
	waitSubscribed(t, srv, testTopic)

	publish(t, srv, testTopic, `{"value": 1}`)
	publish(t, srv, testTopic, `{"value": 2}`)

	st.next(t)
	select {
	case changes := <-st.applied:
		if value, _ := changes[0].Property.Value.Number(); value != 2 {
			t.Errorf("second Apply value = %v, want 2", changes[0].Property.Value)
		}
	// Far below the 5s default, so the test fails if ApplyTimeout is ignored.
	case <-time.After(2 * time.Second):
		t.Fatal("second message not applied within 2s: the blocked Apply was not cut off by ApplyTimeout")
	}
	log.waitFor(t, slog.LevelError, testTopic)
}

func TestRunAppendsToHistoryBeforeApply(t *testing.T) {
	srv, url := startBroker(t)
	calls := &callLog{}
	st := newFakeStore()
	st.log = calls
	cfg := testConfig(url, st, slog.New(newRecorder()), mustParseID(t, "urn:ngsi-ld:Room:K2.05"))
	cfg.History = &fakeHistory{log: calls}
	startRun(t, cfg)
	waitSubscribed(t, srv, testTopic)

	publish(t, srv, testTopic, `{"value": 1}`)

	st.next(t)
	if got := calls.get(); !slices.Equal(got, []string{"append 1", "apply 1"}) {
		t.Errorf("calls = %v, want [append 1 apply 1]", got)
	}
}

func TestRunHistoryFailureSkipsApply(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		wantLevel slog.Level
	}{
		{name: "invalid change", err: fmt.Errorf("append: %w", core.ErrNameClash), wantLevel: slog.LevelWarn},
		{name: "other error", err: errors.New("disk on fire"), wantLevel: slog.LevelError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, url := startBroker(t)
			st := newFakeStore()
			log := newRecorder()
			history := &fakeHistory{errs: []error{tt.err}}
			cfg := testConfig(url, st, slog.New(log), mustParseID(t, "urn:ngsi-ld:Room:K2.05"))
			cfg.History = history
			startRun(t, cfg)
			waitSubscribed(t, srv, testTopic)

			publish(t, srv, testTopic, `{"value": 1}`)
			publish(t, srv, testTopic, `{"value": 2}`)

			if value, _ := st.next(t).Property.Value.Number(); value != 2 {
				t.Errorf("first applied value = %v, want 2 (the change that failed in history must not be applied)", value)
			}
			log.waitFor(t, tt.wantLevel, testTopic)
			if calls := st.callCount(); calls != 1 {
				t.Errorf("Apply calls = %d, want 1", calls)
			}
			if calls := history.callCount(); calls != 2 {
				t.Errorf("Append calls = %d, want 2", calls)
			}
		})
	}
}

func TestRunSourceWritesGoodReadingsAndSkipsBadOnes(t *testing.T) {
	srv, url := startBroker(t)
	st := newFakeStore()
	log := newRecorder()
	room := mustParseID(t, "urn:ngsi-ld:Room:K2.05")
	cfg := testConfig(url, st, slog.New(log), room)
	cfg.Mappings = nil
	cfg.Sources = map[string]ingest.Source{testTopic: {Readings: []ingest.Reading{
		{EntityID: room, Property: "temperature", Unit: "celsius", Value: mustParsePath(t, "t")},
		{EntityID: room, Property: "humidity", Unit: "percent", Value: mustParsePath(t, "h")},
	}}}
	startRun(t, cfg)
	waitSubscribed(t, srv, testTopic)

	publish(t, srv, testTopic, `{"t": 21.5}`)

	if got := st.next(t); got.Name != "temperature" {
		t.Errorf("Name = %q, want temperature", got.Name)
	}
	log.waitFor(t, slog.LevelWarn, testTopic)
	if !log.hasErrContaining(slog.LevelWarn, "humidity") {
		t.Error("no warning names the humidity reading")
	}
}

func TestRunSourceWritesAllReadingsOfAPayloadInOneBatch(t *testing.T) {
	srv, url := startBroker(t)
	calls := &callLog{}
	st := newFakeStore()
	st.log = calls
	room := mustParseID(t, "urn:ngsi-ld:Room:K2.05")
	cfg := testConfig(url, st, slog.New(newRecorder()), room)
	cfg.History = &fakeHistory{log: calls}
	cfg.Mappings = nil
	cfg.Sources = map[string]ingest.Source{testTopic: {Readings: []ingest.Reading{
		{EntityID: room, Property: "temperature", Unit: "celsius", Value: mustParsePath(t, "t")},
		{EntityID: room, Property: "humidity", Unit: "percent", Value: mustParsePath(t, "h")},
	}}}
	startRun(t, cfg)
	waitSubscribed(t, srv, testTopic)

	publish(t, srv, testTopic, `{"t": 21.5, "h": 40}`)

	select {
	case changes := <-st.applied:
		if len(changes) != 2 {
			t.Errorf("Apply received %d changes, want 2", len(changes))
		}
	case <-time.After(testDeadline):
		t.Fatal("timed out waiting for Apply")
	}
	if got, want := calls.get(), []string{"append 2", "apply 2"}; !slices.Equal(got, want) {
		t.Errorf("calls = %v, want %v", got, want)
	}
}

func TestRunRejectsInvalidSources(t *testing.T) {
	room := mustParseID(t, "urn:ngsi-ld:Room:K2.05")
	good := ingest.Reading{EntityID: room, Property: "temperature", Unit: "celsius", Value: mustParsePath(t, "t")}
	tests := []struct {
		name   string
		modify func(*ingest.Reading)
		twice  bool
	}{
		{name: "no entity", modify: func(r *ingest.Reading) { r.EntityID = core.EntityID{} }},
		{name: "no value path", modify: func(r *ingest.Reading) { r.Value = nil }},
		{name: "unknown type", modify: func(r *ingest.Reading) { r.Kind = "float" }},
		{name: "empty property", modify: func(r *ingest.Reading) { r.Property = "" }},
		{name: "reserved property", modify: func(r *ingest.Reading) { r.Property = "type" }},
		{name: "unit with a control character", modify: func(r *ingest.Reading) { r.Unit = "c\n" }},
		{name: "same property twice", modify: func(*ingest.Reading) {}, twice: true},
		{name: "bool with a unit", modify: func(r *ingest.Reading) { r.Kind = ingest.KindBool }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reading := good
			tt.modify(&reading)
			readings := []ingest.Reading{reading}
			if tt.twice {
				readings = append(readings, reading)
			}
			cfg := testConfig("tcp://127.0.0.1:1", newFakeStore(), slog.New(newRecorder()), room)
			cfg.Mappings = nil
			cfg.Sources = map[string]ingest.Source{testTopic: {Readings: readings}}
			if err := ingest.Run(t.Context(), cfg); !errors.Is(err, ingest.ErrInvalidConfig) {
				t.Errorf("Run() = %v, want ErrInvalidConfig", err)
			}
		})
	}
	cfg := testConfig("tcp://127.0.0.1:1", newFakeStore(), slog.New(newRecorder()), room)
	cfg.Mappings = nil
	cfg.Sources = map[string]ingest.Source{testTopic: {}}
	if err := ingest.Run(t.Context(), cfg); !errors.Is(err, ingest.ErrInvalidConfig) {
		t.Errorf("Run() with no readings = %v, want ErrInvalidConfig", err)
	}
}

func TestRunRejectsATopicInBothMappingsAndSources(t *testing.T) {
	room := mustParseID(t, "urn:ngsi-ld:Room:K2.05")
	cfg := testConfig("tcp://127.0.0.1:1", newFakeStore(), slog.New(newRecorder()), room)
	cfg.Sources = map[string]ingest.Source{testTopic: {Readings: []ingest.Reading{{EntityID: room, Property: "humidity", Value: mustParsePath(t, "h")}}}}
	if err := ingest.Run(t.Context(), cfg); !errors.Is(err, ingest.ErrInvalidConfig) {
		t.Errorf("Run() error = %v, want ErrInvalidConfig", err)
	}
}

func TestRunRedeliversAMessageWhoseStoreWriteFailed(t *testing.T) {
	srv, url := startBroker(t)
	st := newFakeStore(errors.New("disk on fire"))
	cfg := testConfig(url, st, slog.New(newRecorder()), mustParseID(t, "urn:ngsi-ld:Room:K2.05"))
	stop := startRun(t, cfg)
	waitSubscribed(t, srv, testTopic)

	publish(t, srv, testTopic, `{"value": 1}`)
	st.next(t)
	stop()
	startRun(t, cfg)

	if value, _ := st.next(t).Property.Value.Number(); value != 1 {
		t.Errorf("redelivered value = %v, want 1", value)
	}
}

func TestRunDoesNotRedeliverHandledMessages(t *testing.T) {
	srv, url := startBroker(t)
	st := newFakeStore()
	cfg := testConfig(url, st, slog.New(newRecorder()), mustParseID(t, "urn:ngsi-ld:Room:K2.05"))
	stop := startRun(t, cfg)
	waitSubscribed(t, srv, testTopic)

	publish(t, srv, testTopic, `not json`)
	publish(t, srv, testTopic, `{"value": 1}`)
	st.next(t)
	waitAcked(t, srv, cfg.ClientID)
	stop()
	restarted := newRecorder()
	cfg.Logger = slog.New(restarted)
	previous, _ := srv.Clients.Get(cfg.ClientID)
	startRun(t, cfg)
	waitTakenOver(t, srv, previous)
	publish(t, srv, testTopic, `{"value": 2}`)

	if value, _ := st.next(t).Property.Value.Number(); value != 2 {
		t.Errorf("first value after the restart = %v, want 2 (a handled message came back)", value)
	}
	if restarted.has(slog.LevelWarn, testTopic) {
		t.Error("the invalid payload was redelivered after the restart")
	}
}

func TestRunRedeliversAFailedWriteWithoutARestart(t *testing.T) {
	srv, url := startBroker(t)
	st := newFakeStore(errors.New("disk on fire"))
	cfg := testConfig(url, st, slog.New(newRecorder()), mustParseID(t, "urn:ngsi-ld:Room:K2.05"))
	cfg.RedeliveryDelay = 10 * time.Millisecond
	startRun(t, cfg)
	waitSubscribed(t, srv, testTopic)

	publish(t, srv, testTopic, `{"value": 1}`)
	st.next(t)

	if value, _ := st.next(t).Property.Value.Number(); value != 1 {
		t.Errorf("redelivered value = %v, want 1", value)
	}
	waitAcked(t, srv, cfg.ClientID)
}

func TestRunStopsWhileTheRedeliveryReconnectFails(t *testing.T) {
	srv, url := startBroker(t)
	st := newFakeStore(errors.New("disk on fire"), errors.New("disk on fire"))
	log := newRecorder()
	cfg := testConfig(url, st, slog.New(log), mustParseID(t, "urn:ngsi-ld:Room:K2.05"))
	cfg.RedeliveryDelay = 50 * time.Millisecond
	stop := startRun(t, cfg)
	waitSubscribed(t, srv, testTopic)

	// Two failures fill the new-session signal while the reconnect is still to come.
	publish(t, srv, testTopic, `{"value": 1}`)
	publish(t, srv, testTopic, `{"value": 2}`)
	st.next(t)
	st.next(t)
	srv.Listeners.Close("tcp", func(string) {
		for _, cl := range srv.Clients.GetAll() {
			if !cl.Net.Inline {
				cl.Stop(errors.New("listener closed by the test"))
			}
		}
	})
	poll(t, testDeadline, "a failed reconnect", func() bool {
		return log.hasMessage(slog.LevelWarn, "reconnect for redelivery failed, retrying")
	})

	stop()
}

// waitTakenOver is needed before publishing: the broker loses a message that arrives while a session changes hands.
func waitTakenOver(t *testing.T, srv *mqtt.Server, previous *mqtt.Client) {
	t.Helper()
	poll(t, testDeadline, "the new connection to take over the session", func() bool {
		cl, ok := srv.Clients.Get(previous.ID)
		return ok && cl != previous
	})
}

func waitAcked(t *testing.T, srv *mqtt.Server, clientID string) {
	t.Helper()
	poll(t, testDeadline, "the broker to see every message acknowledged", func() bool {
		cl, ok := srv.Clients.Get(clientID)
		return ok && cl.State.Inflight.Len() == 0
	})
}

func TestRunAcksMessagesOnATopicNoLongerConfigured(t *testing.T) {
	srv, url := startBroker(t)
	st := newFakeStore()
	room := mustParseID(t, "urn:ngsi-ld:Room:K2.05")
	const oldTopic = "sensors/removed"
	cfg := testConfig(url, st, slog.New(newRecorder()), room)
	cfg.Mappings = map[string]ingest.Mapping{testTopic: cfg.Mappings[testTopic], oldTopic: cfg.Mappings[testTopic]}
	stop := startRun(t, cfg)
	waitSubscribed(t, srv, oldTopic)
	stop()

	log := newRecorder()
	cfg.Logger = slog.New(log)
	cfg.Mappings = map[string]ingest.Mapping{testTopic: cfg.Mappings[testTopic]}
	previous, _ := srv.Clients.Get(cfg.ClientID)
	startRun(t, cfg)
	waitTakenOver(t, srv, previous)
	publish(t, srv, oldTopic, `{"value": 1}`)
	publish(t, srv, testTopic, `{"value": 2}`)

	if value, _ := st.next(t).Property.Value.Number(); value != 2 {
		t.Errorf("applied value = %v, want 2 from the configured topic", value)
	}
	log.waitFor(t, slog.LevelWarn, oldTopic)
	waitAcked(t, srv, cfg.ClientID)
}
