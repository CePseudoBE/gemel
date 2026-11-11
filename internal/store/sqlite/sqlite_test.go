package sqlite_test

import (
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

func mustOpen(t *testing.T, path string) *sqlite.Store {
	t.Helper()
	s, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open(%s) error = %v", path, err)
	}
	return s
}
