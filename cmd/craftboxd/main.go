// craftboxd is CraftBox's unprivileged web daemon: it serves the dashboard
// and JSON API, manages Minecraft files as the craftbox user, and asks
// craftbox-netd (over its Unix socket) for anything that needs root.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/adover06/mineport/internal/auth"
	"github.com/adover06/mineport/internal/config"
	"github.com/adover06/mineport/internal/minecraft"
	"github.com/adover06/mineport/internal/netapi"
	"github.com/adover06/mineport/internal/rcon"
	"github.com/adover06/mineport/internal/sysinfo"
	"github.com/adover06/mineport/internal/web"
	webui "github.com/adover06/mineport/web"
)

var version = "dev"

func main() {
	cfgPath := flag.String("config", config.DefaultPath, "config file")
	sock := flag.String("socket", netapi.DefaultSocket, "craftbox-netd socket")
	listen := flag.String("listen", "", "override web.listen from the config")
	debug := flag.Bool("debug", false, "debug logging")
	flag.Parse()

	lvl := slog.LevelInfo
	if *debug {
		lvl = slog.LevelDebug
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: lvl})).With("svc", "craftboxd")
	slog.SetDefault(log)
	if os.Geteuid() == 0 {
		log.Error("refusing to run as root; craftboxd runs as the craftbox user")
		os.Exit(1)
	}
	if err := run(log, *cfgPath, *sock, *listen); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger, cfgPath, sock, listen string) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	if listen == "" {
		listen = cfg.Web.Listen
	}
	hostname, _ := os.Hostname()
	netc := netapi.Client{Socket: sock}
	mc := &minecraft.Manager{
		Dir: cfg.Minecraft.Dir, BackupDir: cfg.Backup.Dir, Keep: cfg.Backup.Keep, KeepAuto: cfg.Backup.KeepAuto,
		Life: netapi.MinecraftClient{Client: netc},
		Console: minecraft.RCONConsole(cfg.Minecraft.Dir, func(ctx context.Context, addr, pw string) (minecraft.Console, error) {
			return rcon.Dial(ctx, addr, pw)
		}),
		Log: log,
	}
	pass := auth.PasswordFile{Path: cfg.Web.PasswordFile}
	if _, err := pass.Load(); errors.Is(err, auth.ErrNoPassword) {
		log.Warn("no admin password set; the dashboard will refuse logins until one is set",
			"fix", "sudo -u craftbox craftboxctl web passwd")
	} else if err != nil {
		return err
	}
	s := &web.Server{
		Passwords: pass,
		Sessions:  &auth.Sessions{},
		Limiter:   &auth.Limiter{},
		MC:        mc,
		Net:       netc,
		Host:      &sysinfo.Prober{DiskPaths: []string{"/", cfg.Minecraft.Dir}},
		Static:    webui.FS(),
		ClientDir: cfg.Web.ClientDir,
		Info: web.Info{
			Version: version, Hostname: hostname, MCPort: cfg.Minecraft.Port,
			ConfirmSeconds: int(cfg.Fallback.ConfirmTimeout.Seconds()),
		},
		Log: log,
	}
	srv := &http.Server{
		Addr:              listen,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    32 << 10,
		// No overall Read/WriteTimeout: world uploads and exports are large.
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Game loop (every 5 s): road-trip rules and starter kits, the LAN
	// announcement's readiness/MOTD, and automatic checkpoints while people
	// are playing.
	var lanReady atomic.Bool
	var lanMOTD atomic.Value
	lanMOTD.Store("CraftBox")
	go func() {
		var lastAuto time.Time
		playedSince := false
		for {
			c, cancel := context.WithTimeout(ctx, 20*time.Second)
			st := mc.Status(c)
			lanReady.Store(st.Ready)
			if v, err := mc.Settings(); err == nil && v["motd"] != "" {
				lanMOTD.Store(v["motd"])
			}
			mc.Tick(c, st)
			cancel()
			if st.Ready && len(st.Players) > 0 {
				if lastAuto.IsZero() {
					lastAuto = time.Now() // first checkpoint one interval after play starts
				}
				playedSince = true
			}
			if every := cfg.Backup.AutoEvery.Duration; every > 0 && playedSince && time.Since(lastAuto) >= every && st.World != "" {
				bc, bcancel := context.WithTimeout(ctx, 10*time.Minute)
				if b, err := mc.Checkpoint(bc, st.World, "", true); err != nil {
					log.Error("automatic checkpoint failed", "world", st.World, "err", err)
				} else {
					log.Info("automatic checkpoint", "world", st.World, "file", b.File)
				}
				bcancel()
				lastAuto, playedSince = time.Now(), len(st.Players) > 0
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
	}()
	go minecraft.AnnounceLAN(ctx, cfg.Minecraft.Port, lanReady.Load, func() string { return lanMOTD.Load().(string) }, log)
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("listening", "addr", listen, "version", version)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shut)
}
