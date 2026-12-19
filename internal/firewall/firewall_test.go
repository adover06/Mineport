package firewall

import (
	"context"
	"strings"
	"testing"

	"github.com/adover06/mineport/internal/execx"
)

func base() Policy {
	return Policy{
		WifiDev: "wlp1s0", EthDev: "eno1", ExtraTrusted: []string{"wg0"},
		SSHPort: 22, WebPort: 80, MinecraftPort: 25565,
	}
}

func section(s, chain string) string {
	i := strings.Index(s, "chain "+chain+" {")
	if i < 0 {
		return ""
	}
	j := strings.Index(s[i:], "\n  }")
	return s[i : i+j]
}

func TestUpstreamIsUntrustedByDefault(t *testing.T) {
	p := base()
	p.WifiAs = WifiRoleUpstream
	p.MinecraftOnUpstream = true
	s, err := Render(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s, `iifname { "eno1", "wg0" } jump trusted`) {
		t.Fatalf("trusted set wrong:\n%s", s)
	}
	up := section(s, "upstream")
	if strings.Contains(up, "{ 22, 80 }") {
		t.Fatalf("admin exposed upstream:\n%s", up)
	}
	if !strings.Contains(up, "tcp dport 25565 accept") {
		t.Fatalf("minecraft not allowed upstream:\n%s", up)
	}
	if !strings.Contains(s, "policy drop") {
		t.Fatal("input must default to drop")
	}
}

func TestMinecraftUpstreamOptional(t *testing.T) {
	p := base()
	p.WifiAs = WifiRoleUpstream
	s, _ := Render(p)
	if strings.Contains(section(s, "upstream"), "25565") {
		t.Fatal("minecraft must be closed upstream when not exposed")
	}
}

func TestAdminOnUpstreamOptIn(t *testing.T) {
	p := base()
	p.WifiAs = WifiRoleUpstream
	p.AdminOnUpstream = true
	s, _ := Render(p)
	if !strings.Contains(section(s, "upstream"), "{ 22, 80 }") {
		t.Fatal(s)
	}
}

func TestAPIsTrusted(t *testing.T) {
	p := base()
	p.WifiAs = WifiRoleAP
	s, _ := Render(p)
	if !strings.Contains(s, `iifname { "eno1", "wlp1s0", "wg0" } jump trusted`) || strings.Contains(s, "jump upstream") {
		t.Fatal(s)
	}
}

func TestSharingRules(t *testing.T) {
	p := base()
	p.WifiAs = WifiRoleUpstream
	s, _ := Render(p)
	if !strings.Contains(section(s, "forward"), markShareOff) {
		t.Fatal("forwarding must be blocked without sharing")
	}
	p.Sharing = true
	s, _ = Render(p)
	fw := section(s, "forward")
	if !strings.Contains(fw, `iifname "eno1" oifname "wlp1s0" accept`) || !strings.Contains(fw, `iifname "wlp1s0" oifname "eno1" drop`) {
		t.Fatal(fw)
	}
	// Sharing from an AP makes no sense; must not open forwarding.
	p.WifiAs = WifiRoleAP
	s, _ = Render(p)
	if strings.Contains(s, markShareOn) {
		t.Fatal("sharing must not be enabled in AP role")
	}
}

func TestRenderRejectsBadInput(t *testing.T) {
	bad := []func(*Policy){
		func(p *Policy) { p.EthDev = `eno1"; flush ruleset; "` },
		func(p *Policy) { p.WifiDev = "a b" },
		func(p *Policy) { p.ExtraTrusted = []string{"thisnameiswaytoolong0"} },
		func(p *Policy) { p.MinecraftPort = 0 },
		func(p *Policy) { p.UpstreamUDPPorts = []int{70000} },
		func(p *Policy) { p.WifiAs = WifiRoleUpstream; p.ExtraTrusted = []string{"wlp1s0"} },
	}
	for i, f := range bad {
		p := base()
		f(&p)
		if _, err := Render(p); err == nil {
			t.Errorf("case %d accepted", i)
		}
	}
}

func TestApplyIsAtomicViaStdin(t *testing.T) {
	f := &execx.Fake{}
	fw := &Firewall{Run: f}
	p := base()
	p.WifiAs = WifiRoleAP
	if err := fw.Apply(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	c := f.Calls[0]
	if c.Path != NftPath || strings.Join(c.Args, " ") != "-f -" {
		t.Fatal(c)
	}
	script := string(c.Stdin)
	if !strings.HasPrefix(script, "add table inet craftbox\ndelete table inet craftbox\n") {
		t.Fatal(script)
	}
	if last, ok := fw.Last(); !ok || last.WifiAs != WifiRoleAP {
		t.Fatal("last policy not recorded")
	}
}
