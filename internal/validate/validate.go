// Package validate checks untrusted user input before it reaches any
// privileged operation. Every function returns a descriptive error that is
// safe to show in the UI (it never echoes secret values).
package validate

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"unicode/utf8"
)

// SSID validates an 802.11 SSID: 1–32 bytes, valid UTF-8, no control
// characters. Leading/trailing spaces are rejected because they are almost
// always a copy/paste mistake and are invisible in UIs.
func SSID(s string) error {
	if s == "" {
		return errors.New("SSID must not be empty")
	}
	if len(s) > 32 {
		return fmt.Errorf("SSID is %d bytes; the maximum is 32", len(s))
	}
	if !utf8.ValidString(s) {
		return errors.New("SSID must be valid UTF-8")
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return errors.New("SSID must not contain control characters")
		}
	}
	if strings.TrimSpace(s) != s {
		return errors.New("SSID must not start or end with whitespace")
	}
	return nil
}

// PSK validates a WPA2/WPA3-Personal passphrase: 8–63 printable ASCII
// characters, or exactly 64 hex digits (raw key).
func PSK(p string) error {
	if len(p) == 64 && isHex(p) {
		return nil
	}
	if len(p) < 8 || len(p) > 63 {
		return errors.New("Wi-Fi password must be 8–63 characters (or 64 hex digits)")
	}
	for i := 0; i < len(p); i++ {
		if p[i] < 0x20 || p[i] > 0x7e {
			return errors.New("Wi-Fi password must contain only printable ASCII characters")
		}
	}
	// NetworkManager's tooling trims surrounding spaces, which would silently
	// store a different password; refuse instead.
	if p[0] == ' ' || p[len(p)-1] == ' ' {
		return errors.New("Wi-Fi password must not start or end with a space")
	}
	return nil
}

// OptionalPSK allows an empty password (open network) or a valid PSK.
func OptionalPSK(p string) error {
	if p == "" {
		return nil
	}
	return PSK(p)
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

// Hostname validates a single DNS label suitable for a static hostname and
// an mDNS name (<label>.local).
func Hostname(h string) error {
	if h == "" || len(h) > 63 {
		return errors.New("hostname must be 1–63 characters")
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		ok := c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-'
		if !ok {
			return errors.New("hostname may contain only lowercase letters, digits and '-'")
		}
	}
	if h[0] == '-' || h[len(h)-1] == '-' {
		return errors.New("hostname must not start or end with '-'")
	}
	return nil
}

// IPv4Prefix validates an address in CIDR form such as 10.42.0.1/24 and
// returns it parsed. The address must be a private (RFC 1918) host address.
func IPv4Prefix(s string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("invalid address %q: want CIDR like 10.42.0.1/24", s)
	}
	if !p.Addr().Is4() {
		return netip.Prefix{}, fmt.Errorf("address %q must be IPv4", s)
	}
	if !p.Addr().IsPrivate() {
		return netip.Prefix{}, fmt.Errorf("address %q must be in a private range", s)
	}
	if p.Bits() < 16 || p.Bits() > 30 {
		return netip.Prefix{}, fmt.Errorf("address %q: prefix length must be /16–/30", s)
	}
	if p.Addr() == p.Masked().Addr() {
		return netip.Prefix{}, fmt.Errorf("address %q is a network address, not a host address", s)
	}
	return p, nil
}

// MAC validates and normalises a hardware address to lowercase colon form.
func MAC(s string) (string, error) {
	hw, err := net.ParseMAC(s)
	if err != nil || len(hw) != 6 {
		return "", fmt.Errorf("invalid MAC address %q", s)
	}
	return hw.String(), nil
}

// Port validates a TCP/UDP port number.
func Port(p int) error {
	if p < 1 || p > 65535 {
		return fmt.Errorf("port %d out of range 1–65535", p)
	}
	return nil
}

// Channel validates a 2.4 GHz channel (0 means automatic).
func Channel24(c int) error {
	if c < 0 || c > 13 {
		return fmt.Errorf("channel %d invalid: 2.4 GHz channels are 1–13 (0 = auto)", c)
	}
	return nil
}
