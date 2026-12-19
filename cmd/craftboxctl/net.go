package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/adover06/mineport/internal/config"
	"github.com/adover06/mineport/internal/netapi"
	"github.com/adover06/mineport/internal/netctl"
)

// placeholderPSK satisfies validation for planning when secrets.yaml is
// absent; it is never used to configure anything.
const placeholderPSK = "dry-run-placeholder"

const netUsage = `usage:
  craftboxctl net plan -to MODE [-ssid SSID] [-ask-psk]   dry-run from sysfs (works without netd)
  craftboxctl net status                                   mode and interface state (via netd)
  craftboxctl net scan                                     nearby Wi-Fi networks
  craftboxctl net apply -to MODE [-ssid SSID] [-ask-psk] [-permanent]
        provisional by default: confirm with 'net confirm TXID' from a NEW
        session within the confirm timeout, or the change is reverted
  craftboxctl net confirm TXID
  craftboxctl net fallback                                 switch to the recovery AP now
  craftboxctl net forget -ssid SSID
  craftboxctl net trust -ssid SSID [-off]                  your own network: allow the dashboard and SSH from it`

func cmdNet(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("%s", netUsage)
	}
	switch args[0] {
	case "plan":
		return cmdNetPlan(args[1:])
	case "status", "scan", "apply", "confirm", "fallback", "forget", "trust":
		return cmdNetRemote(args[0], args[1:])
	}
	return fmt.Errorf("%s", netUsage)
}

func readPSK() (string, error) {
	fmt.Fprint(os.Stderr, "Wi-Fi password (empty for open/saved network): ")
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	return string(b), err
}

func cmdNetRemote(op string, args []string) error {
	fs := flag.NewFlagSet("net "+op, flag.ExitOnError)
	sock := fs.String("socket", netapi.DefaultSocket, "netd socket")
	to := fs.String("to", "", "target mode")
	ssid := fs.String("ssid", "", "Wi-Fi SSID")
	askPSK := fs.Bool("ask-psk", false, "prompt for the Wi-Fi password")
	permanent := fs.Bool("permanent", false, "apply without a confirm deadline (no automatic revert)")
	asJSON := fs.Bool("json", false, "JSON output")
	off := fs.Bool("off", false, "trust: remove trust instead of adding it")
	fs.Parse(args)

	req := netapi.Request{Op: netapi.Op(op), SSID: *ssid}
	switch op {
	case "apply":
		req.Mode = netctl.Mode(strings.ToUpper(*to))
		req.Provisional = !*permanent
		if *askPSK {
			p, err := readPSK()
			if err != nil {
				return err
			}
			req.PSK = p
		}
	case "trust":
		req.Trusted = !*off
	case "confirm":
		if fs.NArg() != 1 {
			return fmt.Errorf("usage: craftboxctl net confirm TXID")
		}
		req.TxID = fs.Arg(0)
	}
	resp, err := netapi.Client{Socket: *sock}.Do(context.Background(), req)
	if *asJSON || err != nil && resp.Result == nil {
		if err != nil {
			return err
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(resp)
	}
	switch {
	case resp.Status != nil:
		s := resp.Status
		fmt.Printf("mode      %s\n", s.Mode)
		fmt.Printf("wifi      %s %s %q %s\n", s.Net.Wifi.Device, s.Net.Wifi.State, s.Net.Wifi.SSID, s.Net.Wifi.Addr)
		fmt.Printf("ethernet  %s carrier=%v %s\n", s.Net.Ethernet.Device, s.Net.Ethernet.Carrier, s.Net.Ethernet.Addr)
		fmt.Printf("sharing   %v\n", s.Net.Sharing)
		fmt.Printf("trusted   %q\n", s.Trusted)
		if s.Pending != nil {
			fmt.Printf("PENDING   tx %s -> %s, confirm by %s\n", s.Pending.TxID, s.Pending.To.Mode, s.Pending.ConfirmBy.Format("15:04:05"))
		}
	case resp.Scan != nil:
		for _, n := range resp.Scan {
			mark := " "
			if n.InUse {
				mark = "*"
			}
			fmt.Printf("%s %3d%%  %-12s %s\n", mark, n.Signal, n.Security, n.SSID)
		}
	case resp.Result != nil:
		r := resp.Result
		fmt.Printf("%s -> %s: %s (now %s)\n", r.From, r.To, r.Outcome, r.Mode)
		for _, w := range r.Warnings {
			fmt.Println("warning:", w)
		}
		if r.Outcome == netctl.OutcomePending {
			fmt.Printf("\nConfirm before %s from a new session, or it reverts:\n  craftboxctl net confirm %s\n",
				r.ConfirmBy.Format("15:04:05"), r.TxID)
		}
	default:
		fmt.Println("ok")
	}
	return err
}

func cmdNetPlan(args []string) error {
	fs := flag.NewFlagSet("net plan", flag.ExitOnError)
	cfgPath := fs.String("config", config.DefaultPath, "config file")
	secPath := fs.String("secrets", config.DefaultSecretsPath, "secrets file")
	to := fs.String("to", "", "target mode: ROADTRIP, CLIENT, SHARE or FALLBACK")
	ssid := fs.String("ssid", "", "Wi-Fi network to join (CLIENT/SHARE)")
	askPSK := fs.Bool("ask-psk", false, "prompt for the Wi-Fi password (validated, never printed)")
	asJSON := fs.Bool("json", false, "JSON output")
	fs.Parse(args)

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	sec, err := config.LoadSecrets(*secPath)
	if err != nil {
		sec = config.Secrets{APPSK: placeholderPSK, FallbackPSK: placeholderPSK}
	}
	if sec.APPSK == "" {
		sec.APPSK = placeholderPSK
	}
	if sec.FallbackPSK == "" {
		sec.FallbackPSK = placeholderPSK
	}
	req := netctl.Request{Mode: netctl.Mode(strings.ToUpper(*to)), SSID: *ssid}
	if *askPSK {
		p, err := readPSK()
		if err != nil {
			return err
		}
		req.PSK = p
	}

	ctl, err := netctl.New(netctl.ReadOnlyBackend{
		WifiMAC: cfg.Interfaces.WifiMAC, EthernetMAC: cfg.Interfaces.EthernetMAC,
	}, netctl.Options{
		AP:       netctl.APSpec{SSID: cfg.AP.SSID, PSK: sec.APPSK, Address: cfg.AP.Address, Channel: cfg.AP.Channel, Country: cfg.AP.Country},
		Fallback: netctl.APSpec{SSID: cfg.Fallback.SSID, PSK: sec.FallbackPSK, Address: cfg.AP.Address, Country: cfg.AP.Country},
		Ethernet: netctl.EthSpec{Address: cfg.Ethernet.Address},
		ShareNAT: cfg.Ethernet.ShareInternet,
		DryRun:   true,
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		return err
	}
	st, _ := ctl.Status(context.Background())
	res, err := ctl.Apply(context.Background(), req)
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		enc.Encode(struct {
			Current netctl.Status `json:"current"`
			Plan    netctl.Result `json:"plan"`
		}{st, res})
		return err
	}
	if err != nil {
		return err
	}
	fmt.Printf("DRY RUN — nothing will be changed.\n\n")
	fmt.Printf("Current: wifi %s on %s (%s), ethernet %s carrier=%v\n",
		st.Wifi.State, st.Wifi.Device, orNone(st.Wifi.Addr), st.Ethernet.Device, st.Ethernet.Carrier)
	fmt.Printf("Target:  %s\n\nSteps:\n", res.To)
	for i, s := range res.Steps {
		fmt.Printf("  %d. %s\n", i+1, s)
	}
	fmt.Printf("  %d. verify the new state within %s, else roll back (or fall back to AP %q)\n",
		len(res.Steps)+1, cfg.Fallback.VerifyTimeout, cfg.Fallback.SSID)
	for _, w := range res.Warnings {
		fmt.Println("warning:", w)
	}
	return nil
}

func orNone(s string) string {
	if s == "" {
		return "no address"
	}
	return s
}
