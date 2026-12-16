package auth

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

const (
	hashIterations = 600_000
	saltLen        = 16
	minPasswordLen = 12
	maxPasswordLen = 1024
)

// hashPrefix holds the parameters, so that a later version can raise them and still read old hashes.
var hashPrefix = fmt.Sprintf("pbkdf2-sha256$%d$", hashIterations)

var (
	// ErrPasswordLength reports a password too short to be safe or too long to hash.
	ErrPasswordLength = fmt.Errorf("password must be %d to %d bytes long", minPasswordLen, maxPasswordLen)
	// ErrInvalidHash reports a password hash that HashPassword did not make; it leaves out the value, which may be a password.
	ErrInvalidHash = errors.New("invalid password hash: make one with gemel hash-password")
)

type passwordHash struct {
	salt []byte
	key  []byte
}

// HashPassword returns a salted hash of password for the config file.
func HashPassword(password string) (string, error) {
	if len(password) < minPasswordLen || len(password) > maxPasswordLen {
		return "", ErrPasswordLength
	}
	salt := make([]byte, saltLen)
	// crypto/rand.Read never returns an error.
	_, _ = rand.Read(salt)
	key, err := deriveKey(password, salt)
	if err != nil {
		return "", err
	}
	return hashPrefix + base64.RawStdEncoding.EncodeToString(salt) + "$" + base64.RawStdEncoding.EncodeToString(key), nil
}

func deriveKey(password string, salt []byte) ([]byte, error) {
	key, err := pbkdf2.Key(sha256.New, password, salt, hashIterations, sha256.Size)
	if err != nil {
		return nil, fmt.Errorf("hash password: %w", err)
	}
	return key, nil
}

func parseHash(encoded string) (passwordHash, error) {
	rest, ok := strings.CutPrefix(encoded, hashPrefix)
	encodedSalt, encodedKey, found := strings.Cut(rest, "$")
	salt, saltErr := base64.RawStdEncoding.DecodeString(encodedSalt)
	key, keyErr := base64.RawStdEncoding.DecodeString(encodedKey)
	if !ok || !found || saltErr != nil || keyErr != nil || len(salt) != saltLen || len(key) != sha256.Size {
		return passwordHash{}, ErrInvalidHash
	}
	return passwordHash{salt: salt, key: key}, nil
}

func (h passwordHash) matches(password string) (bool, error) {
	if len(password) > maxPasswordLen {
		return false, nil
	}
	key, err := deriveKey(password, h.salt)
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(key, h.key) == 1, nil
}
