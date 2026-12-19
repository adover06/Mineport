package netctl

import (
	"context"
	"errors"
	"strings"

	"github.com/adover06/mineport/internal/sysinfo"
)

// ErrReadOnly is returned by every mutating call of ReadOnlyBackend.
var ErrReadOnly = errors.New("read-only backend: refusing to change network state")

// ReadOnlyBackend derives Status from sysfs and refuses all changes. It lets
// dry-run planning work on a host before NetworkManager is installed.
type ReadOnlyBackend struct {
	Discoverer  sysinfo.Discoverer
	WifiMAC     string
	EthernetMAC string
}

func (r ReadOnlyBackend) Status(ctx context.Context) (Status, error) {
	ifs, err := r.Discoverer.Interfaces()
	if err != nil {
		return Status{}, err
	}
	var st Status
	if w, err := sysinfo.Select(ifs, sysinfo.KindWifi, r.WifiMAC); err == nil {
		st.Wifi = WifiStatus{Present: true, Device: w.Name, State: WifiOff, Addr: firstIPv4(w.Addrs)}
		if w.OperState == "up" && st.Wifi.Addr != "" {
			st.Wifi.State = WifiClient // SSID is unknown without nmcli/iw
		}
	} else {
		st.Wifi.State = WifiUnavailable
	}
	if e, err := sysinfo.Select(ifs, sysinfo.KindEthernet, r.EthernetMAC); err == nil {
		st.Ethernet = EthStatus{Present: true, Device: e.Name, Carrier: e.Carrier, Addr: firstIPv4(e.Addrs)}
	}
	return st, nil
}

func firstIPv4(addrs []string) string {
	for _, a := range addrs {
		if !strings.Contains(a, ":") {
			return a
		}
	}
	return ""
}

func (ReadOnlyBackend) Snapshot(context.Context) (Snapshot, error)    { return Snapshot{}, ErrReadOnly }
func (ReadOnlyBackend) Restore(context.Context, Snapshot) error       { return ErrReadOnly }
func (ReadOnlyBackend) EnsureEthernet(context.Context, EthSpec) error { return ErrReadOnly }
func (ReadOnlyBackend) StartAP(context.Context, APSpec) error         { return ErrReadOnly }
func (ReadOnlyBackend) JoinWifi(context.Context, ClientSpec) error    { return ErrReadOnly }
func (ReadOnlyBackend) StopWifi(context.Context) error                { return ErrReadOnly }
func (ReadOnlyBackend) SetSharing(context.Context, bool) error        { return ErrReadOnly }
