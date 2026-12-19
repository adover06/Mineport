// Package netctltest provides an in-memory network backend for tests.
package netctltest

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/adover06/mineport/internal/netctl"
)

// Fake simulates one Wi-Fi radio, one Ethernet port and NAT sharing.
type Fake struct {
	mu    sync.Mutex
	St    netctl.Status
	Calls []string

	// Fail makes the named method return this error.
	Fail map[string]error
	// Hang makes the named method block until its context is cancelled.
	Hang map[string]bool
	// Networks are joinable SSIDs and their passwords ("" = open).
	Networks map[string]string
	// NoDHCP: joining succeeds at link level but never gets an address.
	NoDHCP bool
	// Saved profiles (SSID -> PSK) that JoinWifi can use without a password.
	Saved map[string]string
}

// NUC returns a fake that matches the real NUC: Wi-Fi joined to a home
// network, Ethernet present without carrier.
func NUC() *Fake {
	return &Fake{
		St: netctl.Status{
			Wifi:     netctl.WifiStatus{Present: true, Device: "wlp1s0", State: netctl.WifiClient, SSID: "Home", Addr: "192.168.2.20/24"},
			Ethernet: netctl.EthStatus{Present: true, Device: "eno1"},
		},
		Networks: map[string]string{"Home": "homepassword", "Airbnb": "guestpass1", "Cafe": ""},
		Saved:    map[string]string{"Home": "homepassword"},
		Fail:     map[string]error{},
		Hang:     map[string]bool{},
	}
}

func (f *Fake) enter(ctx context.Context, name string) error {
	f.mu.Lock()
	f.Calls = append(f.Calls, name)
	hang, err := f.Hang[name], f.Fail[name]
	f.mu.Unlock()
	if hang {
		<-ctx.Done()
		return ctx.Err()
	}
	return err
}

// Mutations returns the calls that change state (everything but reads).
func (f *Fake) Mutations() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.Calls {
		if c != "Status" && c != "Snapshot" {
			out = append(out, c)
		}
	}
	return out
}

func (f *Fake) Status(ctx context.Context) (netctl.Status, error) {
	if err := f.enter(ctx, "Status"); err != nil {
		return netctl.Status{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.St, nil
}

func (f *Fake) Snapshot(ctx context.Context) (netctl.Snapshot, error) {
	if err := f.enter(ctx, "Snapshot"); err != nil {
		return netctl.Snapshot{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return netctl.Snapshot{Wifi: f.St.Wifi.State, SSID: f.St.Wifi.SSID, Sharing: f.St.Sharing,
		Profiles: map[string]string{"addr": f.St.Wifi.Addr}}, nil
}

func (f *Fake) Restore(ctx context.Context, s netctl.Snapshot) error {
	if err := f.enter(ctx, "Restore"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.St.Wifi.State, f.St.Wifi.SSID, f.St.Sharing = s.Wifi, s.SSID, s.Sharing
	f.St.Wifi.Addr = s.Profiles["addr"]
	return nil
}

func (f *Fake) EnsureEthernet(ctx context.Context, e netctl.EthSpec) error {
	if err := f.enter(ctx, "EnsureEthernet"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.St.Ethernet.Present {
		return errors.New("no ethernet device")
	}
	f.St.Ethernet.Addr = e.Address
	return nil
}

func (f *Fake) StartAP(ctx context.Context, ap netctl.APSpec) error {
	if err := f.enter(ctx, "StartAP"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.St.Wifi.Present {
		return errors.New("no wifi device")
	}
	f.St.Wifi = netctl.WifiStatus{Present: true, Device: f.St.Wifi.Device, State: netctl.WifiAP, SSID: ap.SSID, Addr: ap.Address}
	return nil
}

func (f *Fake) JoinWifi(ctx context.Context, c netctl.ClientSpec) error {
	if err := f.enter(ctx, "JoinWifi"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.St.Wifi.Present {
		return errors.New("no wifi device")
	}
	want, ok := f.Networks[c.SSID]
	if !ok {
		f.St.Wifi = netctl.WifiStatus{Present: true, Device: f.St.Wifi.Device, State: netctl.WifiOff}
		return fmt.Errorf("network %q not found", c.SSID)
	}
	psk := c.PSK
	if psk == "" {
		psk = f.Saved[c.SSID]
	}
	if psk != want {
		f.St.Wifi = netctl.WifiStatus{Present: true, Device: f.St.Wifi.Device, State: netctl.WifiOff}
		return errors.New("secrets were required, but not provided")
	}
	addr := "192.168.50.7/24"
	if f.NoDHCP {
		addr = ""
	}
	f.St.Wifi = netctl.WifiStatus{Present: true, Device: f.St.Wifi.Device, State: netctl.WifiClient, SSID: c.SSID, Addr: addr}
	if f.Saved == nil {
		f.Saved = map[string]string{}
	}
	f.Saved[c.SSID] = psk
	return nil
}

func (f *Fake) StopWifi(ctx context.Context) error {
	if err := f.enter(ctx, "StopWifi"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.St.Wifi.State, f.St.Wifi.SSID, f.St.Wifi.Addr = netctl.WifiOff, "", ""
	return nil
}

func (f *Fake) SetSharing(ctx context.Context, on bool) error {
	if err := f.enter(ctx, "SetSharing"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.St.Sharing = on
	return nil
}

// Set mutates fake state under its lock.
func (f *Fake) Set(fn func(*Fake)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

// Get returns a copy of the current status.
func (f *Fake) Get() netctl.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.St
	return s
}

var _ netctl.Backend = (*Fake)(nil)
