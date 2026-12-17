package storetest

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/objectstore"
)

// ManagedStore is an ObjectStore that also lists and removes its files.
type ManagedStore interface {
	objectstore.ObjectStore
	objectstore.ObjectManager
}

type manageContract struct {
	newStore func(t *testing.T) ManagedStore
}

// RunObjectManager checks that the stores built by newStore follow the ObjectManager contract.
func RunObjectManager(t *testing.T, newStore func(t *testing.T) ManagedStore) {
	t.Helper()
	m := manageContract{newStore: newStore}
	t.Run("list in the order of the keys", m.listsInOrder)
	t.Run("a replaced file is listed once", m.listsOnce)
	t.Run("a list cut short is an error", m.listsAllOrFails)
	t.Run("delete one file", m.deletesOne)
	t.Run("delete refuses invalid keys", m.deleteInvalidKeys)
}

func assertKeys(t *testing.T, s ManagedStore, want ...string) []objectstore.Object {
	t.Helper()
	objects, err := s.List(t.Context())
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	keys := make([]string, 0, len(objects))
	for _, object := range objects {
		keys = append(keys, object.Key)
	}
	if !slices.Equal(keys, want) {
		t.Errorf("List() = %v, want %v", keys, want)
	}
	return objects
}

func (m manageContract) listsInOrder(t *testing.T) {
	s := m.newStore(t)
	assertKeys(t, s)
	for _, key := range []string{"b.glb", "a", "nul", "a/b", "B.glb", "a/B", "a.glb"} {
		mustPut(t, s, key, "content of "+key)
	}
	for _, object := range assertKeys(t, s, "B.glb", "a", "a.glb", "a/B", "a/b", "b.glb", "nul") {
		if object.Size != int64(len("content of "+object.Key)) {
			t.Errorf("size of %s = %d", object.Key, object.Size)
		}
		// A server and the test may disagree by a few minutes.
		if age := time.Since(object.ModifiedAt).Abs(); age > time.Hour {
			t.Errorf("%s was modified at %s, want now", object.Key, object.ModifiedAt)
		}
	}
}

func (m manageContract) listsOnce(t *testing.T) {
	s := m.newStore(t)
	mustPut(t, s, "a.glb", "first")
	mustPut(t, s, "a.glb", "replaced")
	if objects := assertKeys(t, s, "a.glb"); len(objects) == 1 && objects[0].Size != int64(len("replaced")) {
		t.Errorf("size = %d, want that of the last content", objects[0].Size)
	}
}

func (m manageContract) listsAllOrFails(t *testing.T) {
	s := m.newStore(t)
	mustPut(t, s, "a.glb", "content")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if objects, err := s.List(ctx); err == nil {
		t.Errorf("List() with a done context = %v, want an error", objects)
	}
}

func (m manageContract) deletesOne(t *testing.T) {
	s := m.newStore(t)
	for _, key := range []string{"a", "A", "a/b"} {
		mustPut(t, s, key, "content of "+key)
	}
	for range 2 {
		if err := s.Delete(t.Context(), "a"); err != nil {
			t.Errorf("Delete() error = %v", err)
		}
	}
	assertKeys(t, s, "A", "a/b")
	assertContent(t, s, "a/b", "content of a/b")
	if status, _ := fetch(t, mustSign(t, s, "a", time.Minute)); status == http.StatusOK {
		t.Error("download of a deleted file = 200, want an error")
	}
}

func (m manageContract) deleteInvalidKeys(t *testing.T) {
	s := m.newStore(t)
	for _, key := range []string{"", ".", "../a", "/a", `a\b`, strings.Repeat("a", objectstore.MaxKeyLen+1)} {
		if err := s.Delete(t.Context(), key); !errors.Is(err, objectstore.ErrInvalidKey) {
			t.Errorf("Delete(%q) error = %v, want ErrInvalidKey", key, err)
		}
	}
}
