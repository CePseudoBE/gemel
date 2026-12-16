package localfs_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/CePseudoBE/gemel/internal/objectstore/localfs"
	"github.com/CePseudoBE/gemel/objectstore"
	"github.com/CePseudoBE/gemel/objectstore/storetest"
)

func open(t *testing.T, dir string, now func() time.Time) *localfs.Store {
	t.Helper()
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	s, err := localfs.Open(dir, srv.URL+"/files/", now)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	mux.Handle("/files/", http.StripPrefix("/files", s))
	t.Cleanup(func() {
		srv.Close()
		if err := s.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	return s
}

func TestObjectStore(t *testing.T) {
	storetest.RunObjectStore(t, func(t *testing.T) objectstore.ObjectStore {
		t.Helper()
		return open(t, t.TempDir(), time.Now)
	})
}

func get(t *testing.T, s http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	http.StripPrefix("/files", s).ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), method, target, http.NoBody))
	return recorder
}

func TestURLWorksUntilItsLastSecond(t *testing.T) {
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	s := open(t, t.TempDir(), func() time.Time { return now })
	if err := s.Put(t.Context(), "a.glb", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	signed, err := s.SignedURL(t.Context(), "a.glb", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(59 * time.Second)
	if got := get(t, s, http.MethodGet, signed).Code; got != http.StatusOK {
		t.Errorf("status after 59s = %d, want 200", got)
	}
	now = now.Add(time.Second)
	if got := get(t, s, http.MethodGet, signed).Code; got != http.StatusForbidden {
		t.Errorf("status after 60s = %d, want 403", got)
	}
}

func TestFilesAreServedAsInertDownloads(t *testing.T) {
	s := open(t, t.TempDir(), time.Now)
	if err := s.Put(t.Context(), "page.html", strings.NewReader("<script>alert(1)</script>")); err != nil {
		t.Fatal(err)
	}
	signed, err := s.SignedURL(t.Context(), "page.html", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	header := get(t, s, http.MethodGet, signed).Header()
	if header.Get("Content-Type") != "application/octet-stream" || header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("headers = %v, want an octet stream that is never sniffed", header)
	}
	if got := get(t, s, http.MethodPost, signed).Code; got != http.StatusMethodNotAllowed {
		t.Errorf("POST status = %d, want 405", got)
	}
}

func TestPutLeavesNoTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, time.Now)
	if err := s.Put(t.Context(), "a/b.glb", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(t.Context(), "a/b.glb", iotest.ErrReader(io.ErrUnexpectedEOF)); err == nil {
		t.Error("Put() with a broken reader error = nil")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("folder holds %v, want one file", entries)
	}
}
