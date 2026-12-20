package nm

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adover06/mineport/internal/execx"
	"github.com/adover06/mineport/internal/firewall"
	"github.com/adover06/mineport/internal/netctl"
)

const nm = NmcliPath + " "

func newBackend() (*Backend, *execx.Fake) {
	f := &execx.Fake{}
	f.On(nm+"-t -f NAME connection show", "craftbox-eth\nnetplan-wlp1s0-Home\n", nil)
	// Emulate NetworkManager storing the PSK set via the editor.
	stored := map[string]string{}
	f.Fallback = func(c execx.Cmd) (string, error) {
		a := strings.Join(c.Args, " ")
		name := c.Args[len(c.Args)-1]
		if strings.HasPrefix(a, "connection edit id ") {
			line, _, _ := strings.Cut(string(c.Stdin), "\n")
			stored[name] = strings.TrimPrefix(line, "set wifi-sec.psk ")
		}
		if strings.HasPrefix(a, "-s -t -f 802-11-wireless-security.psk") {
			return "802-11-wireless-security.psk:" + strings.ReplaceAll(stored[name], `\`, `\\`) + "\n", nil
		}
		return "", nil
	}
	b := &Backend{
		Run:      f,
		Firewall: &firewall.Firewall{Run: f},
		FirewallBase: firewall.Policy{
			SSHPort: 22, WebPort: 80, MinecraftPort: 25565, ExtraTrusted: []string{"wg0"},
		},
		WifiDev: "wlp1s0",
		EthDev:  "eno1",
	}
	return b, f
}

func TestSplitTerse(t *testing.T) {
	got := splitTerse(`*:My\:Net\\x:80:WPA2`)
	want := []string{"*", `My:Net\x`, "80", "WPA2"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q", got)
	}
}

func TestParseScanDedupesBySSID(t *testing.T) {
	out := " :Airbnb:40:WPA2\n*:Home:70:WPA2\n :Airbnb:85:WPA2\n ::90:WPA2\n :Cafe\\:Bar:30:\n"
	r := parseScan([]byte(out))
	if len(r) != 3 || r[0].SSID != "Airbnb" || r[0].Signal != 85 || !r[1].InUse || r[2].SSID != "Cafe:Bar" {
		t.Fatalf("%+v", r)
	}
}

func TestClientProfileName(t *testing.T) {
	a, b := ClientProfile("Airbnb; rm -rf /"), ClientProfile("Airbnb; rm -rf /")
	if a != b || !strings.HasPrefix(a, "craftbox-client-") || strings.ContainsAny(a, " ;/") {
		t.Fatalf("%q", a)
	}
	if ClientProfile("A") == ClientProfile("B") {
		t.Fatal("collision")
	}
}

func TestStatusAP(t *testing.T) {
	b, f := newBackend()
	f.On(nm+"-t -f GENERAL.STATE,GENERAL.CONNECTION,IP4.ADDRESS device show wlp1s0",
		"GENERAL.STATE:100 (connected)\nGENERAL.CONNECTION:craftbox-ap\nIP4.ADDRESS[1]:10.42.1.1/24\n", nil)
	f.On(nm+"-t -f 802-11-wireless.mode,802-11-wireless.ssid connection show id craftbox-ap",
		"802-11-wireless.mode:ap\n802-11-wireless.ssid:CraftBox\n", nil)
	f.On(nm+"-t -f GENERAL.STATE,GENERAL.CONNECTION,IP4.ADDRESS device show eno1",
		"GENERAL.STATE:20 (unavailable)\nGENERAL.CONNECTION:\n", nil)
	f.On(firewall.NftPath+" list", "", errors.New("no table"))
	st, err := b.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Wifi.State != netctl.WifiAP || st.Wifi.SSID != "CraftBox" || st.Wifi.Addr != "10.42.1.1/24" {
		t.Fatalf("%+v", st.Wifi)
	}
	if !st.Ethernet.Present || st.Ethernet.Carrier {
		t.Fatalf("%+v", st.Ethernet)
	}
}

func TestStatusWifiUnmanagedIsUnavailable(t *testing.T) {
	b, f := newBackend()
	f.On(nm+"-t -f GENERAL.STATE,GENERAL.CONNECTION,IP4.ADDRESS device show wlp1s0", "GENERAL.STATE:10 (unmanaged)\n", nil)
	st, _ := b.Status(context.Background())
	if st.Wifi.Present || st.Wifi.State != netctl.WifiUnavailable {
		t.Fatalf("%+v", st.Wifi)
	}
}

func TestStartAPKeepsPasswordOffCommandLine(t *testing.T) {
	b, f := newBackend()
	const psk = "supersecretpw"
	err := b.StartAP(context.Background(), netctl.APSpec{SSID: "CraftBox", PSK: psk, Address: "10.42.1.1/24"})
	if err != nil {
		t.Fatal(err)
	}
	sawStdin := false
	for _, c := range f.Calls {
		if strings.Contains(strings.Join(c.Args, " "), psk) {
			t.Fatalf("password on argv: %v", c.Args)
		}
		if strings.Contains(string(c.Stdin), "set wifi-sec.psk "+psk+"\n") {
			sawStdin = true
		}
	}
	if !sawStdin {
		t.Fatal("password not passed via stdin")
	}
	lines := strings.Join(f.Lines(), "\n")
	for _, want := range []string{
		"connection add con-name craftbox-ap type wifi",
		"802-11-wireless.mode ap",
		"802-11-wireless.band bg",
		"ipv4.method shared",
		"connection up id craftbox-ap ifname wlp1s0",
		"connection modify id craftbox-ap connection.autoconnect yes",
		firewall.NftPath + " -f -",
	} {
		if !strings.Contains(lines, want) {
			t.Errorf("missing %q in:\n%s", want, lines)
		}
	}
	if p, _ := b.Firewall.Last(); p.WifiAs != firewall.WifiRoleAP {
		t.Fatalf("firewall role %s", p.WifiAs)
	}
}

func TestRecoveryAPUsesSeparateProfile(t *testing.T) {
	b, f := newBackend()
	b.StartAP(context.Background(), netctl.APSpec{Recovery: true, SSID: "CraftBox-Recovery", PSK: "recoverypw", Address: "10.42.1.1/24"})
	if !strings.Contains(strings.Join(f.Lines(), "\n"), "con-name craftbox-recovery") {
		t.Fatal(f.Lines())
	}
}

func TestJoinWifiFirewallsBeforeConnecting(t *testing.T) {
	b, f := newBackend()
	if err := b.JoinWifi(context.Background(), netctl.ClientSpec{SSID: "Airbnb", PSK: "guestpass1"}); err != nil {
		t.Fatal(err)
	}
	lines := f.Lines()
	fw, up := -1, -1
	for i, l := range lines {
		if fw < 0 && strings.HasPrefix(l, firewall.NftPath+" -f") {
			fw = i
		}
		if strings.Contains(l, "connection up") {
			up = i
		}
	}
	if fw < 0 || up < 0 || fw > up {
		t.Fatalf("firewall must precede connect: fw=%d up=%d\n%s", fw, up, strings.Join(lines, "\n"))
	}
	if p, _ := b.Firewall.Last(); p.WifiAs != firewall.WifiRoleUpstream || p.Sharing {
		t.Fatalf("%+v", p)
	}
}

func TestJoinSavedNetworkWithoutPassword(t *testing.T) {
	b, f := newBackend()
	name := ClientProfile("Home")
	f.On(nm+"-t -f NAME connection show", "craftbox-eth\n"+name+"\n", nil)
	if err := b.JoinWifi(context.Background(), netctl.ClientSpec{SSID: "Home"}); err != nil {
		t.Fatal(err)
	}
	for _, l := range f.Lines() {
		if strings.Contains(l, "connection add") || strings.Contains(l, "connection edit") {
			t.Fatalf("saved profile must be reused: %s", l)
		}
	}
}

func TestCommandFailurePropagates(t *testing.T) {
	b, f := newBackend()
	f.On(nm+"--wait 45 connection up", "", &execx.Error{Cmd: "nmcli", ExitCode: 4, Stderr: "Secrets were required"})
	err := b.JoinWifi(context.Background(), netctl.ClientSpec{SSID: "Airbnb", PSK: "wrongpass1"})
	if err == nil || !strings.Contains(err.Error(), "Secrets") {
		t.Fatalf("got %v", err)
	}
}

func TestSharingRequiresUpstream(t *testing.T) {
	b, _ := newBackend()
	b.applyFirewall(context.Background(), firewall.WifiRoleAP, false)
	if err := b.SetSharing(context.Background(), true); err == nil {
		t.Fatal("sharing from an AP must be refused")
	}
	b.applyFirewall(context.Background(), firewall.WifiRoleUpstream, false)
	if err := b.SetSharing(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if p, _ := b.Firewall.Last(); !p.Sharing {
		t.Fatal("sharing not applied")
	}
}

func TestEnsureEthernetWithoutCarrierDoesNotActivate(t *testing.T) {
	b, f := newBackend()
	f.On(nm+"-t -f GENERAL.STATE,GENERAL.CONNECTION,IP4.ADDRESS device show eno1", "GENERAL.STATE:20 (unavailable)\n", nil)
	if err := b.EnsureEthernet(context.Background(), netctl.EthSpec{Address: "10.42.0.1/24"}); err != nil {
		t.Fatal(err)
	}
	lines := strings.Join(f.Lines(), "\n")
	if !strings.Contains(lines, "connection modify id craftbox-eth") || strings.Contains(lines, "connection up") {
		t.Fatal(lines)
	}
}

func TestReadOnlyClassifier(t *testing.T) {
	ro := []execx.Cmd{
		{Path: NmcliPath, Args: []string{"-t", "-f", "NAME", "connection", "show"}},
		{Path: NmcliPath, Args: []string{"-t", "-f", "X", "device", "show", "wlp1s0"}},
		{Path: firewall.NftPath, Args: []string{"list", "chain", "inet", "craftbox", "forward"}},
	}
	rw := []execx.Cmd{
		{Path: NmcliPath, Args: []string{"connection", "up", "id", "x"}},
		{Path: NmcliPath, Args: []string{"connection", "modify", "id", "x", "a", "b"}},
		{Path: NmcliPath, Args: []string{"connection", "edit", "id", "x"}},
		{Path: firewall.NftPath, Args: []string{"-f", "-"}},
		{Path: "/usr/bin/other", Args: []string{"connection", "show"}},
	}
	for _, c := range ro {
		if !ReadOnly(c) {
			t.Errorf("%v should be read-only", c.Args)
		}
	}
	for _, c := range rw {
		if ReadOnly(c) {
			t.Errorf("%v must not be read-only", c.Args)
		}
	}
}

func TestUnescapeTerse(t *testing.T) {
	if got := unescapeTerse(`qu"ote$and\\back\:x`); got != `qu"ote$and\back:x` {
		t.Fatalf("%q", got)
	}
}

func TestSetPSKDetectsMismatch(t *testing.T) {
	b, f := newBackend()
	f.On(nm+"-s -t -f 802-11-wireless-security.psk", "802-11-wireless-security.psk:somethingelse\n", nil)
	err := b.StartAP(context.Background(), netctl.APSpec{SSID: "CraftBox", PSK: "supersecretpw", Address: "10.42.1.1/24"})
	if err == nil || !strings.Contains(err.Error(), "did not store") {
		t.Fatalf("got %v", err)
	}
}

func TestTrustedNetworkAllowsAdmin(t *testing.T) {
	for _, tc := range []struct {
		ssid  string
		admin bool
	}{{"Home", true}, {"Airbnb", false}} {
		b, f := newBackend()
		prof := ClientProfile(tc.ssid)
		f.On(nm+"-t -f GENERAL.STATE,GENERAL.CONNECTION,IP4.ADDRESS device show wlp1s0",
			"GENERAL.STATE:100 (connected)\nGENERAL.CONNECTION:"+prof+"\nIP4.ADDRESS[1]:192.168.2.20/24\n", nil)
		f.On(nm+"-t -f 802-11-wireless.mode,802-11-wireless.ssid connection show id "+prof,
			"802-11-wireless.mode:infrastructure\n802-11-wireless.ssid:"+tc.ssid+"\n", nil)
		b.Trusted = func(s string) bool { return s == "Home" }
		if err := b.JoinWifi(context.Background(), netctl.ClientSpec{SSID: tc.ssid, PSK: "password123"}); err != nil {
			t.Fatal(err)
		}
		p, _ := b.Firewall.Last()
		if p.AdminOnUpstream != tc.admin {
			t.Fatalf("%s: admin on upstream = %v, want %v", tc.ssid, p.AdminOnUpstream, tc.admin)
		}
		// The first firewall applied (before connecting) must never open admin.
		var first string
		for _, c := range f.Calls {
			if c.Path == firewall.NftPath && len(c.Args) > 0 && c.Args[0] == "-f" {
				first = string(c.Stdin)
				break
			}
		}
		if strings.Contains(first, "allow_on_upstream") {
			t.Fatalf("%s: admin opened before connecting:\n%s", tc.ssid, first)
		}
	}
}

func TestScanInAPModeUsesCacheAndHidesOwnNetworks(t *testing.T) {
	b, f := newBackend()
	b.OwnSSIDs = []string{"CraftBox", "CraftBox-Recovery"}
	b.ScanCachePath = filepath.Join(t.TempDir(), "scan.json")
	// Client mode: a real scan, own AP filtered out, result remembered.
	f.On(nm+"-t -f GENERAL.STATE,GENERAL.CONNECTION,IP4.ADDRESS device show wlp1s0",
		"GENERAL.STATE:100 (connected)\nGENERAL.CONNECTION:home\nIP4.ADDRESS[1]:192.168.2.20/24\n", nil)
	f.On(nm+"-t -f 802-11-wireless.mode,802-11-wireless.ssid connection show id home",
		"802-11-wireless.mode:infrastructure\n802-11-wireless.ssid:Home\n", nil)
	f.On(nm+"-t -f IN-USE,SSID,SIGNAL,SECURITY device wifi list", "*:Home:80:WPA2\n :CraftBox:99:WPA2\n :Cafe:40:\n", nil)
	got, err := b.Scan(context.Background())
	if err != nil || len(got) != 2 || got[0].SSID != "Home" || got[1].SSID != "Cafe" {
		t.Fatalf("%+v %v", got, err)
	}
	// AP mode: no rescan, cached list returned and marked.
	b2, f2 := newBackend()
	b2.OwnSSIDs = b.OwnSSIDs
	b2.ScanCachePath = b.ScanCachePath
	f2.On(nm+"-t -f GENERAL.STATE,GENERAL.CONNECTION,IP4.ADDRESS device show wlp1s0",
		"GENERAL.STATE:100 (connected)\nGENERAL.CONNECTION:craftbox-ap\nIP4.ADDRESS[1]:10.42.1.1/24\n", nil)
	f2.On(nm+"-t -f 802-11-wireless.mode,802-11-wireless.ssid connection show id craftbox-ap",
		"802-11-wireless.mode:ap\n802-11-wireless.ssid:CraftBox\n", nil)
	got, err = b2.Scan(context.Background())
	if err != nil || len(got) != 2 || !got[0].Cached || got[0].InUse {
		t.Fatalf("%+v %v", got, err)
	}
	for _, l := range f2.Lines() {
		if strings.Contains(l, "wifi list") {
			t.Fatal("scanned while in AP mode:", l)
		}
	}
}
