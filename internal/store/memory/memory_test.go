package memory_test

import (
	"testing"

	"github.com/CePseudoBE/gemel/internal/store/memory"
	"github.com/CePseudoBE/gemel/store"
	"github.com/CePseudoBE/gemel/store/storetest"
)

func TestEntityStore(t *testing.T) {
	storetest.RunEntityStore(t, func(*testing.T) store.EntityStore {
		return memory.New()
	})
}

func TestHistoryStore(t *testing.T) {
	storetest.RunHistoryStore(t, func(*testing.T) (store.EntityStore, store.HistoryStore) {
		s := memory.New()
		return s, s
	})
}

func TestSubscriptionStore(t *testing.T) {
	storetest.RunSubscriptionStore(t, func(*testing.T) store.SubscriptionStore { return memory.New() })
}

func TestEntityLister(t *testing.T) {
	storetest.RunEntityLister(t, func(*testing.T) storetest.ListingStore { return memory.New() })
}

func TestEntityUpdater(t *testing.T) {
	storetest.RunEntityUpdater(t, func(*testing.T) storetest.UpdatingStore { return memory.New() })
}
