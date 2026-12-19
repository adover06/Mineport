// Package trust remembers which upstream Wi-Fi networks the owner trusts.
//
// On a trusted network (e.g. home) the dashboard and SSH are reachable from
// the LAN; on any other upstream network (Airbnb, hotel) only Minecraft is.
// The list lives in a root-only file owned by craftbox-netd.
package trust

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sync"

	"github.com/adover06/mineport/internal/config"
	"github.com/adover06/mineport/internal/validate"
)

type Store struct {
	Path string

	mu     sync.Mutex
	loaded bool
	ssids  []string
}

type file struct {
	Trusted []string `json:"trusted"`
}

func (s *Store) loadLocked() error {
	if s.loaded {
		return nil
	}
	b, err := os.ReadFile(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		s.loaded = true
		return nil
	}
	if err != nil {
		return err
	}
	var f file
	if err := json.Unmarshal(b, &f); err != nil {
		return err
	}
	s.ssids, s.loaded = f.Trusted, true
	return nil
}

// Trusted reports whether ssid is trusted. Errors read as "not trusted".
func (s *Store) Trusted(ssid string) bool {
	if ssid == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loadLocked() != nil {
		return false
	}
	return slices.Contains(s.ssids, ssid)
}

// List returns the trusted SSIDs.
func (s *Store) List() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loadLocked() != nil {
		return nil
	}
	return slices.Clone(s.ssids)
}

// Set marks ssid trusted or not and saves atomically (0600).
func (s *Store) Set(ssid string, on bool) error {
	if err := validate.SSID(ssid); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return err
	}
	next := slices.DeleteFunc(slices.Clone(s.ssids), func(x string) bool { return x == ssid })
	if on {
		next = append(next, ssid)
	}
	b, _ := json.MarshalIndent(file{Trusted: next}, "", "  ")
	if err := config.WriteFileAtomic(s.Path, b, 0o600); err != nil {
		return err
	}
	s.ssids = next
	return nil
}
