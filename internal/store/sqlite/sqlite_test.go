package sqlite_test

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/store/sqlite"
	"github.com/CePseudoBE/gemel/store"
	"github.com/CePseudoBE/gemel/store/storetest"
)

func TestEntityStore(t *testing.T) {
	tests := []struct {
		name   string
		onDisk bool
	}{
		{name: "memory"},
		{name: "file", onDisk: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			storetest.RunEntityStore(t, func(t *testing.T) store.EntityStore {
				t.Helper()
				dsn := ":memory:"
				if tt.onDisk {
					dsn = filepath.Join(t.TempDir(), "gemel.db")
				}
				s, err := sqlite.Open(t.Context(), dsn)
				if err != nil {
					t.Fatalf("Open() error = %v", err)
				}
				t.Cleanup(func() {
					if err := s.Close(); err != nil {
						t.Errorf("Close() error = %v", err)
					}
				})
				return s
			})
		})
	}
}

func TestHistoryStore(t *testing.T) {
	tests := []struct {
		name   string
		onDisk bool
	}{
		{name: "memory"},
		{name: "file", onDisk: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			storetest.RunHistoryStore(t, func(t *testing.T) (store.EntityStore, store.HistoryStore) {
				t.Helper()
				dsn := ":memory:"
				if tt.onDisk {
					dsn = filepath.Join(t.TempDir(), "gemel.db")
				}
				s := mustOpen(t, dsn)
				t.Cleanup(func() {
					if err := s.Close(); err != nil {
						t.Errorf("Close() error = %v", err)
					}
				})
				return s, s
			})
		})
	}
}

func TestReopenKeepsData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gemel.db")
	id, err := core.ParseEntityID("urn:ngsi-ld:Room:K2.05")
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	co2 := core.Property{Value: core.NumberValue(500), Unit: "ppm", ObservedAt: t0.Add(time.Minute)}

	first := mustOpen(t, path)
	err = first.Create(t.Context(), core.Entity{ID: id, Properties: map[string]core.Property{
		"co2": {Value: core.NumberValue(400), Unit: "ppm", ObservedAt: t0},
	}})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if err := first.Apply(t.Context(), []core.Change{{EntityID: id, Name: "co2", Property: co2}}); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	second := mustOpen(t, path)
	defer second.Close()
	got, err := second.Get(t.Context(), id)
	if err != nil {
		t.Fatalf("Get() after reopen error = %v", err)
	}
	stored := got.Properties["co2"]
	if len(got.Properties) != 1 || stored.Value != co2.Value || stored.Unit != co2.Unit || !stored.ObservedAt.Equal(co2.ObservedAt) {
		t.Errorf("Properties after reopen = %v, want only co2 = %v", got.Properties, co2)
	}
}

// v010Schema is the schema released in v0.1.0; databases created by it must keep opening.
const v010Schema = `
CREATE TABLE entities (id TEXT PRIMARY KEY, type TEXT NOT NULL, place TEXT, updated_at INTEGER);
CREATE TABLE series (id INTEGER PRIMARY KEY, entity_id TEXT NOT NULL REFERENCES entities (id),
	property TEXT NOT NULL, unit TEXT NOT NULL, UNIQUE (entity_id, property));
CREATE TABLE latest (series_id INTEGER PRIMARY KEY REFERENCES series (id), observed_at INTEGER NOT NULL,
	value_num REAL, value_json TEXT);
CREATE TABLE history (series_id INTEGER NOT NULL REFERENCES series (id), observed_at INTEGER NOT NULL,
	value_num REAL, value_json TEXT, PRIMARY KEY (series_id, observed_at));
INSERT INTO entities (id, type) VALUES ('urn:ngsi-ld:Floor:K2', 'Floor');
`

func TestOpenUpgradesV010Database(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gemel.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), v010Schema); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	s := mustOpen(t, path)
	defer s.Close()
	floor, err := s.Get(t.Context(), mustParseID(t, "urn:ngsi-ld:Floor:K2"))
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if len(floor.Properties) != 0 || len(floor.Relationships) != 0 {
		t.Errorf("Get() = %+v, want no properties or relationships", floor)
	}
	room := core.Entity{ID: mustParseID(t, "urn:ngsi-ld:Room:K2.05"), Relationships: map[string]core.EntityID{core.IsPartOf: floor.ID}}
	if err := s.Create(t.Context(), room); err != nil {
		t.Fatalf("Create() with isPartOf a v0.1.0 entity error = %v", err)
	}
	t0 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	reading := core.Change{EntityID: floor.ID, Name: "co2", Property: core.Property{Value: core.NumberValue(400), ObservedAt: t0}}
	if err := s.Append(t.Context(), []core.Change{reading}); err != nil {
		t.Fatalf("Append() on an upgraded database error = %v", err)
	}
	buckets, err := s.Hourly(t.Context(), floor.ID, "co2", t0, t0.Add(time.Hour))
	if err != nil || len(buckets) != 1 || buckets[0].Count != 1 {
		t.Errorf("Hourly() = %+v, %v, want one bucket with one reading", buckets, err)
	}
}

func mustParseID(t *testing.T, s string) core.EntityID {
	t.Helper()
	id, err := core.ParseEntityID(s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func mustOpen(t *testing.T, path string) *sqlite.Store {
	t.Helper()
	s, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open(%s) error = %v", path, err)
	}
	return s
}

func TestSubscriptionStore(t *testing.T) {
	storetest.RunSubscriptionStore(t, func(t *testing.T) store.SubscriptionStore {
		t.Helper()
		s := mustOpen(t, ":memory:")
		t.Cleanup(func() {
			if err := s.Close(); err != nil {
				t.Errorf("Close() error = %v", err)
			}
		})
		return s
	})
}

func TestEntityLister(t *testing.T) {
	storetest.RunEntityLister(t, func(t *testing.T) storetest.ListingStore {
		t.Helper()
		s := mustOpen(t, ":memory:")
		t.Cleanup(func() {
			if err := s.Close(); err != nil {
				t.Errorf("Close() error = %v", err)
			}
		})
		return s
	})
}

func TestEntityUpdater(t *testing.T) {
	storetest.RunEntityUpdater(t, func(t *testing.T) storetest.UpdatingStore {
		t.Helper()
		s := mustOpen(t, ":memory:")
		t.Cleanup(func() {
			if err := s.Close(); err != nil {
				t.Errorf("Close() error = %v", err)
			}
		})
		return s
	})
}
