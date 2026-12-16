package memory_test

import (
	"testing"

	"github.com/CePseudoBE/gemel/bus"
	"github.com/CePseudoBE/gemel/bus/bustest"
	"github.com/CePseudoBE/gemel/internal/bus/memory"
)

func TestEventBus(t *testing.T) {
	bustest.RunEventBus(t, func(*testing.T) bus.EventBus { return memory.New() })
}
