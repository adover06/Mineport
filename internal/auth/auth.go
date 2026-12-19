// Package auth provides the web UI's single admin account: password hashing,
// the on-disk password file, in-memory sessions and login throttling.
//
// The password hash lives in a file owned by the unprivileged craftbox user
// (default /var/lib/craftbox-web/admin.json, mode 0600). It is set with
// `craftboxctl web passwd`, never through an unauthenticated web form, so a
// freshly installed box cannot be claimed by whoever reaches it first.
package auth

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	iterations = 600_000
	saltLen    = 16
	keyLen     = 32
	MinLen     = 8
	MaxLen     = 128
)

var (
	ErrNoPassword = errors.New("no admin password has been set; run: sudo -u craftbox craftboxctl web passwd")
	ErrWeak       = fmt.Errorf("password must be %d-%d characters", MinLen, MaxLen)
)

// ValidatePassword enforces length only; a passphrase is encouraged.
func ValidatePassword(pw string) error {
	if n := len(pw); n < MinLen || n > MaxLen {
		return ErrWeak
	}
	return nil
}

// Hash returns "pbkdf2-sha256$ITER$SALT$KEY" (base64 raw std).
func Hash(pw string) (string, error) {
	if err := ValidatePassword(pw); err != nil {
		return "", err
	}
	salt := make([]byte, saltLen)
	rand.Read(salt)
	key, err := pbkdf2.Key(sha256.New, pw, salt, iterations, keyLen)
	if err != nil {
		return "", err
	}
	enc := base64.RawStdEncoding
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", iterations, enc.EncodeToString(salt), enc.EncodeToString(key)), nil
}

// Verify checks pw against a Hash result in constant time.
func Verify(hash, pw string) bool {
	parts := strings.Split(hash, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" || len(pw) > MaxLen {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < 100_000 || iter > 10_000_000 {
		return false
	}
	enc := base64.RawStdEncoding
	salt, err1 := enc.DecodeString(parts[2])
	want, err2 := enc.DecodeString(parts[3])
	if err1 != nil || err2 != nil || len(want) == 0 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, pw, salt, iter, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

// PasswordFile stores the admin hash.
type PasswordFile struct{ Path string }

type fileData struct {
	Hash    string    `json:"hash"`
	Changed time.Time `json:"changed"`
}

func (p PasswordFile) Load() (string, error) {
	b, err := os.ReadFile(p.Path)
	if errors.Is(err, os.ErrNotExist) {
		return "", ErrNoPassword
	}
	if err != nil {
		return "", err
	}
	var d fileData
	if err := json.Unmarshal(b, &d); err != nil || d.Hash == "" {
		return "", fmt.Errorf("%s is corrupt", p.Path)
	}
	return d.Hash, nil
}

// Set hashes pw and writes the file atomically with mode 0600.
func (p PasswordFile) Set(pw string) error {
	h, err := Hash(pw)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(fileData{Hash: h, Changed: time.Now().UTC()})
	if err := os.MkdirAll(filepath.Dir(p.Path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p.Path), ".admin-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p.Path)
}

// Sessions is an in-memory session table. Restarting craftboxd logs everyone
// out, which is acceptable for a single-admin appliance.
type Sessions struct {
	Idle time.Duration // default 12h
	Max  time.Duration // absolute lifetime, default 7 days
	Now  func() time.Time

	mu sync.Mutex
	m  map[string]*session
}

type session struct {
	created, seen time.Time
}

func (s *Sessions) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Sessions) limits() (idle, max time.Duration) {
	idle, max = s.Idle, s.Max
	if idle == 0 {
		idle = 12 * time.Hour
	}
	if max == 0 {
		max = 7 * 24 * time.Hour
	}
	return
}

// New creates a session and returns its token (256 random bits).
func (s *Sessions) New() string {
	b := make([]byte, 32)
	rand.Read(b)
	tok := base64.RawURLEncoding.EncodeToString(b)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]*session{}
	}
	s.gcLocked()
	n := s.now()
	s.m[tok] = &session{created: n, seen: n}
	return tok
}

// Valid reports whether tok is a live session and refreshes its idle timer.
func (s *Sessions) Valid(tok string) bool {
	if tok == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ss, ok := s.m[tok]
	if !ok {
		return false
	}
	idle, max := s.limits()
	n := s.now()
	if n.Sub(ss.seen) > idle || n.Sub(ss.created) > max {
		delete(s.m, tok)
		return false
	}
	ss.seen = n
	return true
}

func (s *Sessions) Delete(tok string) {
	s.mu.Lock()
	delete(s.m, tok)
	s.mu.Unlock()
}

// DeleteAll logs every session out (after a password change).
func (s *Sessions) DeleteAll() {
	s.mu.Lock()
	s.m = map[string]*session{}
	s.mu.Unlock()
}

func (s *Sessions) gcLocked() {
	idle, max := s.limits()
	n := s.now()
	for k, ss := range s.m {
		if n.Sub(ss.seen) > idle || n.Sub(ss.created) > max {
			delete(s.m, k)
		}
	}
}

// Limiter throttles failed logins per client address: after Free failures,
// each further failure locks the address out for an exponentially growing
// delay (base 2s, capped at 15 minutes). A success resets it.
type Limiter struct {
	Free int // failures allowed before lockout, default 5
	Now  func() time.Time

	mu sync.Mutex
	m  map[string]*attempts
}

type attempts struct {
	fails int
	until time.Time
	last  time.Time
}

func (l *Limiter) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

// Allow returns 0 if addr may try now, otherwise how long to wait.
func (l *Limiter) Allow(addr string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	a := l.m[addr]
	if a == nil {
		return 0
	}
	if d := a.until.Sub(l.now()); d > 0 {
		return d
	}
	return 0
}

func (l *Limiter) Fail(addr string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[string]*attempts{}
	}
	n := l.now()
	// forget stale entries so the map cannot grow without bound
	for k, a := range l.m {
		if n.Sub(a.last) > time.Hour {
			delete(l.m, k)
		}
	}
	a := l.m[addr]
	if a == nil {
		a = &attempts{}
		l.m[addr] = a
	}
	a.fails++
	a.last = n
	free := l.Free
	if free == 0 {
		free = 5
	}
	if over := a.fails - free; over > 0 {
		d := 2 * time.Second << min(over-1, 9)
		d = min(d, 15*time.Minute)
		a.until = n.Add(d)
	}
}

func (l *Limiter) Success(addr string) {
	l.mu.Lock()
	delete(l.m, addr)
	l.mu.Unlock()
}
