// Package auth handles the owner password and signed-in browsers.
package auth

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The first Pi Zero has one slow core, so this is set to cost it roughly half
// a second. Anyone able to read the stored hash already has the SD card.
const iterations = 50_000

// MinPassword is the shortest owner password allowed.
const MinPassword = 8

// Hash turns a password into a storable string.
func Hash(password string) (string, error) {
	salt := make([]byte, 16)
	rand.Read(salt)
	key, err := pbkdf2.Key(sha256.New, password, salt, iterations, 32)
	if err != nil {
		return "", err
	}
	e := base64.RawStdEncoding
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", iterations, e.EncodeToString(salt), e.EncodeToString(key)), nil
}

// Verify checks a password against a stored hash.
func Verify(stored, password string) bool {
	p := strings.Split(stored, "$")
	if len(p) != 4 || p[0] != "pbkdf2-sha256" {
		return false
	}
	n, err := strconv.Atoi(p[1])
	if err != nil || n < 1000 || n > 10_000_000 {
		return false
	}
	e := base64.RawStdEncoding
	salt, err1 := e.DecodeString(p[2])
	want, err2 := e.DecodeString(p[3])
	if err1 != nil || err2 != nil || len(want) != 32 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, n, 32)
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

// WifiKey derives the WPA2 key for a network, so passphrases with unusual
// characters never have to be quoted in a config file.
func WifiKey(ssid, passphrase string) (string, error) {
	k, err := pbkdf2.Key(sha1.New, passphrase, []byte(ssid), 4096, 32)
	return hex.EncodeToString(k), err
}

// Sessions tracks signed-in browsers. They are forgotten on restart.
type Sessions struct {
	mu    sync.Mutex
	m     map[[32]byte]time.Time
	fails int
	until time.Time
	check sync.Mutex // one password check at a time; they are expensive
}

const (
	idleLimit   = 7 * 24 * time.Hour
	maxSessions = 32
)

// NewSessions returns an empty session table.
func NewSessions() *Sessions { return &Sessions{m: map[[32]byte]time.Time{}} }

// New starts a session and returns its token.
func (s *Sessions) New() string {
	b := make([]byte, 32)
	rand.Read(b)
	tok := base64.RawURLEncoding.EncodeToString(b)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	var oldest [32]byte
	oldestAt := now
	for k, t := range s.m {
		if now.Sub(t) > idleLimit {
			delete(s.m, k)
		} else if t.Before(oldestAt) {
			oldest, oldestAt = k, t
		}
	}
	if len(s.m) >= maxSessions {
		delete(s.m, oldest)
	}
	s.m[sha256.Sum256([]byte(tok))] = now
	return tok
}

// Valid reports whether tok is signed in, and keeps it alive.
func (s *Sessions) Valid(tok string) bool {
	if tok == "" {
		return false
	}
	k := sha256.Sum256([]byte(tok))
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.m[k]
	if !ok {
		return false
	}
	if time.Since(t) > idleLimit {
		delete(s.m, k)
		return false
	}
	s.m[k] = time.Now()
	return true
}

// Drop signs one browser out.
func (s *Sessions) Drop(tok string) {
	s.mu.Lock()
	delete(s.m, sha256.Sum256([]byte(tok)))
	s.mu.Unlock()
}

// DropAll signs every browser out.
func (s *Sessions) DropAll() {
	s.mu.Lock()
	clear(s.m)
	s.mu.Unlock()
}

// Attempt checks a password with a growing delay after repeated mistakes.
// wait is non-zero when the caller must try again later.
func (s *Sessions) Attempt(stored, password string) (ok bool, wait time.Duration) {
	s.check.Lock()
	defer s.check.Unlock()
	s.mu.Lock()
	if d := time.Until(s.until); d > 0 {
		s.mu.Unlock()
		return false, d
	}
	s.mu.Unlock()
	ok = len(password) <= 256 && Verify(stored, password)
	s.mu.Lock()
	defer s.mu.Unlock()
	if ok {
		s.fails = 0
		return true, 0
	}
	s.fails++
	if s.fails >= 5 {
		d := time.Duration(1<<min(s.fails-5, 5)) * 2 * time.Second // 2s doubling to 64s
		s.until = time.Now().Add(d)
	}
	return false, 0
}
