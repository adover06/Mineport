package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDefaultIsValid(t *testing.T) {
	c := Default()
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestLoadMissingFileGivesDefaults(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "nope.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if c.AP.SSID != "CraftBox" {
		t.Fatalf("got %q", c.AP.SSID)
	}
}

func TestLoadOverridesAndDurations(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.yaml")
	os.WriteFile(p, []byte(`
hostname: mybox
ap:
  ssid: "Road Trip"
fallback:
  verify_timeout: 60s
interfaces:
  wifi_mac: 00:C2:C6:F2:2B:DC
`), 0o644)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Hostname != "mybox" || c.AP.SSID != "Road Trip" || c.Fallback.VerifyTimeout.Duration != time.Minute {
		t.Fatalf("unexpected %+v", c)
	}
	if c.Minecraft.Port != 25565 {
		t.Fatal("defaults lost")
	}
}

func TestValidateCollectsErrors(t *testing.T) {
	c := Default()
	c.Hostname = "Bad Host"
	c.AP.SSID = ""
	c.Ethernet.Address = "10.42.1.5/24" // overlaps AP
	c.Minecraft.Dir = "relative"
	err := c.Validate()
	if err == nil {
		t.Fatal("want error")
	}
	for _, want := range []string{"hostname", "ap.ssid", "overlaps", "minecraft.dir"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q: %v", want, err)
		}
	}
}

func TestSecretsPermissions(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "secrets.yaml")
	if err := SaveSecrets(p, Secrets{APPSK: "correcthorse", FallbackPSK: "batterystaple"}); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %o", fi.Mode().Perm())
	}
	s, err := LoadSecrets(p)
	if err != nil || s.APPSK != "correcthorse" {
		t.Fatalf("%+v %v", s, err)
	}
	os.Chmod(p, 0o644)
	if _, err := LoadSecrets(p); err == nil {
		t.Fatal("world-readable secrets must be refused")
	}
}

func TestSecretsInvalidPSKNotEchoed(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.yaml")
	os.WriteFile(p, []byte("ap_psk: short\n"), 0o600)
	_, err := LoadSecrets(p)
	if err == nil || strings.Contains(err.Error(), "short\n") {
		t.Fatalf("got %v", err)
	}
}
