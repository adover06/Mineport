// Package netctl is CraftBox's network mode state machine.
//
// It never talks to the OS directly: all changes go through a Backend
// (NetworkManager in production, a fake in tests, a read-only planner for
// dry-run). Every mode change is a transaction with snapshot, verification,
// rollback, a fallback access point, and an optional confirm deadline.
package netctl

import (
	"context"
	"errors"
	"time"
)

type Mode string

const (
	ModeUnknown  Mode = "UNKNOWN"
	ModeRoadtrip Mode = "ROADTRIP" // Wi-Fi AP + Ethernet, offline
	ModeClient   Mode = "CLIENT"   // join existing Wi-Fi
	ModeShare    Mode = "SHARE"    // join Wi-Fi + NAT to Ethernet
	ModeFallback Mode = "FALLBACK" // recovery AP + Ethernet
)

func (m Mode) Valid() bool {
	switch m {
	case ModeRoadtrip, ModeClient, ModeShare, ModeFallback:
		return true
	}
	return false
}

// NeedsUpstream reports whether the mode joins an external Wi-Fi network.
func (m Mode) NeedsUpstream() bool { return m == ModeClient || m == ModeShare }

type WifiState string

const (
	WifiUnavailable WifiState = "unavailable" // no device / rfkill
	WifiOff         WifiState = "off"
	WifiAP          WifiState = "ap"
	WifiClient      WifiState = "client"
	WifiConnecting  WifiState = "connecting"
)

// Request asks for a mode change. PSK is only used for the duration of the
// transaction; it is never logged or journaled.
type Request struct {
	Mode Mode   `json:"mode"`
	SSID string `json:"ssid,omitempty"` // CLIENT/SHARE
	PSK  string `json:"-"`              // empty: open network or saved profile
	// Provisional changes must be confirmed before ConfirmTimeout or they are
	// reverted. Use for any change that may disconnect the admin's browser.
	Provisional bool `json:"provisional,omitempty"`
}

type APSpec struct {
	// Recovery marks the fallback AP so backends keep it as a separate profile.
	Recovery bool
	SSID     string
	PSK      string
	Address  string // CIDR
	Channel  int
	Country  string
}

type ClientSpec struct {
	SSID string
	PSK  string
}

type EthSpec struct {
	Address string // CIDR
}

type WifiStatus struct {
	Present bool      `json:"present"`
	Device  string    `json:"device,omitempty"`
	State   WifiState `json:"state"`
	SSID    string    `json:"ssid,omitempty"`
	Addr    string    `json:"addr,omitempty"`
}

type EthStatus struct {
	Present bool   `json:"present"`
	Device  string `json:"device,omitempty"`
	Carrier bool   `json:"carrier"`
	Addr    string `json:"addr,omitempty"`
}

// Status is the backend's observed network state.
type Status struct {
	Wifi     WifiStatus `json:"wifi"`
	Ethernet EthStatus  `json:"ethernet"`
	Sharing  bool       `json:"sharing"`
}

// Snapshot captures enough state for the backend to restore it.
// It must not contain secrets (NetworkManager keeps saved PSKs itself).
type Snapshot struct {
	Mode     Mode              `json:"mode"`
	Wifi     WifiState         `json:"wifi"`
	SSID     string            `json:"ssid,omitempty"`
	Sharing  bool              `json:"sharing"`
	Profiles map[string]string `json:"profiles,omitempty"` // device -> connection profile
}

// Backend performs the actual network operations. Each call should be
// idempotent and must respect ctx cancellation.
type Backend interface {
	Status(ctx context.Context) (Status, error)
	Snapshot(ctx context.Context) (Snapshot, error)
	Restore(ctx context.Context, s Snapshot) error
	EnsureEthernet(ctx context.Context, e EthSpec) error
	StartAP(ctx context.Context, ap APSpec) error
	JoinWifi(ctx context.Context, c ClientSpec) error
	StopWifi(ctx context.Context) error
	SetSharing(ctx context.Context, on bool) error
}

var (
	ErrBusy            = errors.New("another network change is in progress")
	ErrWifiUnavailable = errors.New("Wi-Fi interface is unavailable")
	ErrVerifyTimeout   = errors.New("network did not reach the expected state in time")
	ErrFallbackFailed  = errors.New("fallback configuration failed")
	ErrNoPending       = errors.New("no change is awaiting confirmation")
	ErrUnrestorable    = errors.New("previous state cannot be restored")
)

// Outcome of a transaction.
type Outcome string

const (
	OutcomeDryRun         Outcome = "dry-run"
	OutcomeApplied        Outcome = "applied"
	OutcomePending        Outcome = "pending-confirm"
	OutcomeConfirmed      Outcome = "confirmed"
	OutcomeRolledBack     Outcome = "rolled-back"
	OutcomeFallback       Outcome = "fallback"
	OutcomeFallbackFailed Outcome = "fallback-failed"
	OutcomeUnmanaged      Outcome = "unmanaged"
)

// Result describes what a transaction did. Safe to show in the UI.
type Result struct {
	TxID      string    `json:"tx_id"`
	From      Mode      `json:"from"`
	To        Mode      `json:"to"`
	Outcome   Outcome   `json:"outcome"`
	Mode      Mode      `json:"mode"` // mode after the transaction
	Steps     []string  `json:"steps"`
	Warnings  []string  `json:"warnings,omitempty"`
	ConfirmBy time.Time `json:"confirm_by,omitzero"`
	Error     string    `json:"error,omitempty"`
}
