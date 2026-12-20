// Package nm implements netctl.Backend on top of NetworkManager's nmcli.
//
// CraftBox owns only profiles whose names start with "craftbox-"; it never
// edits or deletes other profiles.
package nm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/adover06/mineport/internal/execx"
)

const (
	NmcliPath = "/usr/bin/nmcli"

	ProfileEth      = "craftbox-eth"
	ProfileAP       = "craftbox-ap"
	ProfileRecovery = "craftbox-recovery"
	clientPrefix    = "craftbox-client-"
)

// ClientProfile returns the stable profile name for a client SSID. The SSID
// is hashed so arbitrary characters never end up in profile names.
func ClientProfile(ssid string) string {
	h := sha256.Sum256([]byte(ssid))
	return clientPrefix + hex.EncodeToString(h[:4])
}

// splitTerse splits one line of `nmcli -t` output on unescaped ':' and
// unescapes "\:" and "\\".
func splitTerse(line string) []string {
	var out []string
	var b strings.Builder
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == '\\' && i+1 < len(line):
			i++
			b.WriteByte(line[i])
		case c == ':':
			out = append(out, b.String())
			b.Reset()
		default:
			b.WriteByte(c)
		}
	}
	return append(out, b.String())
}

// parseFields parses `nmcli -t -f A,B show X` output ("A:value" lines) into
// a map. Repeated keys like IP4.ADDRESS[1] keep their index suffix.
func parseFields(out []byte) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		k, v, ok := strings.Cut(line, ":")
		if ok {
			m[k] = v
		}
	}
	return m
}

type nmcli struct {
	r execx.Runner
}

func (n nmcli) run(ctx context.Context, args ...string) ([]byte, error) {
	res, err := n.r.Run(ctx, execx.Cmd{Path: NmcliPath, Args: args})
	return res.Stdout, err
}

func (n nmcli) runStdin(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	res, err := n.r.Run(ctx, execx.Cmd{Path: NmcliPath, Args: args, Stdin: stdin})
	return res.Stdout, err
}

// profiles returns the names of all saved connection profiles.
func (n nmcli) profiles(ctx context.Context) (map[string]bool, error) {
	out, err := n.run(ctx, "-t", "-f", "NAME", "connection", "show")
	if err != nil {
		return nil, err
	}
	m := map[string]bool{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if l != "" {
			m[splitTerse(l)[0]] = true
		}
	}
	return m, nil
}

// upsert creates profile name with addArgs, or modifies it with props if it
// already exists. props are "key value" pairs shared by both.
func (n nmcli) upsert(ctx context.Context, exists bool, name string, addArgs []string, props []string) error {
	if exists {
		_, err := n.run(ctx, append([]string{"connection", "modify", "id", name}, props...)...)
		return err
	}
	args := append([]string{"connection", "add", "con-name", name}, addArgs...)
	_, err := n.run(ctx, append(args, props...)...)
	return err
}

// setPSK stores a Wi-Fi password in a profile without putting it on the
// command line: nmcli's editor reads commands from stdin. The stored value
// is read back and compared, because the editor normalises some input.
func (n nmcli) setPSK(ctx context.Context, name, psk string) error {
	script := fmt.Sprintf("set wifi-sec.psk %s\nsave persistent\nquit\n", psk)
	if _, err := n.runStdin(ctx, []byte(script), "connection", "edit", "id", name); err != nil {
		return err
	}
	out, err := n.run(ctx, "-s", "-t", "-f", "802-11-wireless-security.psk", "connection", "show", "id", name)
	if err != nil {
		return err
	}
	if unescapeTerse(parseFields(out)["802-11-wireless-security.psk"]) != psk {
		return errors.New("NetworkManager did not store the password as given")
	}
	return nil
}

func unescapeTerse(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

type deviceInfo struct {
	State      string // e.g. "100 (connected)"
	Connection string
	IPv4       string
}

func (n nmcli) device(ctx context.Context, dev string) (deviceInfo, error) {
	out, err := n.run(ctx, "-t", "-f", "GENERAL.STATE,GENERAL.CONNECTION,IP4.ADDRESS", "device", "show", dev)
	if err != nil {
		return deviceInfo{}, err
	}
	m := parseFields(out)
	return deviceInfo{State: m["GENERAL.STATE"], Connection: m["GENERAL.CONNECTION"], IPv4: m["IP4.ADDRESS[1]"]}, nil
}

func (n nmcli) wifiProfile(ctx context.Context, name string) (mode, ssid string, err error) {
	out, err := n.run(ctx, "-t", "-f", "802-11-wireless.mode,802-11-wireless.ssid", "connection", "show", "id", name)
	if err != nil {
		return "", "", err
	}
	m := parseFields(out)
	return m["802-11-wireless.mode"], m["802-11-wireless.ssid"], nil
}

// ScanResult is one visible Wi-Fi network.
type ScanResult struct {
	SSID     string `json:"ssid"`
	Signal   int    `json:"signal"`
	Security string `json:"security"`
	InUse    bool   `json:"in_use"`
	// Cached: remembered from an earlier scan (the radio can't scan while
	// it is CraftBox's own access point).
	Cached bool `json:"cached,omitempty"`
}

func parseScan(out []byte) []ScanResult {
	best := map[string]ScanResult{}
	var order []string
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := splitTerse(l)
		if len(f) < 4 || f[1] == "" {
			continue
		}
		var sig int
		fmt.Sscanf(f[2], "%d", &sig)
		r := ScanResult{InUse: f[0] == "*", SSID: f[1], Signal: sig, Security: f[3]}
		prev, seen := best[r.SSID]
		if !seen {
			order = append(order, r.SSID)
		}
		if !seen || r.Signal > prev.Signal || r.InUse {
			r.InUse = r.InUse || prev.InUse
			best[r.SSID] = r
		}
	}
	out2 := make([]ScanResult, 0, len(order))
	for _, s := range order {
		out2 = append(out2, best[s])
	}
	return out2
}
