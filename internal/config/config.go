// Package config loads and validates CraftBox configuration.
//
// Two files are used:
//
//	/etc/craftbox/craftbox.yaml  (0644/0640) – non-secret settings
//	/etc/craftbox/secrets.yaml   (0600)      – Wi-Fi AP passwords (root only)
//
// Neither file lives in the Git repository; config/craftbox.example.yaml is a
// documented template.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/adover06/mineport/internal/validate"
)

const (
	DefaultPath        = "/etc/craftbox/craftbox.yaml"
	DefaultSecretsPath = "/etc/craftbox/secrets.yaml"
)

type Config struct {
	Hostname   string     `yaml:"hostname"`
	Interfaces Interfaces `yaml:"interfaces"`
	AP         AP         `yaml:"ap"`
	Ethernet   Ethernet   `yaml:"ethernet"`
	Fallback   Fallback   `yaml:"fallback"`
	Management Management `yaml:"management"`
	Minecraft  Minecraft  `yaml:"minecraft"`
	Backup     Backup     `yaml:"backup"`
	Web        Web        `yaml:"web"`
	StateDir   string     `yaml:"state_dir"`
}

// Interfaces pins NICs by MAC address. Empty means "auto-detect": the first
// wireless NIC and the first physical Ethernet NIC found in sysfs.
type Interfaces struct {
	WifiMAC     string `yaml:"wifi_mac"`
	EthernetMAC string `yaml:"ethernet_mac"`
}

type AP struct {
	SSID    string `yaml:"ssid"`
	Channel int    `yaml:"channel"` // 2.4 GHz; 0 = auto
	Address string `yaml:"address"` // CIDR of the NUC on the AP network
	Country string `yaml:"country"` // ISO 3166 regulatory domain, e.g. US
}

type Ethernet struct {
	Address string `yaml:"address"` // CIDR of the NUC on the Ethernet port
	// ShareInternet enables NAT from the upstream Wi-Fi to Ethernet in SHARE mode.
	ShareInternet bool `yaml:"share_internet"`
}

type Fallback struct {
	// SSID of the recovery AP. Password comes from secrets.fallback_psk.
	SSID string `yaml:"ssid"`
	// VerifyTimeout is how long a new mode may take to come up.
	VerifyTimeout Duration `yaml:"verify_timeout"`
	// ConfirmTimeout is the dead-man window in which the admin must confirm
	// a change that may have disconnected their browser.
	ConfirmTimeout Duration `yaml:"confirm_timeout"`
	// RecoveryFlag: if this file exists at boot, CraftBox enters FALLBACK.
	RecoveryFlag string `yaml:"recovery_flag"`
	// AutoRoadtrip: if the joined Wi-Fi is missing at boot, or gone this
	// long while running, switch to ROADTRIP (CraftBox's own Wi-Fi). 0 = off.
	AutoRoadtrip Duration `yaml:"auto_roadtrip"`
}

type Management struct {
	// TrustedInterfaces are extra interfaces (by name) on which the web UI and
	// SSH are allowed, e.g. a WireGuard tunnel. AP and Ethernet are always trusted.
	TrustedInterfaces []string `yaml:"trusted_interfaces"`
	// AllowOnUpstream exposes the admin UI on the upstream Wi-Fi network.
	// Off by default: Airbnb/public Wi-Fi is untrusted.
	AllowOnUpstream bool `yaml:"allow_on_upstream"`
}

type Minecraft struct {
	Dir            string `yaml:"dir"`
	ComposeFile    string `yaml:"compose_file"`
	Port           int    `yaml:"port"`
	ExposeUpstream bool   `yaml:"expose_upstream"`
	// OnlineMode=false disables Mojang account verification. Only for
	// trusted private networks with no Internet; see docs/offline.md.
	OnlineMode bool `yaml:"online_mode"`
}

type Backup struct {
	Dir  string `yaml:"dir"`
	Keep int    `yaml:"keep"`
	// AutoEvery takes an automatic checkpoint of the world being played this
	// often while players are online; 0 disables. KeepAuto of them are kept.
	AutoEvery Duration `yaml:"auto_every"`
	KeepAuto  int      `yaml:"keep_auto"`
}

type Web struct {
	Listen string `yaml:"listen"` // e.g. ":80"
	// PasswordFile holds the admin password hash. It belongs to the
	// unprivileged craftbox user; set it with `craftboxctl web passwd`.
	PasswordFile string `yaml:"password_file"`
	// ClientDir holds files players can download without logging in
	// (the Prism Launcher pack) from http://<box>/join.html.
	ClientDir string `yaml:"client_dir"`
}

// Secrets live in a separate root/craftbox-only file.
type Secrets struct {
	APPSK        string `yaml:"ap_psk"`
	FallbackPSK  string `yaml:"fallback_psk"`
	RCONPassword string `yaml:"rcon_password"`
}

// Duration is a time.Duration that marshals as "90s" in YAML.
type Duration struct{ time.Duration }

func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	v, err := time.ParseDuration(n.Value)
	if err != nil {
		return fmt.Errorf("invalid duration %q", n.Value)
	}
	d.Duration = v
	return nil
}

func (d Duration) MarshalYAML() (any, error) { return d.String(), nil }

// Default returns a configuration that works out of the box.
func Default() Config {
	return Config{
		Hostname: "craftbox",
		AP: AP{
			SSID:    "CraftBox",
			Address: "10.42.1.1/24",
			Country: "US",
		},
		Ethernet: Ethernet{Address: "10.42.0.1/24", ShareInternet: true},
		Fallback: Fallback{
			SSID:           "CraftBox-Recovery",
			VerifyTimeout:  Duration{45 * time.Second},
			ConfirmTimeout: Duration{120 * time.Second},
			RecoveryFlag:   "/boot/craftbox-recover",
			AutoRoadtrip:   Duration{3 * time.Minute},
		},
		Minecraft: Minecraft{
			Dir:         "/srv/craftbox/minecraft",
			ComposeFile: "/srv/craftbox/compose.yaml",
			Port:        25565,
			OnlineMode:  true,
		},
		Backup:   Backup{Dir: "/srv/craftbox/backups", Keep: 20, AutoEvery: Duration{20 * time.Minute}, KeepAuto: 12},
		Web:      Web{Listen: ":80", PasswordFile: "/var/lib/craftbox-web/admin.json", ClientDir: "/srv/craftbox/client"},
		StateDir: "/var/lib/craftbox",
	}
}

// Load reads path on top of Default(). A missing file yields defaults.
func Load(path string) (Config, error) {
	c := Default()
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, c.Validate()
	}
	if err != nil {
		return c, err
	}
	if err := yaml.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	if err := c.Validate(); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

func (c *Config) Validate() error {
	var errs []error
	add := func(field string, err error) {
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", field, err))
		}
	}
	add("hostname", validate.Hostname(c.Hostname))
	add("ap.ssid", validate.SSID(c.AP.SSID))
	add("ap.channel", validate.Channel24(c.AP.Channel))
	add("fallback.ssid", validate.SSID(c.Fallback.SSID))
	apNet, err := validate.IPv4Prefix(c.AP.Address)
	add("ap.address", err)
	ethNet, err2 := validate.IPv4Prefix(c.Ethernet.Address)
	add("ethernet.address", err2)
	if err == nil && err2 == nil && apNet.Masked().Overlaps(ethNet.Masked()) {
		add("ethernet.address", errors.New("overlaps ap.address subnet"))
	}
	if len(c.AP.Country) != 2 {
		add("ap.country", errors.New("must be a 2-letter country code"))
	}
	for _, f := range []struct {
		name string
		v    string
	}{{"interfaces.wifi_mac", c.Interfaces.WifiMAC}, {"interfaces.ethernet_mac", c.Interfaces.EthernetMAC}} {
		if f.v != "" {
			_, err := validate.MAC(f.v)
			add(f.name, err)
		}
	}
	add("minecraft.port", validate.Port(c.Minecraft.Port))
	for _, p := range []struct{ name, v string }{
		{"minecraft.dir", c.Minecraft.Dir}, {"minecraft.compose_file", c.Minecraft.ComposeFile},
		{"backup.dir", c.Backup.Dir}, {"state_dir", c.StateDir},
		{"web.password_file", c.Web.PasswordFile}, {"web.client_dir", c.Web.ClientDir},
	} {
		if !filepath.IsAbs(p.v) {
			add(p.name, errors.New("must be an absolute path"))
		}
	}
	if c.Fallback.VerifyTimeout.Duration < 5*time.Second {
		add("fallback.verify_timeout", errors.New("must be at least 5s"))
	}
	if c.Fallback.ConfirmTimeout.Duration < 30*time.Second {
		add("fallback.confirm_timeout", errors.New("must be at least 30s"))
	}
	if c.Backup.Keep < 1 {
		add("backup.keep", errors.New("must be at least 1"))
	}
	return errors.Join(errs...)
}

// LoadSecrets reads the secrets file and refuses it if it is readable by
// group or others.
func LoadSecrets(path string) (Secrets, error) {
	var s Secrets
	fi, err := os.Stat(path)
	if err != nil {
		return s, err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return s, fmt.Errorf("%s has mode %o; must be 0600 (chmod 600 %s)", path, fi.Mode().Perm(), path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	if err := yaml.Unmarshal(b, &s); err != nil {
		// yaml errors can quote input lines; don't propagate them verbatim.
		return s, fmt.Errorf("%s: malformed YAML", path)
	}
	if s.APPSK != "" {
		if err := validate.PSK(s.APPSK); err != nil {
			return s, fmt.Errorf("ap_psk: %w", err)
		}
	}
	if s.FallbackPSK != "" {
		if err := validate.PSK(s.FallbackPSK); err != nil {
			return s, fmt.Errorf("fallback_psk: %w", err)
		}
	}
	return s, nil
}

// SaveSecrets writes secrets atomically with mode 0600.
func SaveSecrets(path string, s Secrets) error {
	b, err := yaml.Marshal(s)
	if err != nil {
		return err
	}
	return WriteFileAtomic(path, b, 0o600)
}

// WriteFileAtomic writes via a temp file + rename so readers never see a
// partial file and a crash never leaves a truncated one.
func WriteFileAtomic(path string, data []byte, perm fs.FileMode) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".tmp-"+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(perm); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
