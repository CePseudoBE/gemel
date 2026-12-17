package localfs_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	s, err := localfs.Open(localfs.Config{Folder: dir, BaseURL: srv.URL + "/files/", Now: now, Logger: slog.New(slog.DiscardHandler)})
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

type deadlineRecorder struct {
	*httptest.ResponseRecorder
	writeDeadline time.Time
}

func (d *deadlineRecorder) SetWriteDeadline(deadline time.Time) error {
	d.writeDeadline = deadline
	return nil
}

func TestOnlyAValidLinkGetsTimeForALongDownload(t *testing.T) {
	s := open(t, t.TempDir(), time.Now)
	if err := s.Put(t.Context(), "a.glb", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	signed, err := s.SignedURL(t.Context(), "a.glb", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for target, valid := range map[string]bool{signed: true, "/files/a.glb": false} {
		recorder := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		http.StripPrefix("/files", s).ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, http.NoBody))
		if long := time.Until(recorder.writeDeadline) > 10*time.Minute; long != valid {
			t.Errorf("GET %s: write deadline %s, want a long one = %v", target, recorder.writeDeadline, valid)
		}
	}
}

func TestUnreadableFileIsNotReportedAsMissing(t *testing.T) {
	var logs strings.Builder
	s, err := localfs.Open(localfs.Config{Folder: t.TempDir(), BaseURL: "/files", Now: time.Now, Logger: slog.New(slog.NewTextHandler(&logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	signed, err := s.SignedURL(t.Context(), "a.glb", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if code := get(t, s, http.MethodGet, signed).Code; code != http.StatusNotFound {
		t.Errorf("missing file = %d, want 404", code)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if code := get(t, s, http.MethodGet, signed).Code; code != http.StatusInternalServerError || !strings.Contains(logs.String(), "a.glb") {
		t.Errorf("unreadable folder = %d with logs %q, want 500 and the file name", code, logs.String())
	}
}

func TestObjectManager(t *testing.T) {
	storetest.RunObjectManager(t, func(t *testing.T) storetest.ManagedStore {
		t.Helper()
		return open(t, t.TempDir(), time.Now)
	})
}

func TestListLeavesOutOtherFiles(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, time.Now)
	for _, name := range []string{".tmp-ABC", "notes.txt", "=a!=", "=a", "=!1=", "=..+a="} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if objects, err := s.List(t.Context()); err != nil || len(objects) != 0 {
		t.Errorf("List() = %v, %v, want nothing", objects, err)
	}
}

func TestOpenRemovesAbandonedUploads(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	for name, age := range map[string]time.Duration{".tmp-OLD": 25 * time.Hour, ".tmp-RUNNING": time.Hour, "notes.txt": 25 * time.Hour} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now, now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	open(t, dir, func() time.Time { return now })
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Name() != ".tmp-RUNNING" || entries[1].Name() != "notes.txt" {
		t.Errorf("folder holds %v, want the running upload and the other file", entries)
	}
}
