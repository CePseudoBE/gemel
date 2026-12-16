package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"maps"
	"sync"
	"time"
)

const sessionTTL = 12 * time.Hour

type session struct {
	identity Identity
	expires  time.Time
}

// sessions keeps logins in memory, under the hash of their token so that a memory dump holds no usable token.
type sessions struct {
	now    func() time.Time
	mu     sync.Mutex
	byHash map[[sha256.Size]byte]session
}

func newSessions(now func() time.Time) *sessions {
	return &sessions{now: now, byHash: make(map[[sha256.Size]byte]session)}
}

// create returns the token of a new session and forgets the expired ones.
func (s *sessions) create(identity Identity) string {
	token := rand.Text()
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.byHash, func(_ [sha256.Size]byte, old session) bool { return !now.Before(old.expires) })
	s.byHash[sha256.Sum256([]byte(token))] = session{identity: identity, expires: now.Add(sessionTTL)}
	return token
}

func (s *sessions) find(token string) (Identity, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	found, ok := s.byHash[sha256.Sum256([]byte(token))]
	if !ok || !s.now().Before(found.expires) {
		return Identity{}, false
	}
	return found.identity, true
}

func (s *sessions) remove(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.byHash, sha256.Sum256([]byte(token)))
}
