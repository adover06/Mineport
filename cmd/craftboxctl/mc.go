package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/adover06/mineport/internal/config"
	"github.com/adover06/mineport/internal/minecraft"
	"github.com/adover06/mineport/internal/netapi"
	"github.com/adover06/mineport/internal/rcon"
	"github.com/adover06/mineport/internal/sysinfo"
)

const mcUsage = `usage: craftboxctl mc COMMAND   (run as the craftbox user: sudo -u craftbox craftboxctl mc ...)
  status | start | stop | restart
  logs [-n N]
  cmd "COMMAND"                       run a console command
  settings                            show editable server.properties settings
  set KEY=VALUE [KEY=VALUE...]        change settings (applies on restart)
  whitelist add|remove PLAYER
  worlds                              list worlds
  create NAME [-seed S] [-type normal|flat|large_biomes|amplified]
  select NAME                         switch world (restarts if running)
  delete NAME
  backup NAME | backups NAME
  restore NAME FILE
  export NAME OUT.tar.gz
  import NAME IN.zip|IN.tar.gz
  fetch-server VERSION [-dir DIR]     download + verify the official server jar (installer; needs Internet)`

func newManager() (*minecraft.Manager, error) {
	cfg, err := config.Load(config.DefaultPath)
	if err != nil {
		return nil, err
	}
	return &minecraft.Manager{
		Dir: cfg.Minecraft.Dir, BackupDir: cfg.Backup.Dir, Keep: cfg.Backup.Keep,
		Life: netapi.MinecraftClient{Client: netapi.Client{}},
		Console: minecraft.RCONConsole(cfg.Minecraft.Dir, func(ctx context.Context, addr, pw string) (minecraft.Console, error) {
			return rcon.Dial(ctx, addr, pw)
		}),
		Log: slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})),
	}, nil
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func cmdMC(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("%s", mcUsage)
	}
	if args[0] == "fetch-server" {
		fs := flag.NewFlagSet("fetch-server", flag.ExitOnError)
		dir := fs.String("dir", "", "directory (default: minecraft.dir from the config)")
		fs.Parse(args[1:])
		if fs.NArg() != 1 {
			return fmt.Errorf("usage: craftboxctl mc fetch-server VERSION [-dir DIR]")
		}
		if *dir == "" {
			cfg, err := config.Load(config.DefaultPath)
			if err != nil {
				return err
			}
			*dir = cfg.Minecraft.Dir
		}
		p, err := minecraft.FetchServer(context.Background(), nil, minecraft.ManifestURL, fs.Arg(0), *dir)
		if err != nil {
			return err
		}
		fmt.Println(p)
		return nil
	}
	m, err := newManager()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	op, rest := args[0], args[1:]
	need := func(n int) error {
		if len(rest) < n {
			return fmt.Errorf("%s", mcUsage)
		}
		return nil
	}
	switch op {
	case "status":
		s := m.Status(ctx)
		state := "stopped"
		if s.Running {
			state = "starting"
			if s.Ready {
				state = "running"
			}
		}
		fmt.Printf("minecraft  %s (%s)\nworld      %s\nversion    %s\nplayers    %d/%d %s\n",
			state, s.Container.Status, s.World, s.Version, len(s.Players), s.MaxPlayers, strings.Join(s.Players, ", "))
		if s.Error != "" {
			fmt.Println("error:", s.Error)
		}
	case "start":
		return m.Start(ctx)
	case "stop":
		return m.Stop(ctx)
	case "restart":
		return m.Restart(ctx)
	case "logs":
		fs := flag.NewFlagSet("logs", flag.ExitOnError)
		n := fs.Int("n", 50, "lines")
		fs.Parse(rest)
		lines, err := m.Logs(*n)
		if err != nil {
			return err
		}
		fmt.Println(strings.Join(lines, "\n"))
	case "cmd":
		if err := need(1); err != nil {
			return err
		}
		out, err := m.Command(ctx, strings.Join(rest, " "))
		if err != nil {
			return err
		}
		fmt.Println(out)
	case "settings":
		s, err := m.Settings()
		if err != nil {
			return err
		}
		for _, e := range minecraft.Editable {
			fmt.Printf("%-20s %s\n", e.Key, s[e.Key])
		}
	case "set":
		if err := need(1); err != nil {
			return err
		}
		ch := map[string]string{}
		for _, kv := range rest {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				return fmt.Errorf("expected KEY=VALUE, got %q", kv)
			}
			ch[k] = v
		}
		if err := m.UpdateSettings(ch); err != nil {
			return err
		}
		fmt.Println("saved; restart the server to apply")
	case "whitelist":
		if err := need(2); err != nil {
			return err
		}
		out, err := m.Whitelist(ctx, rest[0] == "add", rest[1])
		if err != nil {
			return err
		}
		fmt.Println(out)
	case "worlds":
		ws, err := m.Worlds()
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "\tNAME\tSIZE\tGENERATED\tMODIFIED")
		for _, w := range ws {
			cur := ""
			if w.Current {
				cur = "*"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%v\t%s\n", cur, w.Name, sysinfo.HumanBytes(uint64(w.SizeBytes)), w.Generated, w.Modified.Format("2006-01-02 15:04"))
		}
		tw.Flush()
	case "create":
		if err := need(1); err != nil {
			return err
		}
		fs := flag.NewFlagSet("create", flag.ExitOnError)
		seed := fs.String("seed", "", "world seed")
		typ := fs.String("type", "normal", "world type")
		fs.Parse(rest[1:])
		return m.CreateWorld(rest[0], *seed, *typ)
	case "select":
		if err := need(1); err != nil {
			return err
		}
		return m.SelectWorld(ctx, rest[0])
	case "delete":
		if err := need(1); err != nil {
			return err
		}
		return m.DeleteWorld(ctx, rest[0])
	case "backup":
		if err := need(1); err != nil {
			return err
		}
		b, err := m.Backup(ctx, rest[0])
		if err != nil {
			return err
		}
		fmt.Printf("%s (%s)\n", b.File, sysinfo.HumanBytes(uint64(b.SizeBytes)))
	case "backups":
		if err := need(1); err != nil {
			return err
		}
		bs, err := m.Backups(rest[0])
		if err != nil {
			return err
		}
		for _, b := range bs {
			fmt.Printf("%s  %s\n", b.File, sysinfo.HumanBytes(uint64(b.SizeBytes)))
		}
	case "restore":
		if err := need(2); err != nil {
			return err
		}
		return m.Restore(ctx, rest[0], rest[1])
	case "export":
		if err := need(2); err != nil {
			return err
		}
		f, err := os.OpenFile(rest[1], os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
		if err != nil {
			return err
		}
		defer f.Close()
		name, err := m.Export(ctx, rest[0], f)
		if err != nil {
			os.Remove(rest[1])
			return err
		}
		fmt.Println("exported", name)
	case "import":
		if err := need(2); err != nil {
			return err
		}
		f, err := os.Open(rest[1])
		if err != nil {
			return err
		}
		defer f.Close()
		return m.Import(ctx, rest[0], f)
	default:
		return fmt.Errorf("%s", mcUsage)
	}
	return nil
}
