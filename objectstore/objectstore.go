// Package objectstore defines the port for files kept outside the database, such as 3D models.
package objectstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"time"
)

var (
	// ErrInvalidKey reports a key that some object store could not keep.
	ErrInvalidKey = errors.New("invalid object key")
	// ErrInvalidTTL reports a signed URL lifetime out of range.
	ErrInvalidTTL = errors.New("invalid signed URL lifetime")
)

const (
	// MaxKeyLen is the longest key in bytes.
	MaxKeyLen = 120
	// MaxTTL is the longest lifetime of a signed URL, the limit of S3.
	MaxTTL = 7 * 24 * time.Hour
)

// ObjectStore keeps files by key and hands out temporary URLs to download them.
type ObjectStore interface {
	// Put stores the content of r under key, replacing any previous content only once r is fully read.
	Put(ctx context.Context, key string, r io.Reader) error
	// SignedURL returns a URL that serves key to anyone for ttl, in whole seconds; a missing key is reported only by the URL.
	SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error)
}

// Object is one stored file.
type Object struct {
	Key string
	// Size is in bytes.
	Size       int64
	ModifiedAt time.Time
}

// ObjectManager lists and removes files; it is apart from ObjectStore so that older outside adapters keep compiling.
type ObjectManager interface {
	// List returns every file, in the byte order of their keys; what Put could not have stored is left out.
	List(ctx context.Context) ([]Object, error)
	// Delete removes the file under key; a missing one is not an error.
	Delete(ctx context.Context, key string) error
}

var validKey = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*(/[A-Za-z0-9_][A-Za-z0-9._-]*)*$`)

// ValidateKey accepts '/'-separated names of letters, digits, '.', '_' and '-' that start with a letter, a digit or '_'.
func ValidateKey(key string) error {
	if len(key) > MaxKeyLen || !validKey.MatchString(key) {
		return fmt.Errorf("%w: %.*q", ErrInvalidKey, MaxKeyLen, key)
	}
	return nil
}

// ValidateTTL accepts whole seconds from one second to MaxTTL.
func ValidateTTL(ttl time.Duration) error {
	if ttl < time.Second || ttl > MaxTTL || ttl%time.Second != 0 {
		return fmt.Errorf("%w: %s must be whole seconds from 1s to %s", ErrInvalidTTL, ttl, MaxTTL)
	}
	return nil
}
