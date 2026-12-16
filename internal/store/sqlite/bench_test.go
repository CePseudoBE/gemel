package sqlite_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/store/sqlite"
)

func BenchmarkList10000Entities(b *testing.B) {
	s, err := sqlite.Open(b.Context(), ":memory:")
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	at := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	property := core.Property{Value: core.NumberValue(21.5), Unit: "CEL", ObservedAt: at}
	for i := range 10_000 {
		id, err := core.ParseEntityID(fmt.Sprintf("urn:ngsi-ld:Device:%d", i))
		if err != nil {
			b.Fatal(err)
		}
		e := core.Entity{ID: id, Properties: map[string]core.Property{"temperature": property, "co2": property, "humidity": property}}
		if err := s.Create(b.Context(), e); err != nil {
			b.Fatal(err)
		}
	}
	for b.Loop() {
		if _, err := s.List(b.Context()); err != nil {
			b.Fatal(err)
		}
	}
}
