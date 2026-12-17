//go:build integration

package postgres_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/store/postgres"
	"github.com/CePseudoBE/gemel/store"
	"github.com/CePseudoBE/gemel/store/storetest"
)

const image = "postgres:19-alpine"

var (
	serverURL   string
	schemaCount atomic.Int64
)

func TestMain(m *testing.M) {
	code, err := runWithServer(m)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	os.Exit(code)
}

func runWithServer(m *testing.M) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	// The image starts Postgres twice, the first time only to initialize the database.
	ready := wait.ForAll(
		wait.ForLog("database system is ready to accept connections").WithOccurrence(2),
		wait.ForListeningPort("5432/tcp"),
	)
	container, err := testcontainers.Run(ctx, image,
		testcontainers.WithExposedPorts("5432/tcp"),
		testcontainers.WithEnv(map[string]string{"POSTGRES_PASSWORD": "gemel"}),
		testcontainers.WithWaitStrategy(ready),
	)
	defer func() { _ = testcontainers.TerminateContainer(container) }()
	if err != nil {
		return 0, fmt.Errorf("start Postgres: %w", err)
	}
	endpoint, err := container.PortEndpoint(ctx, "5432/tcp", "")
	if err != nil {
		return 0, fmt.Errorf("find Postgres: %w", err)
	}
	serverURL = "postgres://postgres:gemel@" + endpoint + "/postgres?sslmode=disable"
	return m.Run(), nil
}

// newURL returns a connection URL whose search_path is a new empty schema.
func newURL(tb testing.TB) string {
	tb.Helper()
	db, err := sql.Open("pgx", serverURL)
	if err != nil {
		tb.Fatal(err)
	}
	defer db.Close()
	name := fmt.Sprintf("test_%d", schemaCount.Add(1))
	if _, err := db.ExecContext(tb.Context(), "CREATE SCHEMA "+name); err != nil {
		tb.Fatal(err)
	}
	return serverURL + "&search_path=" + name
}

func mustOpen(tb testing.TB, url string) *postgres.Store {
	tb.Helper()
	s, err := postgres.Open(tb.Context(), url)
	if err != nil {
		tb.Fatalf("Open() error = %v", err)
	}
	tb.Cleanup(func() {
		if err := s.Close(); err != nil {
			tb.Errorf("Close() error = %v", err)
		}
	})
	return s
}

func TestEntityStore(t *testing.T) {
	storetest.RunEntityStore(t, func(t *testing.T) store.EntityStore {
		t.Helper()
		return mustOpen(t, newURL(t))
	})
}

func TestHistoryStore(t *testing.T) {
	storetest.RunHistoryStore(t, func(t *testing.T) (store.EntityStore, store.HistoryStore) {
		t.Helper()
		s := mustOpen(t, newURL(t))
		return s, s
	})
}

func TestNewWeekDoesNotWaitForOpenReaders(t *testing.T) {
	dsn := newURL(t)
	s := mustOpen(t, dsn)
	id, err := core.ParseEntityID("urn:ngsi-ld:Room:K2.05")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Create(t.Context(), core.Entity{ID: id}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	backup, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = backup.Rollback() }()
	// pg_dump holds this lock on every table until it ends.
	if _, err := backup.ExecContext(t.Context(), "LOCK TABLE history IN ACCESS SHARE MODE"); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	at := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	reading := core.Change{EntityID: id, Name: "co2", Property: core.Property{Value: core.NumberValue(400), ObservedAt: at}}
	if err := s.Append(ctx, []core.Change{reading}); err != nil {
		t.Errorf("Append() for a new week during a backup error = %v", err)
	}
}

func TestTwoProcessesOpenOneDatabase(t *testing.T) {
	url := newURL(t)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			s, err := postgres.Open(t.Context(), url)
			if err != nil {
				t.Errorf("Open() error = %v", err)
				return
			}
			if err := s.Close(); err != nil {
				t.Errorf("Close() error = %v", err)
			}
		})
	}
	wg.Wait()
}

func TestOpenErrorHidesPassword(t *testing.T) {
	wrongPassword, err := url.Parse(serverURL)
	if err != nil {
		t.Fatal(err)
	}
	wrongPassword.User = url.UserPassword("postgres", "s3cret")
	_, err = postgres.Open(t.Context(), wrongPassword.String())
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); !ok || pgErr.Code != "28P01" {
		t.Fatalf("Open() error = %v, want a refused password", err)
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Errorf("Open() error = %v, want it without the password", err)
	}
}

func TestSubscriptionStore(t *testing.T) {
	storetest.RunSubscriptionStore(t, func(t *testing.T) store.SubscriptionStore {
		t.Helper()
		return mustOpen(t, newURL(t))
	})
}

func TestEntityLister(t *testing.T) {
	storetest.RunEntityLister(t, func(t *testing.T) storetest.ListingStore {
		t.Helper()
		return mustOpen(t, newURL(t))
	})
}

func TestEntityUpdater(t *testing.T) {
	storetest.RunEntityUpdater(t, func(t *testing.T) storetest.UpdatingStore {
		t.Helper()
		return mustOpen(t, newURL(t))
	})
}
