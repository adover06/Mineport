// devserver runs the CraftBox dashboard on localhost against simulated
// network and Minecraft backends, for UI work without a NUC:
//
//	go run ./tools/devserver            # http://127.0.0.1:8080
//
// It writes a throwaway admin password to the temp dir and prints its path.
// Nothing here touches the real network or Docker.
package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/adover06/mineport/internal/auth"
	"github.com/adover06/mineport/internal/container"
	"github.com/adover06/mineport/internal/minecraft"
	"github.com/adover06/mineport/internal/netapi"
	"github.com/adover06/mineport/internal/netctl"
	"github.com/adover06/mineport/internal/netctl/netctltest"
	"github.com/adover06/mineport/internal/nm"
	"github.com/adover06/mineport/internal/sysinfo"
	"github.com/adover06/mineport/internal/web"
	webui "github.com/adover06/mineport/web"
)

type life struct {
	mu      sync.Mutex
	running bool
	dir     string
}

func (l *life) set(v bool) error {
	time.Sleep(700 * time.Millisecond)
	l.mu.Lock()
	l.running = v
	l.mu.Unlock()
	msg := "Stopping server"
	if v {
		msg = "Done (3.2s)! For help, type \"help\""
	}
	f, _ := os.OpenFile(filepath.Join(l.dir, "logs", "latest.log"), os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
	fmt.Fprintf(f, "[%s] [Server thread/INFO]: %s\n", time.Now().Format("15:04:05"), msg)
	f.Close()
	return nil
}
func (l *life) Start(context.Context) error   { return l.set(true) }
func (l *life) Stop(context.Context) error    { return l.set(false) }
func (l *life) Restart(context.Context) error { return l.set(true) }
func (l *life) State(context.Context) (container.State, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := "Exited (0)"
	if l.running {
		s = "Up 12 minutes (healthy)"
	}
	return container.State{Exists: true, Running: l.running, Status: s}, nil
}

type console struct{}

func (console) Exec(_ context.Context, cmd string) (string, error) {
	switch {
	case cmd == "help":
		return "/difficulty [peaceful|easy|normal|hard]/effect (clear|give)/experience (add|set|query)/xp -> experience/gamemode <gamemode> [<target>]" +
			"/gamerule (keep_inventory|advance_time|spawn_monsters|players_sleeping_percentage|mob_griefing)/give <targets> <item> [<count>]" +
			"/kill [<targets>]/list/locate (structure|biome|poi)/say <message>/seed/teleport (<location>|<destination>|<targets>)/tp -> teleport" +
			"/time (set|add|query)/weather (clear|rain|thunder) [<duration>]/whitelist (on|off|list|add|remove|reload)", nil
	case cmd == "list":
		return "There are 3 of a max of 10 players online: Steve, Alex, Sunny_Builds", nil
	case strings.HasPrefix(cmd, "gamerule "):
		f := strings.Fields(cmd)
		return "Game rule " + f[1] + " is now set to: " + f[2], nil
	case strings.HasPrefix(cmd, "give "):
		return "Gave 1 [item] to " + strings.Fields(cmd)[1], nil
	case strings.HasSuffix(cmd, " Pos"):
		return "x has the following entity data: [120.5d, 70.0d, -340.2d]", nil
	case strings.HasSuffix(cmd, " Dimension"):
		return `x has the following entity data: "minecraft:overworld"`, nil
	case strings.Contains(cmd, "locate structure"):
		return "The nearest minecraft:thing is at [184, ~, -96] (212 blocks away)", nil
	case strings.HasPrefix(cmd, "whitelist add"):
		return "Added " + strings.TrimPrefix(cmd, "whitelist add ") + " to the whitelist", nil
	}
	return "", nil
}

type handler struct {
	ctl, plan *netctl.Controller
	fake      *netctltest.Fake
	mc        *life
	trusted   []string
}

func (h *handler) Controller() *netctl.Controller { return h.ctl }
func (h *handler) Planner() *netctl.Controller    { return h.plan }
func (h *handler) Scan(context.Context) ([]nm.ScanResult, error) {
	return []nm.ScanResult{{SSID: "Home", Signal: 82, Security: "WPA2", InUse: true}, {SSID: "Airbnb", Signal: 64, Security: "WPA2"}, {SSID: "Cafe", Signal: 31}}, nil
}
func (h *handler) Forget(context.Context, string) error { return nil }
func (h *handler) Minecraft() netapi.Container          { return h.mc }
func (h *handler) WifiInfo() netapi.WifiInfo {
	return netapi.WifiInfo{APSSID: "CraftBox", APPSK: "dev-ap-password", APAddress: "10.42.1.1/24",
		RecoverySSID: "CraftBox-Recovery", RecoveryPSK: "dev-recovery-password", EthAddress: "10.42.0.1/24"}
}
func (h *handler) Power(netapi.Op) error     { return nil }
func (h *handler) TrustedNetworks() []string { return h.trusted }
func (h *handler) Trust(_ context.Context, ssid string, on bool) error {
	out := []string{}
	for _, x := range h.trusted {
		if x != ssid {
			out = append(out, x)
		}
	}
	if on {
		out = append(out, ssid)
	}
	h.trusted = out
	return nil
}

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "address")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	root, _ := os.MkdirTemp("", "craftbox-dev-")
	mcDir := filepath.Join(root, "minecraft")
	os.MkdirAll(filepath.Join(mcDir, "worlds", "trip", "players", "advancements"), 0o755)
	os.WriteFile(filepath.Join(mcDir, "worlds", "trip", "craftbox-world.json"), []byte(`{"preset":"roadtrip","type":"normal"}`), 0o644)
	os.WriteFile(filepath.Join(mcDir, "worlds", "trip", "players", "advancements", "a.json"), []byte(`{"minecraft:story/enter_the_nether":{"done":true}}`), 0o644)
	clientDir := filepath.Join(root, "client")
	os.MkdirAll(clientDir, 0o755)
	if b, err := os.ReadFile("dist/CraftBox-26.4.1.mrpack"); err == nil {
		os.WriteFile(filepath.Join(clientDir, "CraftBox-26.4.1.mrpack"), b, 0o644)
	}
	for _, w := range []string{"world", "island"} {
		os.MkdirAll(filepath.Join(mcDir, "worlds", w), 0o755)
		os.WriteFile(filepath.Join(mcDir, "worlds", w, "level.dat"), make([]byte, 2048), 0o644)
	}
	os.MkdirAll(filepath.Join(mcDir, "logs"), 0o755)
	os.WriteFile(filepath.Join(mcDir, "server.properties"), []byte("motd=Road trip server\nlevel-name=worlds/trip\ndifficulty=easy\ngamemode=survival\nmax-players=10\npvp=true\nwhite-list=false\nrcon.password=dev\n"), 0o644)
	os.WriteFile(filepath.Join(mcDir, "logs", "latest.log"), []byte(
		"[18:01:02] [Server thread/INFO]: Starting minecraft server version 26.4.1\n"+
			"[18:01:05] [Server thread/INFO]: Done (3.2s)! For help, type \"help\"\n"+
			"[18:04:11] [Server thread/INFO]: Steve joined the game\n"+
			"[18:05:40] [Server thread/WARN]: Can't keep up! Is the server overloaded? Running 2041ms behind\n"+
			"[18:06:02] [Server thread/INFO]: <Alex> who has the diamonds\n"), 0o644)

	fake := netctltest.NUC()
	o := netctl.Options{
		AP:             netctl.APSpec{SSID: "CraftBox", PSK: "dev-ap-password", Address: "10.42.1.1/24"},
		Fallback:       netctl.APSpec{SSID: "CraftBox-Recovery", PSK: "dev-recovery-password", Address: "10.42.1.1/24"},
		Ethernet:       netctl.EthSpec{Address: "10.42.0.1/24"},
		VerifyTimeout:  2 * time.Second,
		ConfirmTimeout: 120 * time.Second,
		Store:          &netctl.MemStore{},
		Log:            log,
	}
	ctl, err := netctl.New(fake, o)
	if err != nil {
		panic(err)
	}
	ctl.Recover(context.Background())
	// Start in road trip mode, like a box on the road.
	ctl.Apply(context.Background(), netctl.Request{Mode: netctl.ModeRoadtrip})
	po := o
	po.DryRun, po.Store = true, &netctl.MemStore{}
	plan, _ := netctl.New(fake, po)
	lf := &life{running: true, dir: mcDir}
	sock := filepath.Join(root, "netd.sock")
	l, err := netapi.Listen(sock, -1)
	if err != nil {
		panic(err)
	}
	go netapi.Serve(context.Background(), l, &handler{ctl: ctl, plan: plan, fake: fake, mc: lf}, log)

	nc := netapi.Client{Socket: sock}
	mgr := &minecraft.Manager{Dir: mcDir, BackupDir: filepath.Join(root, "backups"), Keep: 5,
		Life: netapi.MinecraftClient{Client: nc},
		Console: func(context.Context) (minecraft.Console, error) {
			if s, _ := lf.State(context.Background()); !s.Running {
				return nil, fmt.Errorf("connection refused")
			}
			return console{}, nil
		},
		Log: log}

	prober := &sysinfo.Prober{ProcRoot: fakeProc(root), DiskPaths: []string{"/"}}
	prober.Probe() // CPU % is a delta; take the first sample now
	pf := auth.PasswordFile{Path: filepath.Join(root, "admin.json")}
	b := make([]byte, 12)
	rand.Read(b)
	pw := base64.RawURLEncoding.EncodeToString(b)
	pf.Set(pw)
	pwFile := filepath.Join(root, "dev-password.txt")
	os.WriteFile(pwFile, []byte(pw+"\n"), 0o600)

	s := &web.Server{Passwords: pf, Sessions: &auth.Sessions{}, Limiter: &auth.Limiter{},
		MC: mgr, Net: nc, Host: prober, Static: webui.FS(),
		Info: web.Info{Version: "dev", Hostname: "craftbox", MCPort: 25565, ConfirmSeconds: 120}, Log: log,
		ClientDir: clientDir}
	go func() {
		for {
			mgr.Tick(context.Background(), mgr.Status(context.Background()))
			time.Sleep(3 * time.Second)
		}
	}()
	fmt.Printf("dev dashboard: http://%s  (password in %s)\n", *listen, pwFile)
	panic(http.ListenAndServe(*listen, s.Handler()))
}

// fakeProc writes a small /proc look-alike (macOS has none) with numbers
// that change a little each second, so the stats tiles look alive.
func fakeProc(root string) string {
	d := filepath.Join(root, "proc")
	os.MkdirAll(d, 0o755)
	start := time.Now().Add(-(3*time.Hour + 12*time.Minute))
	var idle, total uint64 = 1_000_000, 1_200_000
	write := func() {
		up := time.Since(start).Seconds()
		os.WriteFile(filepath.Join(d, "uptime"), []byte(fmt.Sprintf("%.2f %.2f\n", up, up*3)), 0o644)
		os.WriteFile(filepath.Join(d, "loadavg"), []byte("0.42 0.38 0.35 1/312 4242\n"), 0o644)
		os.WriteFile(filepath.Join(d, "meminfo"), []byte("MemTotal:       16112108 kB\nMemFree:         9000000 kB\nMemAvailable:   11284000 kB\n"), 0o644)
		busy := uint64(180 + time.Now().UnixMilli()/100%7*12) // 15-25% of a 1200-jiffy tick
		total += 1200
		idle += 1200 - busy
		os.WriteFile(filepath.Join(d, "stat"), []byte(fmt.Sprintf("cpu  %d 0 0 %d 0 0 0 0 0 0\n", total-idle, idle)), 0o644)
	}
	write()
	go func() {
		for range time.Tick(100 * time.Millisecond) {
			write()
		}
	}()
	return d
}
