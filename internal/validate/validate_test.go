package validate

import (
	"strings"
	"testing"
)

func TestSSID(t *testing.T) {
	good := []string{"CraftBox", "Airbnb Guest 5G", "a", strings.Repeat("x", 32), "café wifi"}
	bad := []string{"", strings.Repeat("x", 33), "evil\nssid", "nul\x00", " lead", "trail ", "bad\xff", "tab\there", "del\x7f"}
	for _, s := range good {
		if err := SSID(s); err != nil {
			t.Errorf("SSID(%q) = %v, want ok", s, err)
		}
	}
	for _, s := range bad {
		if err := SSID(s); err == nil {
			t.Errorf("SSID(%q) = nil, want error", s)
		}
	}
}

func TestPSK(t *testing.T) {
	good := []string{"password", "12345678", strings.Repeat("a", 63), strings.Repeat("aF0", 21) + "a", "with space and !@#$%"}
	bad := []string{"", "short", strings.Repeat("a", 64) + "g", strings.Repeat("a", 65), "new\nline12", "ünïcödé123", "tab\tpassword", " leading1", "trailing1 "}
	for _, p := range good {
		if err := PSK(p); err != nil {
			t.Errorf("PSK(len %d) = %v, want ok", len(p), err)
		}
	}
	for _, p := range bad {
		if err := PSK(p); err == nil {
			t.Errorf("PSK(%q) = nil, want error", p)
		}
	}
	if err := OptionalPSK(""); err != nil {
		t.Errorf("OptionalPSK(\"\") = %v", err)
	}
}

func TestPSKErrorDoesNotLeakSecret(t *testing.T) {
	secret := "hunter\x01hunter"
	err := PSK(secret)
	if err == nil || strings.Contains(err.Error(), "hunter") {
		t.Fatalf("error must not echo the password: %v", err)
	}
}

func TestHostname(t *testing.T) {
	for _, h := range []string{"craftbox", "nuc-1", "a"} {
		if err := Hostname(h); err != nil {
			t.Errorf("Hostname(%q) = %v", h, err)
		}
	}
	for _, h := range []string{"", "-x", "x-", "Upper", "has.dot", "under_score", strings.Repeat("a", 64), "x;rm -rf"} {
		if err := Hostname(h); err == nil {
			t.Errorf("Hostname(%q) = nil, want error", h)
		}
	}
}

func TestIPv4Prefix(t *testing.T) {
	if _, err := IPv4Prefix("10.42.0.1/24"); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"10.42.0.0/24", "8.8.8.8/24", "10.42.0.1", "fd00::1/64", "10.0.0.1/8", "10.0.0.1/31", "garbage"} {
		if _, err := IPv4Prefix(s); err == nil {
			t.Errorf("IPv4Prefix(%q) = nil, want error", s)
		}
	}
}

func TestMAC(t *testing.T) {
	m, err := MAC("F4:4D:30:65:25:B4")
	if err != nil || m != "f4:4d:30:65:25:b4" {
		t.Fatalf("MAC = %q, %v", m, err)
	}
	if _, err := MAC("nope"); err == nil {
		t.Fatal("want error")
	}
}

func TestPortAndChannel(t *testing.T) {
	if Port(25565) != nil || Port(0) == nil || Port(70000) == nil {
		t.Fatal("port validation wrong")
	}
	if Channel24(0) != nil || Channel24(6) != nil || Channel24(14) == nil || Channel24(-1) == nil {
		t.Fatal("channel validation wrong")
	}
}
