//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/store/postgres"
)

const (
	batchEntities = 1000
	// ingestTimeout is what ingest allows for one payload.
	ingestTimeout = 5 * time.Second
)

// largestBatch is three readings for each entity that one payload can name.
func largestBatch(tb testing.TB, at time.Time) []core.Change {
	tb.Helper()
	changes := make([]core.Change, 0, 3*batchEntities)
	for i := range batchEntities {
		id, err := core.ParseEntityID(fmt.Sprintf("urn:ngsi-ld:Device:%d", i))
		if err != nil {
			tb.Fatal(err)
		}
		for _, name := range []string{"temperature", "co2", "humidity"} {
			changes = append(changes, core.Change{
				EntityID: id, Name: name, Property: core.Property{Value: core.NumberValue(float64(i)), Unit: "CEL", ObservedAt: at},
			})
		}
	}
	return changes
}

func createAll(tb testing.TB, s *postgres.Store, changes []core.Change) {
	tb.Helper()
	for i := 0; i < len(changes); i += 3 {
		if err := s.Create(tb.Context(), core.Entity{ID: changes[i].EntityID}); err != nil {
			tb.Fatal(err)
		}
	}
}

func TestLargestBatchFitsTheIngestTimeout(t *testing.T) {
	s := mustOpen(t, newURL(t))
	changes := largestBatch(t, time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC))
	createAll(t, s, changes)

	ctx, cancel := context.WithTimeout(t.Context(), ingestTimeout)
	defer cancel()
	if err := s.Append(ctx, changes); err != nil {
		t.Fatalf("Append() error = %v", err)
	}
	if err := s.Apply(ctx, changes); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
}

func TestWritesInEveryQueryMode(t *testing.T) {
	for _, mode := range []string{"cache_statement", "cache_describe", "describe_exec", "exec", "simple_protocol"} {
		t.Run(mode, func(t *testing.T) {
			s := mustOpen(t, newURL(t)+"&default_query_exec_mode="+mode)
			id, err := core.ParseEntityID("urn:ngsi-ld:Room:K2.05")
			if err != nil {
				t.Fatal(err)
			}
			at := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
			number := core.Property{Value: core.NumberValue(400), Unit: "ppm", ObservedAt: at}
			text := core.Property{Value: core.TextValue("NULL"), ObservedAt: at}
			if err := s.Create(t.Context(), core.Entity{ID: id, Properties: map[string]core.Property{"co2": number}}); err != nil {
				t.Fatalf("Create() error = %v", err)
			}
			changes := []core.Change{{EntityID: id, Name: "co2", Property: number}, {EntityID: id, Name: "state", Property: text}}
			if err := s.Append(t.Context(), changes); err != nil {
				t.Fatalf("Append() error = %v", err)
			}
			if err := s.Apply(t.Context(), changes); err != nil {
				t.Fatalf("Apply() error = %v", err)
			}
			got, err := s.Get(t.Context(), id)
			if err != nil || got.Properties["co2"] != number || got.Properties["state"] != text {
				t.Errorf("Get() = %+v, %v, want both values", got, err)
			}
		})
	}
}

func BenchmarkStoreLargestBatch(b *testing.B) {
	s := mustOpen(b, newURL(b))
	at := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	createAll(b, s, largestBatch(b, at))
	for b.Loop() {
		at = at.Add(time.Second)
		changes := largestBatch(b, at)
		if err := s.Append(b.Context(), changes); err != nil {
			b.Fatal(err)
		}
		if err := s.Apply(b.Context(), changes); err != nil {
			b.Fatal(err)
		}
	}
}
