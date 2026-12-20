package nm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/adover06/mineport/internal/execx"
	"github.com/adover06/mineport/internal/firewall"
	"github.com/adover06/mineport/internal/netctl"
)

// Backend implements netctl.Backend with nmcli and nftables.
type Backend struct {
	Run      execx.Runner
	Firewall *firewall.Firewall
	// FirewallBase supplies device names, ports and trust settings; the
	// backend fills in WifiAs and Sharing.
	FirewallBase firewall.Policy
	WifiDev      string
	EthDev       string
	Country      string
	// Trusted reports whether an upstream SSID is one of the owner's own
	// networks; on those the dashboard and SSH are allowed from the LAN.
	// Nil means no upstream network is trusted.
	Trusted func(ssid string) bool
	// OwnSSIDs are CraftBox's own networks (AP and recovery); they are
	// never offered as networks to join.
	OwnSSIDs []string
	// ScanCachePath remembers the last real scan so it can be shown while
	// the radio is busy being an access point. Empty: memory only.
	ScanCachePath string

	mu      sync.Mutex
	wifiAs  firewall.WifiRole
	sharing bool

	scanMu    sync.Mutex
	scanCache []ScanResult
}

func (b *Backend) cli() nmcli { return nmcli{r: b.Run} }

var _ netctl.Backend = (*Backend)(nil)

func connected(state string) bool { return strings.HasPrefix(state, "100") }

func (b *Backend) Status(ctx context.Context) (netctl.Status, error) {
	var st netctl.Status
	n := b.cli()
	if b.WifiDev != "" {
		st.Wifi.Device = b.WifiDev
		d, err := n.device(ctx, b.WifiDev)
		switch {
		case err != nil:
			st.Wifi.State = netctl.WifiUnavailable
		case strings.Contains(d.State, "unavailable") || strings.Contains(d.State, "unmanaged"):
			st.Wifi.Present = true
			st.Wifi.State = netctl.WifiUnavailable
		default:
			st.Wifi.Present = true
			st.Wifi.Addr = d.IPv4
			st.Wifi.State = netctl.WifiOff
			if d.Connection != "" {
				mode, ssid, err := n.wifiProfile(ctx, d.Connection)
				if err == nil {
					st.Wifi.SSID = ssid
					switch {
					case !connected(d.State):
						st.Wifi.State = netctl.WifiConnecting
					case mode == "ap":
						st.Wifi.State = netctl.WifiAP
					default:
						st.Wifi.State = netctl.WifiClient
					}
				}
			}
		}
		// "unavailable" (e.g. rfkill) is still a present device we can't use.
		if st.Wifi.State == netctl.WifiUnavailable {
			st.Wifi.Present = false
		}
	}
	if b.EthDev != "" {
		d, err := n.device(ctx, b.EthDev)
		if err == nil && !strings.Contains(d.State, "unmanaged") {
			st.Ethernet = netctl.EthStatus{Present: true, Device: b.EthDev, Addr: d.IPv4,
				Carrier: !strings.Contains(d.State, "unavailable")}
		}
	}
	if b.Firewall != nil {
		st.Sharing, _ = b.Firewall.SharingActive(ctx)
	}
	return st, nil
}

func (b *Backend) Snapshot(ctx context.Context) (netctl.Snapshot, error) {
	st, err := b.Status(ctx)
	if err != nil {
		return netctl.Snapshot{}, err
	}
	snap := netctl.Snapshot{Wifi: st.Wifi.State, SSID: st.Wifi.SSID, Sharing: st.Sharing, Profiles: map[string]string{}}
	if snap.Wifi == netctl.WifiConnecting {
		snap.Wifi = netctl.WifiOff // half-up isn't a state worth restoring
	}
	for _, dev := range []string{b.WifiDev, b.EthDev} {
		if dev == "" {
			continue
		}
		if d, err := b.cli().device(ctx, dev); err == nil && d.Connection != "" {
			snap.Profiles[dev] = d.Connection
		}
	}
	return snap, nil
}

func (b *Backend) Restore(ctx context.Context, s netctl.Snapshot) error {
	prof := s.Profiles[b.WifiDev]
	if prof == "" {
		return errors.New("snapshot has no Wi-Fi profile to restore")
	}
	role := firewall.WifiRoleUpstream
	if s.Wifi == netctl.WifiAP {
		role = firewall.WifiRoleAP
	}
	// Firewall first when going upstream (never be exposed un-firewalled);
	// last when going to AP (so the AP subnet is trusted once it's up).
	if role == firewall.WifiRoleUpstream {
		if err := b.applyUntrusted(ctx, s.Sharing); err != nil {
			return err
		}
	}
	if err := b.activateWifi(ctx, prof); err != nil {
		return err
	}
	return b.applyFirewall(ctx, role, s.Sharing && role == firewall.WifiRoleUpstream)
}

func (b *Backend) EnsureEthernet(ctx context.Context, e netctl.EthSpec) error {
	if b.EthDev == "" {
		return errors.New("no Ethernet device configured")
	}
	n := b.cli()
	profs, err := n.profiles(ctx)
	if err != nil {
		return err
	}
	props := []string{
		"connection.interface-name", b.EthDev,
		"connection.autoconnect", "yes",
		"ipv4.method", "shared",
		"ipv4.addresses", e.Address,
		"ipv6.method", "disabled",
	}
	if err := n.upsert(ctx, profs[ProfileEth], ProfileEth, []string{"type", "ethernet"}, props); err != nil {
		return err
	}
	d, err := n.device(ctx, b.EthDev)
	if err != nil {
		return err
	}
	if strings.Contains(d.State, "unavailable") {
		return nil // no cable: autoconnect activates it when one is plugged in
	}
	if d.Connection == ProfileEth && connected(d.State) {
		// Reapply picks up address changes without dropping the link.
		_, err = n.run(ctx, "device", "reapply", b.EthDev)
		if err == nil {
			return nil
		}
	}
	_, err = n.run(ctx, "--wait", "20", "connection", "up", "id", ProfileEth)
	return err
}

func (b *Backend) StartAP(ctx context.Context, ap netctl.APSpec) error {
	if b.WifiDev == "" {
		return errors.New("no Wi-Fi device configured")
	}
	name := ProfileAP
	if ap.Recovery {
		name = ProfileRecovery
	}
	n := b.cli()
	profs, err := n.profiles(ctx)
	if err != nil {
		return err
	}
	ch := "0"
	if ap.Channel > 0 {
		ch = fmt.Sprint(ap.Channel)
	}
	props := []string{
		"connection.interface-name", b.WifiDev,
		"connection.autoconnect", "no",
		"802-11-wireless.ssid", ap.SSID,
		"802-11-wireless.mode", "ap",
		"802-11-wireless.band", "bg",
		"802-11-wireless.channel", ch,
		"802-11-wireless-security.key-mgmt", "wpa-psk",
		"802-11-wireless-security.proto", "rsn",
		"802-11-wireless-security.pairwise", "ccmp",
		"802-11-wireless-security.group", "ccmp",
		"802-11-wireless-security.pmf", "disable",
		"ipv4.method", "shared",
		"ipv4.addresses", ap.Address,
		"ipv6.method", "disabled",
	}
	if err := n.upsert(ctx, profs[name], name, []string{"type", "wifi"}, props); err != nil {
		return err
	}
	if err := n.setPSK(ctx, name, ap.PSK); err != nil {
		return fmt.Errorf("setting AP password: %w", err)
	}
	if err := b.activateWifi(ctx, name); err != nil {
		return err
	}
	return b.applyFirewall(ctx, firewall.WifiRoleAP, false)
}

func (b *Backend) JoinWifi(ctx context.Context, c netctl.ClientSpec) error {
	if b.WifiDev == "" {
		return errors.New("no Wi-Fi device configured")
	}
	// The new network is untrusted until proven otherwise: firewall first.
	if err := b.applyUntrusted(ctx, false); err != nil {
		return err
	}
	n := b.cli()
	profs, err := n.profiles(ctx)
	if err != nil {
		return err
	}
	name := ClientProfile(c.SSID)
	exists := profs[name]
	if !exists && c.PSK == "" {
		// Open network.
		if err := n.upsert(ctx, false, name, []string{"type", "wifi"}, []string{
			"connection.interface-name", b.WifiDev, "802-11-wireless.ssid", c.SSID,
			"802-11-wireless.mode", "infrastructure", "ipv6.method", "auto",
		}); err != nil {
			return err
		}
	} else if c.PSK != "" {
		if err := n.upsert(ctx, exists, name, []string{"type", "wifi"}, []string{
			"connection.interface-name", b.WifiDev, "802-11-wireless.ssid", c.SSID,
			"802-11-wireless.mode", "infrastructure",
			"802-11-wireless-security.key-mgmt", "wpa-psk", "ipv6.method", "auto",
		}); err != nil {
			return err
		}
		if err := n.setPSK(ctx, name, c.PSK); err != nil {
			return fmt.Errorf("saving Wi-Fi password: %w", err)
		}
	}
	// Best effort: the radio may not have scanned while it was an AP.
	n.run(ctx, "device", "wifi", "rescan", "ifname", b.WifiDev, "ssid", c.SSID)
	if err := b.activateWifi(ctx, name); err != nil {
		return err
	}
	// Now that we know which network we're on, open admin access if the
	// owner trusts it.
	if b.Trusted != nil {
		return b.applyFirewall(ctx, firewall.WifiRoleUpstream, false)
	}
	return nil
}

// activateWifi brings a profile up and makes it the only CraftBox Wi-Fi
// profile that autoconnects, so the box comes back in the same mode after
// a reboot.
func (b *Backend) activateWifi(ctx context.Context, name string) error {
	n := b.cli()
	if _, err := n.run(ctx, "--wait", "45", "connection", "up", "id", name, "ifname", b.WifiDev); err != nil {
		return err
	}
	profs, err := n.profiles(ctx)
	if err != nil {
		return err
	}
	if _, err := n.run(ctx, "connection", "modify", "id", name, "connection.autoconnect", "yes"); err != nil {
		return err
	}
	for p := range profs {
		if p == ProfileEth || p == name || !strings.HasPrefix(p, "craftbox-") {
			continue
		}
		if _, err := n.run(ctx, "connection", "modify", "id", p, "connection.autoconnect", "no"); err != nil {
			return err
		}
	}
	return nil
}

func (b *Backend) StopWifi(ctx context.Context) error {
	_, err := b.cli().run(ctx, "device", "disconnect", b.WifiDev)
	return err
}

func (b *Backend) SetSharing(ctx context.Context, on bool) error {
	b.mu.Lock()
	role := b.wifiAs
	b.mu.Unlock()
	if role == "" {
		role = b.currentRole(ctx)
	}
	if on && role != firewall.WifiRoleUpstream {
		return errors.New("internet sharing needs Wi-Fi joined to an upstream network")
	}
	return b.applyFirewall(ctx, role, on)
}

func (b *Backend) currentRole(ctx context.Context) firewall.WifiRole {
	st, _ := b.Status(ctx)
	switch st.Wifi.State {
	case netctl.WifiAP:
		return firewall.WifiRoleAP
	case netctl.WifiUnavailable:
		return firewall.WifiRoleNone
	}
	return firewall.WifiRoleUpstream
}

func (b *Backend) applyFirewall(ctx context.Context, role firewall.WifiRole, sharing bool) error {
	return b.applyFirewallTrust(ctx, role, sharing, true)
}

// applyUntrusted is used right before joining a network: whatever network
// the radio is still on, the one it is about to join gets no admin access
// until it is connected and checked.
func (b *Backend) applyUntrusted(ctx context.Context, sharing bool) error {
	return b.applyFirewallTrust(ctx, firewall.WifiRoleUpstream, sharing, false)
}

func (b *Backend) applyFirewallTrust(ctx context.Context, role firewall.WifiRole, sharing, allowTrust bool) error {
	if b.Firewall == nil {
		return nil
	}
	p := b.FirewallBase
	p.WifiDev, p.EthDev, p.WifiAs, p.Sharing = b.WifiDev, b.EthDev, role, sharing
	if allowTrust && role == firewall.WifiRoleUpstream && b.Trusted != nil && !p.AdminOnUpstream {
		if st, err := b.Status(ctx); err == nil && st.Wifi.State == netctl.WifiClient {
			p.AdminOnUpstream = b.Trusted(st.Wifi.SSID)
		}
	}
	if err := b.Firewall.Apply(ctx, p); err != nil {
		return err
	}
	b.mu.Lock()
	b.wifiAs, b.sharing = role, sharing
	b.mu.Unlock()
	return nil
}

// ApplyCurrentFirewall installs the firewall for whatever Wi-Fi is doing
// now. Called at daemon start.
func (b *Backend) ApplyCurrentFirewall(ctx context.Context) error {
	role := b.currentRole(ctx)
	sharing := false
	if b.Firewall != nil {
		sharing, _ = b.Firewall.SharingActive(ctx)
	}
	return b.applyFirewall(ctx, role, sharing && role == firewall.WifiRoleUpstream)
}

// Scan lists nearby networks.
// ScanTimeout bounds a live Wi-Fi scan.
const ScanTimeout = 20 * time.Second

// Scan lists nearby networks. A single radio can't scan while it is
// hosting CraftBox's access point, so in AP mode this returns the networks
// remembered from the last real scan, marked Cached, instead of hanging.
func (b *Backend) Scan(ctx context.Context) ([]ScanResult, error) {
	if b.currentRole(ctx) == firewall.WifiRoleAP {
		return b.cachedScan(), nil
	}
	sctx, cancel := context.WithTimeout(ctx, ScanTimeout)
	defer cancel()
	out, err := b.cli().run(sctx, "-t", "-f", "IN-USE,SSID,SIGNAL,SECURITY", "device", "wifi", "list", "ifname", b.WifiDev, "--rescan", "yes")
	if err != nil {
		if c := b.cachedScan(); len(c) > 0 {
			return c, nil
		}
		return nil, err
	}
	res := b.withoutOwn(parseScan(out))
	b.saveScan(res)
	return res, nil
}

func (b *Backend) withoutOwn(rs []ScanResult) []ScanResult {
	out := rs[:0:0]
	for _, r := range rs {
		if !slices.Contains(b.OwnSSIDs, r.SSID) {
			out = append(out, r)
		}
	}
	return out
}

func (b *Backend) saveScan(rs []ScanResult) {
	b.scanMu.Lock()
	defer b.scanMu.Unlock()
	b.scanCache = slices.Clone(rs)
	if b.ScanCachePath != "" {
		if data, err := json.Marshal(rs); err == nil {
			os.WriteFile(b.ScanCachePath, data, 0o600)
		}
	}
}

func (b *Backend) cachedScan() []ScanResult {
	b.scanMu.Lock()
	defer b.scanMu.Unlock()
	if b.scanCache == nil && b.ScanCachePath != "" {
		if data, err := os.ReadFile(b.ScanCachePath); err == nil {
			json.Unmarshal(data, &b.scanCache)
		}
	}
	out := make([]ScanResult, 0, len(b.scanCache))
	for _, r := range b.scanCache {
		r.Cached, r.InUse = true, false
		out = append(out, r)
	}
	return b.withoutOwn(out)
}

// Forget deletes the saved profile for a client SSID.
func (b *Backend) Forget(ctx context.Context, ssid string) error {
	_, err := b.cli().run(ctx, "connection", "delete", "id", ClientProfile(ssid))
	return err
}

// ReadOnly reports whether an nmcli/nft invocation only reads state; used
// so dry-run mode can plan against real status.
func ReadOnly(c execx.Cmd) bool {
	if c.Path == firewall.NftPath {
		return len(c.Args) > 0 && c.Args[0] == "list"
	}
	if c.Path != NmcliPath {
		return false
	}
	a := strings.Join(c.Args, " ")
	if strings.Contains(a, "device wifi list") {
		return true
	}
	for _, verb := range []string{"connection show", "device show", "device status", "general"} {
		if strings.Contains(a, verb) && !strings.Contains(a, "modify") && !strings.Contains(a, " up ") {
			return true
		}
	}
	return false
}
