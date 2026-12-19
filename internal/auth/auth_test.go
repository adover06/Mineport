package auth

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHashVerify(t *testing.T) {
	h, err := Hash("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(h, "correct") {
		t.Fatal("hash contains password")
	}
	if !Verify(h, "correct horse") {
		t.Fatal("verify failed")
	}
	for _, bad := range []string{"correct hors", "", "correct horse "} {
		if Verify(h, bad) {
			t.Fatalf("accepted %q", bad)
		}
	}
	h2, _ := Hash("correct horse")
	if h == h2 {
		t.Fatal("salt not random")
	}
	for _, bad := range []string{"", "x", "pbkdf2-sha256$1$AA$AA", "md5$600000$AA$AA", h + "$"} {
		if Verify(bad, "correct horse") {
			t.Fatalf("accepted hash %q", bad)
		}
	}
}

func TestHashRejectsWeak(t *testing.T) {
	if _, err := Hash("short"); err == nil {
		t.Fatal("short password accepted")
	}
	if _, err := Hash(strings.Repeat("a", MaxLen+1)); err == nil {
		t.Fatal("long password accepted")
	}
}

func TestPasswordFile(t *testing.T) {
	p := PasswordFile{Path: filepath.Join(t.TempDir(), "sub", "admin.json")}
	if _, err := p.Load(); err != ErrNoPassword {
		t.Fatalf("want ErrNoPassword, got %v", err)
	}
	if err := p.Set("hunter2hunter2"); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(p.Path)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	b, _ := os.ReadFile(p.Path)
	if strings.Contains(string(b), "hunter2") {
		t.Fatal("plaintext in file")
	}
	h, err := p.Load()
	if err != nil || !Verify(h, "hunter2hunter2") {
		t.Fatal("round trip failed", err)
	}
}

func TestSessions(t *testing.T) {
	now := time.Unix(1000, 0)
	s := &Sessions{Idle: time.Hour, Max: 3 * time.Hour, Now: func() time.Time { return now }}
	a := s.New()
	if len(a) < 40 || !s.Valid(a) || s.Valid("") || s.Valid("nope") {
		t.Fatal("basic validity")
	}
	now = now.Add(50 * time.Minute)
	if !s.Valid(a) {
		t.Fatal("idle refresh")
	}
	now = now.Add(61 * time.Minute)
	if s.Valid(a) {
		t.Fatal("idle expiry")
	}
	b := s.New()
	for i := 0; i < 4; i++ {
		now = now.Add(50 * time.Minute)
		s.Valid(b)
	}
	if s.Valid(b) {
		t.Fatal("absolute expiry")
	}
	c := s.New()
	s.Delete(c)
	if s.Valid(c) {
		t.Fatal("delete")
	}
	d := s.New()
	s.DeleteAll()
	if s.Valid(d) {
		t.Fatal("delete all")
	}
}

func TestLimiter(t *testing.T) {
	now := time.Unix(1000, 0)
	l := &Limiter{Free: 3, Now: func() time.Time { return now }}
	for i := 0; i < 3; i++ {
		if l.Allow("a") != 0 {
			t.Fatal("locked too early")
		}
		l.Fail("a")
	}
	if l.Allow("a") != 0 {
		t.Fatal("free attempts exhausted early")
	}
	l.Fail("a")
	if d := l.Allow("a"); d != 2*time.Second {
		t.Fatalf("first lockout %v", d)
	}
	if l.Allow("b") != 0 {
		t.Fatal("other address affected")
	}
	now = now.Add(3 * time.Second)
	l.Fail("a")
	if d := l.Allow("a"); d != 4*time.Second {
		t.Fatalf("second lockout %v", d)
	}
	for i := 0; i < 30; i++ {
		l.Fail("a")
	}
	if d := l.Allow("a"); d != 15*time.Minute {
		t.Fatalf("cap %v", d)
	}
	l.Success("a")
	if l.Allow("a") != 0 {
		t.Fatal("success did not reset")
	}
}
