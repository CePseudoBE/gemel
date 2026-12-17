// Package localfs is an ObjectStore that keeps files in one folder and serves its own signed URLs.
package localfs

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/CePseudoBE/gemel/objectstore"
)

const (
	secretLen = 32
	// downloadTimeout replaces the server's write timeout, which is too short for a large 3D file.
	downloadTimeout = 15 * time.Minute
	temporaryPrefix = ".tmp-"
	// abandonedAfter is far longer than an upload, since another process may be writing to the same folder.
	abandonedAfter = 24 * time.Hour
)

// Config describes the folder and the address of its files; every field is required.
type Config struct {
	// Folder is created if missing.
	Folder string
	// BaseURL is where the store is served, with the path of BaseURL stripped.
	BaseURL string
	Now     func() time.Time
	Logger  *slog.Logger
}

// Store is an ObjectStore backed by a folder, and the HTTP handler behind its URLs; it is safe for concurrent use.
type Store struct {
	root    *os.Root
	baseURL string
	secret  []byte
	now     func() time.Time
	logger  *slog.Logger
}

// Open opens the folder of cfg.
// URLs signed before a restart stop working, since the signing key lives in memory.
func Open(cfg Config) (*Store, error) {
	if err := os.MkdirAll(cfg.Folder, 0o700); err != nil {
		return nil, fmt.Errorf("open object folder: %w", err)
	}
	root, err := os.OpenRoot(cfg.Folder)
	if err != nil {
		return nil, fmt.Errorf("open object folder: %w", err)
	}
	if err := removeAbandoned(root, cfg.Now().Add(-abandonedAfter)); err != nil {
		return nil, errors.Join(fmt.Errorf("clean object folder: %w", err), root.Close())
	}
	secret := make([]byte, secretLen)
	// crypto/rand.Read never returns an error.
	_, _ = rand.Read(secret)
	return &Store{root: root, baseURL: strings.TrimSuffix(cfg.BaseURL, "/"), secret: secret, now: cfg.Now, logger: cfg.Logger}, nil
}

// removeAbandoned removes what uploads cut by a crash left before the given time.
func removeAbandoned(root *os.Root, before time.Time) error {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), temporaryPrefix) {
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.ModTime().After(before) {
			continue
		}
		if err := root.Remove(entry.Name()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Close releases the folder.
func (s *Store) Close() error {
	return s.root.Close()
}

// fileName maps a key to one flat, case-safe name, so that "a" and "a/b", or "a" and "A", can both exist on every system.
func fileName(key string) string {
	var name strings.Builder
	for _, r := range key {
		switch {
		case r == '/':
			name.WriteByte('+')
		case r >= 'A' && r <= 'Z':
			name.WriteByte('!')
			name.WriteRune(r - 'A' + 'a')
		default:
			name.WriteRune(r)
		}
	}
	// Windows drops a final dot and reserves names such as "con.glb", so no name starts or ends like its key.
	return "=" + name.String() + "="
}

// keyOf is the reverse of fileName; it returns false for any other file in the folder.
func keyOf(name string) (string, bool) {
	var key strings.Builder
	upper := false
	for _, r := range strings.TrimSuffix(strings.TrimPrefix(name, "="), "=") {
		switch {
		case upper:
			key.WriteString(strings.ToUpper(string(r)))
			upper = false
		case r == '!':
			upper = true
		case r == '+':
			key.WriteByte('/')
		default:
			key.WriteRune(r)
		}
	}
	return key.String(), objectstore.ValidateKey(key.String()) == nil && fileName(key.String()) == name
}

// List reads the folder; unfinished uploads are left out.
func (s *Store) List(ctx context.Context) ([]objectstore.Object, error) {
	entries, err := fs.ReadDir(s.root.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("list files: %w", err)
	}
	objects := make([]objectstore.Object, 0, len(entries))
	for _, entry := range entries {
		key, ok := keyOf(entry.Name())
		if !ok {
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("list files: %w", err)
		}
		objects = append(objects, objectstore.Object{Key: key, Size: info.Size(), ModifiedAt: info.ModTime().UTC()})
	}
	slices.SortFunc(objects, func(a, b objectstore.Object) int { return strings.Compare(a.Key, b.Key) })
	return objects, ctx.Err()
}

// Delete removes the file under key.
func (s *Store) Delete(_ context.Context, key string) error {
	if err := objectstore.ValidateKey(key); err != nil {
		return err
	}
	if err := s.root.Remove(fileName(key)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("delete %s: %w", key, err)
	}
	return nil
}

// Put writes r to a temporary file, then renames it over key.
func (s *Store) Put(ctx context.Context, key string, r io.Reader) error {
	if err := objectstore.ValidateKey(key); err != nil {
		return err
	}
	temporary := temporaryPrefix + rand.Text()
	if err := s.write(ctx, temporary, r); err != nil {
		return errors.Join(fmt.Errorf("put %s: %w", key, err), s.root.Remove(temporary))
	}
	if err := s.root.Rename(temporary, fileName(key)); err != nil {
		return errors.Join(fmt.Errorf("put %s: %w", key, err), s.root.Remove(temporary))
	}
	return nil
}

func (s *Store) write(ctx context.Context, name string, r io.Reader) (err error) {
	file, err := s.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	if _, err := io.Copy(file, r); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return file.Sync()
}

// SignedURL returns a URL under the base URL, valid for ttl.
func (s *Store) SignedURL(_ context.Context, key string, ttl time.Duration) (string, error) {
	if err := errors.Join(objectstore.ValidateKey(key), objectstore.ValidateTTL(ttl)); err != nil {
		return "", err
	}
	expires := strconv.FormatInt(s.now().Add(ttl).Unix(), 10)
	query := url.Values{"expires": {expires}, "signature": {hex.EncodeToString(s.sign(key, expires))}}
	return s.baseURL + "/" + key + "?" + query.Encode(), nil
}

func (s *Store) sign(key, expires string) []byte {
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(key + "\n" + expires))
	return mac.Sum(nil)
}

// ServeHTTP serves the file of a URL made by SignedURL.
func (s *Store) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	key := strings.TrimPrefix(r.URL.Path, "/")
	if !s.authorized(key, r.URL.Query()) {
		http.Error(w, "invalid or expired link", http.StatusForbidden)
		return
	}
	file, err := s.root.Open(fileName(key))
	if errors.Is(err, fs.ErrNotExist) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if err != nil {
		s.failed(w, r, key, err)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		s.failed(w, r, key, err)
		return
	}
	// Only a valid link gets more time, so nobody else can hold a connection for that long.
	if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(downloadTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		s.failed(w, r, key, err)
		return
	}
	// A stored HTML or SVG file must never run as a page of this site.
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, "", info.ModTime(), file)
}

func (s *Store) failed(w http.ResponseWriter, r *http.Request, key string, err error) {
	s.logger.ErrorContext(r.Context(), "serve file", "key", key, "err", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func (s *Store) authorized(key string, query url.Values) bool {
	signature, err := hex.DecodeString(query.Get("signature"))
	if err != nil || objectstore.ValidateKey(key) != nil || !hmac.Equal(signature, s.sign(key, query.Get("expires"))) {
		return false
	}
	expires, err := strconv.ParseInt(query.Get("expires"), 10, 64)
	return err == nil && s.now().Unix() < expires
}
