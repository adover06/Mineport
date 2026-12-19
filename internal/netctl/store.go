package netctl

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"sync"
	"time"

	"github.com/adover06/mineport/internal/config"
)

// Journal is the persisted controller state. It is written before any
// change so a crash or power loss mid-transition can be recovered at boot.
type Journal struct {
	Mode     Mode     `json:"mode"`
	LastGood *Request `json:"last_good,omitempty"` // PSK is never serialized
	Pending  *Pending `json:"pending,omitempty"`
}

type Pending struct {
	TxID      string    `json:"tx_id"`
	From      Mode      `json:"from"`
	To        Request   `json:"to"`
	Snapshot  Snapshot  `json:"snapshot"`
	Started   time.Time `json:"started"`
	ConfirmBy time.Time `json:"confirm_by,omitzero"`
}

type Store interface {
	Load() (Journal, error)
	Save(Journal) error
}

// FileStore keeps the journal in a root-only JSON file.
type FileStore struct{ Path string }

func (s FileStore) Load() (Journal, error) {
	var j Journal
	b, err := os.ReadFile(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return Journal{Mode: ModeUnknown}, nil
	}
	if err != nil {
		return j, err
	}
	if err := json.Unmarshal(b, &j); err != nil {
		return Journal{Mode: ModeUnknown}, err
	}
	return j, nil
}

func (s FileStore) Save(j Journal) error {
	b, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(s.Path, b, 0o600)
}

// MemStore is an in-memory Store for tests and dry-run.
type MemStore struct {
	mu sync.Mutex
	j  Journal
	// FailSave makes Save return this error.
	FailSave error
}

func (m *MemStore) Load() (Journal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.j.Mode == "" {
		m.j.Mode = ModeUnknown
	}
	return m.j, nil
}

func (m *MemStore) Save(j Journal) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.FailSave != nil {
		return m.FailSave
	}
	m.j = j
	return nil
}
