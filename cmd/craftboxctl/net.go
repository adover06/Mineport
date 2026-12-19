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
	"github.com/adover06/mineport/internal/netctl"
)

// placeholderPSK satisfies validation for planning when secrets.yaml is
// absent; it is never used to configure anything.
const placeholderPSK = "dry-run-placeholder"

func cmdNet(args []string) error {
	if len(args) < 1 || args[0] != "plan" {
		return fmt.Errorf("usage: craftboxctl net plan -to MODE [-ssid SSID] [-ask-psk] [-json]")
	}
	fs := flag.NewFlagSet("net plan", flag.ExitOnError)
	cfgPath := fs.String("config", config.DefaultPath, "config file")
	secPath := fs.String("secrets", config.DefaultSecretsPath, "secrets file")
	to := fs.String("to", "", "target mode: ROADTRIP, CLIENT, SHARE or FALLBACK")
	ssid := fs.String("ssid", "", "Wi-Fi network to join (CLIENT/SHARE)")
	askPSK := fs.Bool("ask-psk", false, "prompt for the Wi-Fi password (validated, never printed)")
	asJSON := fs.Bool("json", false, "JSON output")
	fs.Parse(args[1:])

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
		fmt.Fprint(os.Stderr, "Wi-Fi password: ")
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return err
		}
		req.PSK = string(b)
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
