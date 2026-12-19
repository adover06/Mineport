// Package firewall renders and applies CraftBox's nftables policy.
//
// The whole table is replaced atomically on every change (`nft -f -`), so
// the firewall is never half-updated. Existing connections (including the
// admin's SSH session) are kept by the conntrack "established" rule.
package firewall

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/adover06/mineport/internal/execx"
)

const (
	NftPath = "/usr/sbin/nft"
	Table   = "craftbox"

	markShareOn  = "craftbox-share-on"
	markShareOff = "craftbox-share-off"
)

// WifiRole says whether the Wi-Fi interface is CraftBox's own AP (trusted)
// or a client of someone else's network (untrusted upstream).
type WifiRole string

const (
	WifiRoleAP       WifiRole = "ap"
	WifiRoleUpstream WifiRole = "upstream"
	WifiRoleNone     WifiRole = "none"
)

// Policy is everything that determines the ruleset.
type Policy struct {
	WifiDev string
	EthDev  string
	WifiAs  WifiRole
	Sharing bool // NAT/forward Ethernet clients out via upstream Wi-Fi

	ExtraTrusted []string // e.g. wg0

	SSHPort       int
	WebPort       int
	MinecraftPort int

	MinecraftOnUpstream bool // players on the home/Airbnb LAN may join
	AdminOnUpstream     bool // web UI + SSH on the upstream LAN (default off)
	UpstreamUDPPorts    []int
}

func ifset(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = fmt.Sprintf("%q", n)
	}
	return "{ " + strings.Join(q, ", ") + " }"
}

func portset(ps []int) string {
	s := make([]string, len(ps))
	for i, p := range ps {
		s[i] = fmt.Sprint(p)
	}
	return "{ " + strings.Join(s, ", ") + " }"
}

func validIfname(n string) bool {
	if n == "" || len(n) > 15 {
		return false
	}
	for _, c := range n {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// Render returns the nft script for p. It errors on anything that could
// produce an invalid or unexpectedly permissive ruleset.
func Render(p Policy) (string, error) {
	var trusted []string
	add := func(n string) error {
		if !validIfname(n) {
			return fmt.Errorf("invalid interface name %q", n)
		}
		if !slices.Contains(trusted, n) {
			trusted = append(trusted, n)
		}
		return nil
	}
	if p.EthDev != "" {
		if err := add(p.EthDev); err != nil {
			return "", err
		}
	}
	if p.WifiDev != "" && !validIfname(p.WifiDev) {
		return "", fmt.Errorf("invalid interface name %q", p.WifiDev)
	}
	if p.WifiAs == WifiRoleAP && p.WifiDev != "" {
		add(p.WifiDev)
	}
	for _, n := range p.ExtraTrusted {
		if n == p.WifiDev && p.WifiAs == WifiRoleUpstream {
			return "", fmt.Errorf("%s cannot be both trusted and upstream", n)
		}
		if err := add(n); err != nil {
			return "", err
		}
	}
	for _, port := range append([]int{p.SSHPort, p.WebPort, p.MinecraftPort}, p.UpstreamUDPPorts...) {
		if port < 1 || port > 65535 {
			return "", fmt.Errorf("invalid port %d", port)
		}
	}
	admin := portset([]int{p.SSHPort, p.WebPort})

	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	// "add + delete + define" replaces the table atomically in one transaction.
	w("add table inet %s", Table)
	w("delete table inet %s", Table)
	w("table inet %s {", Table)
	w("  chain input {")
	w("    type filter hook input priority filter; policy drop;")
	w("    ct state established,related accept")
	w("    ct state invalid drop")
	w("    iif lo accept")
	w("    meta l4proto { icmp, ipv6-icmp } accept")
	if len(trusted) > 0 {
		w("    iifname %s jump trusted", ifset(trusted))
	}
	if p.WifiAs == WifiRoleUpstream && p.WifiDev != "" {
		w("    iifname %q jump upstream", p.WifiDev)
	}
	w("  }")
	w("  chain trusted {")
	w("    tcp dport %s accept comment \"admin\"", admin)
	w("    tcp dport %d accept comment \"minecraft\"", p.MinecraftPort)
	w("    udp dport { 53, 67, 5353 } accept comment \"dns dhcp mdns\"")
	w("    tcp dport 53 accept")
	w("    udp dport 546 accept comment \"dhcpv6\"")
	w("  }")
	w("  chain upstream {")
	w("    udp sport 67 udp dport 68 accept comment \"dhcp client\"")
	w("    udp dport 5353 accept comment \"mdns\"")
	if p.MinecraftOnUpstream {
		w("    tcp dport %d accept comment \"minecraft\"", p.MinecraftPort)
	}
	if p.AdminOnUpstream {
		w("    tcp dport %s accept comment \"admin (allow_on_upstream)\"", admin)
	}
	if len(p.UpstreamUDPPorts) > 0 {
		w("    udp dport %s accept comment \"configured udp\"", portset(p.UpstreamUDPPorts))
	}
	w("  }")
	w("  chain forward {")
	w("    type filter hook forward priority filter; policy accept;")
	if p.EthDev != "" && p.WifiDev != "" {
		if p.Sharing && p.WifiAs == WifiRoleUpstream {
			w("    iifname %q oifname %q accept comment %q", p.EthDev, p.WifiDev, markShareOn)
			w("    iifname %q oifname %q ct state established,related accept", p.WifiDev, p.EthDev)
			w("    iifname %q oifname %q drop", p.WifiDev, p.EthDev)
		} else {
			w("    iifname { %q, %q } oifname { %q, %q } drop comment %q", p.EthDev, p.WifiDev, p.EthDev, p.WifiDev, markShareOff)
		}
	}
	w("  }")
	w("}")
	return b.String(), nil
}

// Firewall applies policies via nft and remembers the last one.
type Firewall struct {
	Run execx.Runner

	mu   sync.Mutex
	last *Policy
}

func (f *Firewall) Apply(ctx context.Context, p Policy) error {
	script, err := Render(p)
	if err != nil {
		return err
	}
	if _, err := f.Run.Run(ctx, execx.Cmd{Path: NftPath, Args: []string{"-f", "-"}, Stdin: []byte(script)}); err != nil {
		return fmt.Errorf("nft: %w", err)
	}
	f.mu.Lock()
	f.last = &p
	f.mu.Unlock()
	return nil
}

// Last returns the most recently applied policy, if any.
func (f *Firewall) Last() (Policy, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.last == nil {
		return Policy{}, false
	}
	return *f.last, true
}

// SharingActive reads the live ruleset (so it is correct after a restart).
func (f *Firewall) SharingActive(ctx context.Context) (bool, error) {
	res, err := f.Run.Run(ctx, execx.Cmd{Path: NftPath, Args: []string{"list", "chain", "inet", Table, "forward"}})
	if err != nil {
		return false, nil // table absent: no sharing
	}
	return strings.Contains(string(res.Stdout), markShareOn), nil
}
