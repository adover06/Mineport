// craftbox-netd is CraftBox's privileged network helper. It runs as root,
// owns NetworkManager/nftables changes, and exposes a fixed set of
// operations on a Unix socket (see internal/netapi).
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/adover06/mineport/internal/config"
	"github.com/adover06/mineport/internal/container"
	"github.com/adover06/mineport/internal/execx"
	"github.com/adover06/mineport/internal/firewall"
	"github.com/adover06/mineport/internal/netapi"
	"github.com/adover06/mineport/internal/netctl"
	"github.com/adover06/mineport/internal/nm"
	"github.com/adover06/mineport/internal/sysinfo"
	"github.com/adover06/mineport/internal/trust"
)

var version = "dev"

type daemon struct {
	ctl, plan *netctl.Controller
	be        *nm.Backend
	mc        netapi.Container
	wifi      netapi.WifiInfo
	trust     *trust.Store
	run       execx.Runner
	log       *slog.Logger
}

func (d *daemon) WifiInfo() netapi.WifiInfo { return d.wifi }

func (d *daemon) TrustedNetworks() []string { return d.trust.List() }

func (d *daemon) Trust(ctx context.Context, ssid string, on bool) error {
	if err := d.trust.Set(ssid, on); err != nil {
		return err
	}
	d.log.Warn("network trust changed", "ssid", ssid, "trusted", on)
	// Re-render the firewall so the change applies to the current network.
	return d.be.ApplyCurrentFirewall(ctx)
}

// Power runs a fixed systemctl command two seconds after replying, so the
// caller gets its answer before the box goes down.
func (d *daemon) Power(op netapi.Op) error {
	var verb string
	switch op {
	case netapi.OpReboot:
		verb = "reboot"
	case netapi.OpPoweroff:
		verb = "poweroff"
	default:
		return fmt.Errorf("unknown power action %q", op)
	}
	d.log.Warn("power action requested", "action", verb)
	time.AfterFunc(2*time.Second, func() {
		if _, err := d.run.Run(context.Background(), execx.Cmd{Path: "/usr/bin/systemctl", Args: []string{verb}}); err != nil {
			d.log.Error("power action failed", "action", verb, "err", err)
		}
	})
	return nil
}

func (d *daemon) Minecraft() netapi.Container { return d.mc }

func (d *daemon) Controller() *netctl.Controller { return d.ctl }
func (d *daemon) Planner() *netctl.Controller    { return d.plan }
func (d *daemon) Scan(ctx context.Context) ([]nm.ScanResult, error) {
	return d.be.Scan(ctx)
}
func (d *daemon) Forget(ctx context.Context, ssid string) error { return d.be.Forget(ctx, ssid) }

func main() {
	cfgPath := flag.String("config", config.DefaultPath, "config file")
	secPath := flag.String("secrets", config.DefaultSecretsPath, "secrets file")
	sock := flag.String("socket", netapi.DefaultSocket, "control socket")
	group := flag.String("group", "craftbox", "group allowed to use the socket")
	dryRun := flag.Bool("dry-run", false, "log intended changes; never modify the network")
	noRecover := flag.Bool("no-recover", false, "skip startup recovery checks")
	debug := flag.Bool("debug", false, "debug logging")
	flag.Parse()

	lvl := slog.LevelInfo
	if *debug {
		lvl = slog.LevelDebug
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: lvl})).With("svc", "craftbox-netd")
	slog.SetDefault(log)
	if err := run(log, *cfgPath, *secPath, *sock, *group, *dryRun, *noRecover); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger, cfgPath, secPath, sock, group string, dryRun, noRecover bool) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	sec, err := config.LoadSecrets(secPath)
	if err != nil {
		return fmt.Errorf("secrets: %w", err)
	}
	ifs, err := sysinfo.Discoverer{}.Interfaces()
	if err != nil {
		return err
	}
	var wifiDev, ethDev string
	if w, err := sysinfo.Select(ifs, sysinfo.KindWifi, cfg.Interfaces.WifiMAC); err == nil {
		wifiDev = w.Name
	} else {
		log.Warn("no Wi-Fi interface", "err", err)
	}
	if e, err := sysinfo.Select(ifs, sysinfo.KindEthernet, cfg.Interfaces.EthernetMAC); err == nil {
		ethDev = e.Name
	} else {
		log.Warn("no Ethernet interface", "err", err)
	}
	log.Info("starting", "version", version, "wifi", wifiDev, "ethernet", ethDev, "dry_run", dryRun)

	real := execx.Real{Log: log}
	var runner execx.Runner = real
	if dryRun {
		runner = &execx.DryRun{Log: log, Passthrough: real, ReadOnly: nm.ReadOnly}
	}
	trusted := &trust.Store{Path: filepath.Join(cfg.StateDir, "trusted-networks.json")}
	be := &nm.Backend{
		Trusted:       trusted.Trusted,
		OwnSSIDs:      []string{cfg.AP.SSID, cfg.Fallback.SSID},
		ScanCachePath: filepath.Join(cfg.StateDir, "scan-cache.json"),
		Run:           runner,
		Firewall:      &firewall.Firewall{Run: runner},
		FirewallBase: firewall.Policy{
			ExtraTrusted:        cfg.Management.TrustedInterfaces,
			SSHPort:             22,
			WebPort:             webPort(cfg.Web.Listen),
			MinecraftPort:       cfg.Minecraft.Port,
			MinecraftOnUpstream: cfg.Minecraft.ExposeUpstream,
			AdminOnUpstream:     cfg.Management.AllowOnUpstream,
		},
		WifiDev: wifiDev,
		EthDev:  ethDev,
		Country: cfg.AP.Country,
	}
	opts := netctl.Options{
		AP:             netctl.APSpec{SSID: cfg.AP.SSID, PSK: sec.APPSK, Address: cfg.AP.Address, Channel: cfg.AP.Channel, Country: cfg.AP.Country},
		Fallback:       netctl.APSpec{SSID: cfg.Fallback.SSID, PSK: sec.FallbackPSK, Address: cfg.AP.Address, Country: cfg.AP.Country},
		Ethernet:       netctl.EthSpec{Address: cfg.Ethernet.Address},
		ShareNAT:       cfg.Ethernet.ShareInternet,
		VerifyTimeout:  cfg.Fallback.VerifyTimeout.Duration,
		ConfirmTimeout: cfg.Fallback.ConfirmTimeout.Duration,
		RecoveryFlag:   cfg.Fallback.RecoveryFlag,
		AutoRoadtrip:   cfg.Fallback.AutoRoadtrip.Duration,
		Store:          netctl.FileStore{Path: filepath.Join(cfg.StateDir, "net.json")},
		DryRun:         dryRun,
		Log:            log,
	}
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return err
	}
	ctl, err := netctl.New(be, opts)
	if err != nil {
		return err
	}
	popts := opts
	popts.DryRun = true
	popts.Store = &netctl.MemStore{}
	plan, err := netctl.New(be, popts)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if !dryRun && !noRecover {
		res := ctl.Recover(ctx)
		log.Info("startup recovery", "outcome", res.Outcome, "mode", res.Mode, "err", res.Error)
		if res.Outcome != netctl.OutcomeUnmanaged {
			if err := be.ApplyCurrentFirewall(ctx); err != nil {
				log.Error("firewall apply failed", "err", err)
			}
		}
	}

	// Lost the joined Wi-Fi for a while (e.g. drove away): go to road trip.
	go ctl.Watch(ctx, 15*time.Second)

	gid := -1
	if g, err := user.LookupGroup(group); err == nil {
		gid, _ = strconv.Atoi(g.Gid)
	} else {
		log.Warn("socket group not found; socket is root-only", "group", group)
	}
	if err := os.MkdirAll(filepath.Dir(sock), 0o755); err != nil {
		return err
	}
	l, err := netapi.Listen(sock, gid)
	if err != nil {
		return err
	}
	log.Info("listening", "socket", sock)
	return netapi.Serve(ctx, l, &daemon{ctl: ctl, plan: plan, be: be,
		mc: container.Compose{Run: runner, ComposeFile: cfg.Minecraft.ComposeFile},
		wifi: netapi.WifiInfo{
			APSSID: cfg.AP.SSID, APPSK: sec.APPSK, APAddress: cfg.AP.Address,
			RecoverySSID: cfg.Fallback.SSID, RecoveryPSK: sec.FallbackPSK,
			EthAddress: cfg.Ethernet.Address,
		},
		trust: trusted,
		run:   runner, log: log}, log)
}

func webPort(listen string) int {
	_, p, _ := cutLast(listen, ":")
	n, err := strconv.Atoi(p)
	if err != nil || n == 0 {
		return 80
	}
	return n
}

func cutLast(s, sep string) (string, string, bool) {
	for i := len(s) - len(sep); i >= 0; i-- {
		if s[i:i+len(sep)] == sep {
			return s[:i], s[i+len(sep):], true
		}
	}
	return s, "", false
}
