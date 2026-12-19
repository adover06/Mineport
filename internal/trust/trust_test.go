package trust

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStore(t *testing.T) {
	p := filepath.Join(t.TempDir(), "trusted.json")
	s := &Store{Path: p}
	if s.Trusted("Home") || len(s.List()) != 0 {
		t.Fatal("empty store trusts something")
	}
	if err := s.Set("Home", true); err != nil {
		t.Fatal(err)
	}
	s.Set("Home", true) // idempotent
	if !s.Trusted("Home") || s.Trusted("Airbnb") || s.Trusted("") || len(s.List()) != 1 {
		t.Fatal(s.List())
	}
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o600 {
		t.Fatal(fi.Mode())
	}
	if !(&Store{Path: p}).Trusted("Home") {
		t.Fatal("not persisted")
	}
	s.Set("Home", false)
	if s.Trusted("Home") {
		t.Fatal("untrust failed")
	}
	if err := s.Set("", true); err == nil {
		t.Fatal("empty SSID accepted")
	}
	os.WriteFile(p, []byte("garbage"), 0o600)
	if (&Store{Path: p}).Trusted("Home") {
		t.Fatal("corrupt file must mean untrusted")
	}
}
