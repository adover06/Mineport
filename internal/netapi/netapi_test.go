package netapi

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"log/slog"

	"github.com/adover06/mineport/internal/container"
	"github.com/adover06/mineport/internal/netctl"
	"github.com/adover06/mineport/internal/netctl/netctltest"
	"github.com/adover06/mineport/internal/nm"
)

type handler struct {
	ctl, plan *netctl.Controller
	forgot    string
	mc        fakeMC
	power     Op
	trusted   []string
}

func (h *handler) WifiInfo() WifiInfo {
	return WifiInfo{APSSID: "CraftBox", APPSK: "ap-secret-1", RecoverySSID: "CraftBox-Recovery", RecoveryPSK: "rec-secret-1"}
}
func (h *handler) Power(a Op) error          { h.power = a; return nil }
func (h *handler) TrustedNetworks() []string { return h.trusted }
func (h *handler) Trust(_ context.Context, s string, on bool) error {
	if on {
		h.trusted = append(h.trusted, s)
	} else {
		h.trusted = nil
	}
	return nil
}

func (h *handler) Controller() *netctl.Controller { return h.ctl }
func (h *handler) Planner() *netctl.Controller    { return h.plan }
func (h *handler) Scan(context.Context) ([]nm.ScanResult, error) {
	return []nm.ScanResult{{SSID: "Airbnb", Signal: 80}}, nil
}
func (h *handler) Forget(_ context.Context, s string) error { h.forgot = s; return nil }
func (h *handler) Minecraft() Container                     { return &h.mc }

type fakeMC struct{ running bool }

func (f *fakeMC) Start(context.Context) error   { f.running = true; return nil }
func (f *fakeMC) Stop(context.Context) error    { f.running = false; return nil }
func (f *fakeMC) Restart(context.Context) error { f.running = true; return nil }
func (f *fakeMC) State(context.Context) (container.State, error) {
	return container.State{Exists: true, Running: f.running}, nil
}

func TestWifiInfoAndPower(t *testing.T) {
	c, _, h := setup(t)
	ctx := context.Background()
	r, err := c.Do(ctx, Request{Op: OpWifiInfo})
	if err != nil || r.Wifi == nil || r.Wifi.APPSK != "ap-secret-1" {
		t.Fatal(r, err)
	}
	if _, err := c.Do(ctx, Request{Op: OpReboot}); err != nil || h.power != OpReboot {
		t.Fatal(err, h.power)
	}
}

func TestTrustOverSocket(t *testing.T) {
	c, _, _ := setup(t)
	ctx := context.Background()
	if _, err := c.Do(ctx, Request{Op: OpTrust, SSID: "Home", Trusted: true}); err != nil {
		t.Fatal(err)
	}
	r, err := c.Do(ctx, Request{Op: OpStatus})
	if err != nil || len(r.Status.Trusted) != 1 || r.Status.Trusted[0] != "Home" {
		t.Fatal(r.Status, err)
	}
	if _, err := c.Do(ctx, Request{Op: OpTrust, SSID: "", Trusted: true}); err == nil {
		t.Fatal("empty SSID accepted")
	}
}

func TestMinecraftOverSocket(t *testing.T) {
	c, _, h := setup(t)
	mc := MinecraftClient{Client: c}
	ctx := context.Background()
	if err := mc.Start(ctx); err != nil || !h.mc.running {
		t.Fatal(err)
	}
	st, err := mc.State(ctx)
	if err != nil || !st.Running {
		t.Fatal(st, err)
	}
	if err := mc.Stop(ctx); err != nil || h.mc.running {
		t.Fatal(err)
	}
}

func setup(t *testing.T) (Client, *netctltest.Fake, *handler) {
	t.Helper()
	fake := netctltest.NUC()
	o := netctl.Options{
		AP:            netctl.APSpec{SSID: "CraftBox", PSK: "craftboxpw", Address: "10.42.1.1/24"},
		Fallback:      netctl.APSpec{SSID: "CraftBox-Recovery", PSK: "recoverypw", Address: "10.42.1.1/24"},
		Ethernet:      netctl.EthSpec{Address: "10.42.0.1/24"},
		VerifyTimeout: 200 * time.Millisecond, PollInterval: 5 * time.Millisecond,
		Log: slog.New(slog.DiscardHandler),
	}
	ctl, _ := netctl.New(fake, o)
	o.DryRun = true
	plan, _ := netctl.New(fake, o)
	h := &handler{ctl: ctl, plan: plan}
	// Short path: macOS limits Unix socket paths to ~104 bytes.
	dir, _ := os.MkdirTemp("/tmp", "cbx")
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	l, err := Listen(sock, -1)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go Serve(ctx, l, h, slog.New(slog.DiscardHandler))
	return Client{Socket: sock, Timeout: 5 * time.Second}, fake, h
}

func TestSocketPermissions(t *testing.T) {
	c, _, _ := setup(t)
	fi, err := os.Stat(c.Socket)
	if err != nil || fi.Mode().Perm() != 0o660 {
		t.Fatalf("%v %v", fi.Mode(), err)
	}
}

func TestStatusAndApply(t *testing.T) {
	c, fake, _ := setup(t)
	ctx := context.Background()
	r, err := c.Do(ctx, Request{Op: OpStatus})
	if err != nil || r.Status.Net.Wifi.SSID != "Home" {
		t.Fatalf("%+v %v", r, err)
	}
	r, err = c.Do(ctx, Request{Op: OpApply, Mode: netctl.ModeRoadtrip})
	if err != nil || r.Result.Outcome != netctl.OutcomeApplied || fake.Get().Wifi.SSID != "CraftBox" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestPlanDoesNotChangeAnything(t *testing.T) {
	c, fake, _ := setup(t)
	r, err := c.Do(context.Background(), Request{Op: OpPlan, Mode: netctl.ModeRoadtrip})
	if err != nil || r.Result.Outcome != netctl.OutcomeDryRun || len(fake.Mutations()) != 0 {
		t.Fatalf("%+v %v %v", r, err, fake.Mutations())
	}
}

func TestProvisionalConfirmOverSocket(t *testing.T) {
	c, _, _ := setup(t)
	ctx := context.Background()
	r, err := c.Do(ctx, Request{Op: OpApply, Mode: netctl.ModeClient, SSID: "Airbnb", PSK: "guestpass1", Provisional: true})
	if err != nil || r.Result.Outcome != netctl.OutcomePending {
		t.Fatalf("%+v %v", r, err)
	}
	r, err = c.Do(ctx, Request{Op: OpConfirm, TxID: r.Result.TxID})
	if err != nil || r.Result.Outcome != netctl.OutcomeConfirmed {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestRejectsBadInput(t *testing.T) {
	c, fake, h := setup(t)
	ctx := context.Background()
	for _, req := range []Request{
		{Op: "exec"},
		{Op: OpApply, Mode: "ROOT"},
		{Op: OpApply, Mode: netctl.ModeClient, SSID: "x\ny"},
		{Op: OpForget, SSID: ""},
	} {
		if _, err := c.Do(ctx, req); err == nil {
			t.Errorf("%+v accepted", req)
		}
	}
	if len(fake.Mutations()) != 0 || h.forgot != "" {
		t.Fatal("bad input reached the backend")
	}
}

func TestMalformedAndOversizedRequests(t *testing.T) {
	c, _, _ := setup(t)
	for _, payload := range []string{"not json\n", `{"op":"status","psk":"` + strings.Repeat("a", 10000) + `"}`} {
		conn, err := net.Dial("unix", c.Socket)
		if err != nil {
			t.Fatal(err)
		}
		conn.Write([]byte(payload))
		buf := make([]byte, 512)
		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, _ := conn.Read(buf)
		conn.Close()
		if !strings.Contains(string(buf[:n]), "malformed") {
			t.Errorf("got %q", buf[:n])
		}
	}
}
