// craftboxctl is the CraftBox admin CLI. Commands in this file are
// read-only unless explicitly documented otherwise.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/adover06/mineport/internal/config"
	"github.com/adover06/mineport/internal/sysinfo"
)

var version = "dev"

func usage(w io.Writer) {
	fmt.Fprintf(w, `craftboxctl %s

Usage:
  craftboxctl status [-json] [-config PATH]   show host and network status (read-only)
  craftboxctl config check [-config PATH]     validate the configuration file
  craftboxctl net ...                         network mode control (see 'craftboxctl net')
  craftboxctl mc ...                          Minecraft server, worlds, backups (see 'craftboxctl mc')
  craftboxctl web passwd                      set the web dashboard admin password
  craftboxctl version
`, version)
}

func main() {
	if len(os.Args) < 2 {
		usage(os.Stderr)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "status":
		err = cmdStatus(os.Args[2:])
	case "config":
		err = cmdConfig(os.Args[2:])
	case "net":
		err = cmdNet(os.Args[2:])
	case "mc":
		err = cmdMC(os.Args[2:])
	case "web":
		err = cmdWeb(os.Args[2:])
	case "version":
		fmt.Println(version)
	case "-h", "--help", "help":
		usage(os.Stdout)
	default:
		usage(os.Stderr)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

type statusOut struct {
	Host     sysinfo.Host        `json:"host"`
	Wifi     *sysinfo.Interface  `json:"wifi,omitempty"`
	Ethernet *sysinfo.Interface  `json:"ethernet,omitempty"`
	All      []sysinfo.Interface `json:"interfaces"`
	Warnings []string            `json:"warnings,omitempty"`
}

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "JSON output")
	cfgPath := fs.String("config", config.DefaultPath, "config file")
	fs.Parse(args)

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	var out statusOut
	out.Host = (&sysinfo.Prober{DiskPaths: []string{"/", cfg.Minecraft.Dir}}).Probe()
	out.All, err = sysinfo.Discoverer{}.Interfaces()
	if err != nil {
		out.Warnings = append(out.Warnings, err.Error())
	}
	if w, err := sysinfo.Select(out.All, sysinfo.KindWifi, cfg.Interfaces.WifiMAC); err == nil {
		out.Wifi = &w
	} else {
		out.Warnings = append(out.Warnings, err.Error())
	}
	if e, err := sysinfo.Select(out.All, sysinfo.KindEthernet, cfg.Interfaces.EthernetMAC); err == nil {
		out.Ethernet = &e
	} else {
		out.Warnings = append(out.Warnings, err.Error())
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}
	h := out.Host
	fmt.Printf("CraftBox %s on %s\n", version, h.Hostname)
	fmt.Printf("  uptime   %s\n", h.Uptime.Truncate(1e9))
	fmt.Printf("  cpu      %d cores, load %.2f\n", h.CPUs, h.Load1)
	if h.MemTotal > 0 {
		fmt.Printf("  memory   %s free of %s\n", sysinfo.HumanBytes(h.MemAvail), sysinfo.HumanBytes(h.MemTotal))
	}
	for _, d := range h.Disk {
		fmt.Printf("  disk     %s: %s free of %s\n", d.Path, sysinfo.HumanBytes(d.Free), sysinfo.HumanBytes(d.Total))
	}
	fmt.Println()
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ROLE\tIFACE\tKIND\tSTATE\tCARRIER\tADDRESSES")
	for _, it := range out.All {
		if it.Kind == sysinfo.KindLoopback {
			continue
		}
		role := ""
		if out.Wifi != nil && it.Name == out.Wifi.Name {
			role = "wifi"
		}
		if out.Ethernet != nil && it.Name == out.Ethernet.Name {
			role = "ethernet"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%v\t%s\n", role, it.Name, it.Kind, it.OperState, it.Carrier, strings.Join(it.Addrs, " "))
	}
	tw.Flush()
	for _, w := range out.Warnings {
		fmt.Println("warning:", w)
	}
	return nil
}

func cmdConfig(args []string) error {
	if len(args) < 1 || args[0] != "check" {
		return fmt.Errorf("usage: craftboxctl config check [-config PATH]")
	}
	fs := flag.NewFlagSet("config check", flag.ExitOnError)
	cfgPath := fs.String("config", config.DefaultPath, "config file")
	fs.Parse(args[1:])
	if _, err := config.Load(*cfgPath); err != nil {
		return err
	}
	fmt.Println("config OK:", *cfgPath)
	return nil
}
