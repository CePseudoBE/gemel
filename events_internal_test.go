package gemel

import (
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
	busmemory "github.com/CePseudoBE/gemel/internal/bus/memory"
	"github.com/CePseudoBE/gemel/internal/store/sqlite"
)

func TestOnlyStoredChangesArePublished(t *testing.T) {
	opened, err := sqlite.Open(t.Context(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	id, err := core.ParseEntityID("urn:ngsi-ld:Room:K2.05")
	if err != nil {
		t.Fatal(err)
	}
	events := busmemory.New()
	s := publishingStore{closableStore: opened, events: events, logger: slog.New(slog.DiscardHandler)}
	if err := s.Create(t.Context(), core.Entity{ID: id}); err != nil {
		t.Fatal(err)
	}
	received, err := events.Subscribe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	stored := core.Change{EntityID: id, Name: "co2", Property: core.Property{
		Value: core.NumberValue(400), ObservedAt: time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC),
	}}
	if err := s.Apply(t.Context(), []core.Change{{EntityID: id, Name: "co2"}}); !errors.Is(err, core.ErrInvalidChange) {
		t.Fatalf("Apply() of an invalid change = %v, want ErrInvalidChange", err)
	}
	if err := s.Apply(t.Context(), nil); err != nil {
		t.Fatalf("Apply() of nothing = %v", err)
	}
	if err := s.Apply(t.Context(), []core.Change{stored}); err != nil {
		t.Fatal(err)
	}
	if len(received) != 1 {
		t.Fatalf("%d events, want only the stored one", len(received))
	}
	if event := <-received; len(event.Changes) != 1 || event.Changes[0] != stored || event.Derived {
		t.Errorf("event = %+v, want %+v", event, stored)
	}
}
