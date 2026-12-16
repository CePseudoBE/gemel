// Package storetest is the contract suite every object store adapter must pass.
package storetest

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/CePseudoBE/gemel/objectstore"
)

type contract struct {
	newStore func(t *testing.T) objectstore.ObjectStore
}

// RunObjectStore checks that the stores built by newStore follow the ObjectStore contract; their URLs must answer over HTTP.
func RunObjectStore(t *testing.T, newStore func(t *testing.T) objectstore.ObjectStore) {
	t.Helper()
	c := contract{newStore: newStore}
	t.Run("put then download", c.putThenDownload)
	t.Run("put replaces the content", c.replace)
	t.Run("failed put keeps the previous content", c.failedPut)
	t.Run("keys are kept apart", c.keysApart)
	t.Run("unknown key", c.unknownKey)
	t.Run("altered URL is refused", c.alteredURL)
	t.Run("URL for another key is refused", c.otherKey)
	t.Run("URL expires", c.expires)
	t.Run("invalid keys", c.invalidKeys)
	t.Run("invalid lifetimes", c.invalidTTLs)
}

func (c contract) putThenDownload(t *testing.T) {
	s := c.newStore(t)
	large := strings.Repeat("glTF\x00\xff", 1<<20)
	for key, content := range map[string]string{"building-k.glb": large, "models/v2/empty.glb": ""} {
		mustPut(t, s, key, content)
		if status, got := fetch(t, mustSign(t, s, key, time.Minute)); status != http.StatusOK || got != content {
			t.Errorf("download of %s = %d with %d bytes, want 200 with %d bytes", key, status, len(got), len(content))
		}
	}
}

func (c contract) replace(t *testing.T) {
	s := c.newStore(t)
	mustPut(t, s, "a.glb", "a longer first version")
	mustPut(t, s, "a.glb", "second")
	assertContent(t, s, "a.glb", "second")
}

func (c contract) failedPut(t *testing.T) {
	s := c.newStore(t)
	mustPut(t, s, "a.glb", "first")
	// net/http reports a client that disconnects during an upload as io.ErrUnexpectedEOF.
	for _, errRead := range []error{errors.New("connection lost"), io.ErrUnexpectedEOF} {
		broken := io.MultiReader(strings.NewReader("sec"), iotest.ErrReader(errRead))
		if err := s.Put(t.Context(), "a.glb", broken); !errors.Is(err, errRead) {
			t.Errorf("Put() with a broken reader error = %v, want %v", err, errRead)
		}
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Put(cancelled, "a.glb", strings.NewReader("third")); !errors.Is(err, context.Canceled) {
		t.Errorf("Put() with a cancelled context error = %v, want context.Canceled", err)
	}
	assertContent(t, s, "a.glb", "first")
}

func (c contract) keysApart(t *testing.T) {
	s := c.newStore(t)
	// The last four have a special meaning as Windows file names.
	keys := []string{"a", "A", "a/b", "a/B", "a_b", "a-b", "a.b", "a.", "conin", "nul", "con.glb"}
	for _, key := range keys {
		mustPut(t, s, key, "content of "+key)
	}
	for _, key := range keys {
		assertContent(t, s, key, "content of "+key)
	}
}

func (c contract) unknownKey(t *testing.T) {
	s := c.newStore(t)
	if status, _ := fetch(t, mustSign(t, s, "missing.glb", time.Minute)); status == http.StatusOK {
		t.Error("download of a missing key = 200, want an error")
	}
}

func (c contract) alteredURL(t *testing.T) {
	s := c.newStore(t)
	mustPut(t, s, "a.glb", "secret")
	signed, err := url.Parse(mustSign(t, s, "a.glb", time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(signed.Query()) == 0 {
		t.Fatal("signed URL has no query parameters")
	}
	for name := range signed.Query() {
		value := signed.Query().Get(name)
		for _, altered := range []string{value + "0", value[:max(len(value)-2, 0)], ""} {
			query := signed.Query()
			query.Set(name, altered)
			if altered == "" {
				query.Del(name)
			}
			u := *signed
			u.RawQuery = query.Encode()
			if status, got := fetch(t, u.String()); status == http.StatusOK || strings.Contains(got, "secret") {
				t.Errorf("download with %s = %q instead of %q = %d, want a refusal", name, altered, value, status)
			}
		}
	}
}

func (c contract) otherKey(t *testing.T) {
	s := c.newStore(t)
	mustPut(t, s, "public.glb", "public")
	mustPut(t, s, "secret.glb", "secret")
	signed := mustSign(t, s, "public.glb", time.Minute)
	if status, _ := fetch(t, strings.Replace(signed, "public.glb", "secret.glb", 1)); status == http.StatusOK {
		t.Error("download of another key with the same signature = 200, want a refusal")
	}
}

func (c contract) expires(t *testing.T) {
	s := c.newStore(t)
	mustPut(t, s, "a.glb", "content")
	signed := mustSign(t, s, "a.glb", time.Second)
	deadline := time.After(15 * time.Second)
	retry := time.NewTicker(200 * time.Millisecond)
	defer retry.Stop()
	for {
		if status, _ := fetch(t, signed); status != http.StatusOK {
			return
		}
		select {
		case <-deadline:
			t.Fatal("a URL signed for one second still works after 15 seconds")
		case <-retry.C:
		}
	}
}

func (c contract) invalidKeys(t *testing.T) {
	s := c.newStore(t)
	for _, key := range []string{
		"", ".", "..", "/", "/a", "a/", "a//b", "../a", "a/../b", "a/./b", ".hidden", "a/.b", `a\b`, "C:a", "a b", "a\x00", "a\n", "é",
		strings.Repeat("a", objectstore.MaxKeyLen+1),
	} {
		if err := s.Put(t.Context(), key, strings.NewReader("x")); !errors.Is(err, objectstore.ErrInvalidKey) {
			t.Errorf("Put(%q) error = %v, want ErrInvalidKey", key, err)
		}
		if _, err := s.SignedURL(t.Context(), key, time.Minute); !errors.Is(err, objectstore.ErrInvalidKey) {
			t.Errorf("SignedURL(%q) error = %v, want ErrInvalidKey", key, err)
		}
	}
	longest := strings.Repeat("A", objectstore.MaxKeyLen)
	mustPut(t, s, longest, "long")
	assertContent(t, s, longest, "long")
}

func (c contract) invalidTTLs(t *testing.T) {
	s := c.newStore(t)
	for _, ttl := range []time.Duration{0, -time.Minute, time.Millisecond, 1500 * time.Millisecond, objectstore.MaxTTL + time.Second} {
		if _, err := s.SignedURL(t.Context(), "a.glb", ttl); !errors.Is(err, objectstore.ErrInvalidTTL) {
			t.Errorf("SignedURL(%s) error = %v, want ErrInvalidTTL", ttl, err)
		}
	}
}

func mustPut(t *testing.T, s objectstore.ObjectStore, key, content string) {
	t.Helper()
	// Hiding the other methods of strings.Reader gives adapters a stream of unknown length.
	if err := s.Put(t.Context(), key, io.MultiReader(strings.NewReader(content))); err != nil {
		t.Fatalf("Put(%q) error = %v", key, err)
	}
}

func mustSign(t *testing.T, s objectstore.ObjectStore, key string, ttl time.Duration) string {
	t.Helper()
	signed, err := s.SignedURL(t.Context(), key, ttl)
	if err != nil {
		t.Fatalf("SignedURL(%q) error = %v", key, err)
	}
	return signed
}

func assertContent(t *testing.T, s objectstore.ObjectStore, key, want string) {
	t.Helper()
	if status, got := fetch(t, mustSign(t, s, key, time.Minute)); status != http.StatusOK || got != want {
		t.Errorf("download of %q = %d %q, want 200 %q", key, status, got, want)
	}
}

func fetch(t *testing.T, signedURL string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, signedURL, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	client := http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET signed URL: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read signed URL: %v", err)
	}
	return resp.StatusCode, string(body)
}
