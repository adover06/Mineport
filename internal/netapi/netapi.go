// Package netapi is the privilege boundary between the unprivileged
// craftboxd (and craftboxctl) and the root craftbox-netd.
//
// Protocol: one JSON request per connection over a Unix socket, one JSON
// response back. Only the operations listed in Op are accepted; every
// argument is validated by netd regardless of what the client checked.
package netapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"time"

	"github.com/adover06/mineport/internal/container"
	"github.com/adover06/mineport/internal/netctl"
	"github.com/adover06/mineport/internal/nm"
	"github.com/adover06/mineport/internal/validate"
)

const DefaultSocket = "/run/craftbox/netd.sock"

type Op string

const (
	OpStatus   Op = "status"
	OpScan     Op = "scan"
	OpPlan     Op = "plan" // dry-run of apply
	OpApply    Op = "apply"
	OpConfirm  Op = "confirm"
	OpForget   Op = "forget"
	OpFallback Op = "fallback"

	// Minecraft container lifecycle (fixed docker compose invocations).
	OpMCStart   Op = "mc_start"
	OpMCStop    Op = "mc_stop"
	OpMCRestart Op = "mc_restart"
	OpMCState   Op = "mc_state"

	// OpWifiInfo returns the AP and recovery AP names and passwords so the
	// authenticated admin can see them in the web UI. The socket is limited
	// to root and the craftbox group.
	OpWifiInfo Op = "wifi_info"

	// OpTrust marks an upstream SSID as the owner's own network (dashboard
	// and SSH allowed from its LAN) or removes that trust.
	OpTrust Op = "trust"

	// Power: fixed systemctl invocations, run shortly after replying.
	OpReboot   Op = "reboot"
	OpPoweroff Op = "poweroff"
)

// WifiInfo describes the networks CraftBox broadcasts itself.
type WifiInfo struct {
	APSSID       string `json:"ap_ssid"`
	APPSK        string `json:"ap_psk"`
	APAddress    string `json:"ap_address"`
	RecoverySSID string `json:"recovery_ssid"`
	RecoveryPSK  string `json:"recovery_psk"`
	EthAddress   string `json:"eth_address"`
}

type Request struct {
	Op          Op          `json:"op"`
	Mode        netctl.Mode `json:"mode,omitempty"`
	SSID        string      `json:"ssid,omitempty"`
	PSK         string      `json:"psk,omitempty"`
	Provisional bool        `json:"provisional,omitempty"`
	TxID        string      `json:"tx_id,omitempty"`
	Trusted     bool        `json:"trusted,omitempty"`
}

type StatusInfo struct {
	Mode    netctl.Mode     `json:"mode"`
	Pending *netctl.Pending `json:"pending,omitempty"`
	Net     netctl.Status   `json:"net"`
	// Trusted lists the owner's own upstream networks.
	Trusted []string `json:"trusted_networks"`
}

type Response struct {
	OK     bool             `json:"ok"`
	Error  string           `json:"error,omitempty"`
	Status *StatusInfo      `json:"status,omitempty"`
	Scan   []nm.ScanResult  `json:"scan,omitempty"`
	Result *netctl.Result   `json:"result,omitempty"`
	MC     *container.State `json:"mc,omitempty"`
	Wifi   *WifiInfo        `json:"wifi,omitempty"`
}

// Handler is what the server needs from netd.
type Handler interface {
	Controller() *netctl.Controller
	Planner() *netctl.Controller // dry-run controller on the same backend
	Scan(ctx context.Context) ([]nm.ScanResult, error)
	Forget(ctx context.Context, ssid string) error
	Minecraft() Container
	WifiInfo() WifiInfo
	TrustedNetworks() []string
	// Trust updates the trusted list and re-applies the firewall.
	Trust(ctx context.Context, ssid string, on bool) error
	// Power schedules a reboot ("reboot") or shutdown ("poweroff").
	Power(action Op) error
}

// Container is the Minecraft container lifecycle.
type Container interface {
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
	Restart(ctx context.Context) error
	State(ctx context.Context) (container.State, error)
}

const maxRequest = 4096

// Serve accepts connections until ctx is cancelled.
func Serve(ctx context.Context, l net.Listener, h Handler, log *slog.Logger) error {
	go func() { <-ctx.Done(); l.Close() }()
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go handleConn(ctx, c, h, log)
	}
}

func handleConn(ctx context.Context, c net.Conn, h Handler, log *slog.Logger) {
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	var req Request
	if err := json.NewDecoder(io.LimitReader(c, maxRequest)).Decode(&req); err != nil {
		writeResp(c, Response{Error: "malformed request"})
		return
	}
	c.SetReadDeadline(time.Time{})
	c.SetWriteDeadline(time.Now().Add(5 * time.Minute))
	// Read-only polls (the dashboard asks every few seconds) log at debug;
	// anything that changes state logs at info.
	lvl := slog.LevelInfo
	switch req.Op {
	case OpStatus, OpMCState, OpWifiInfo, OpScan:
		lvl = slog.LevelDebug
	}
	log.Log(ctx, lvl, "netd request", "op", req.Op, "mode", req.Mode, "ssid", req.SSID, "provisional", req.Provisional, "trusted", req.Trusted)
	resp := dispatch(ctx, h, req)
	if !resp.OK {
		log.Warn("netd request failed", "op", req.Op, "err", resp.Error)
	}
	writeResp(c, resp)
}

func writeResp(w io.Writer, r Response) {
	json.NewEncoder(w).Encode(r)
}

func dispatch(ctx context.Context, h Handler, req Request) Response {
	ctl := h.Controller()
	switch req.Op {
	case OpStatus:
		st, err := ctl.Status(ctx)
		if err != nil {
			return Response{Error: err.Error()}
		}
		return Response{OK: true, Status: &StatusInfo{Mode: ctl.Mode(), Pending: ctl.PendingTx(), Net: st, Trusted: h.TrustedNetworks()}}
	case OpScan:
		r, err := h.Scan(ctx)
		if err != nil {
			return Response{Error: err.Error()}
		}
		return Response{OK: true, Scan: r}
	case OpPlan, OpApply:
		r := netctl.Request{Mode: req.Mode, SSID: req.SSID, PSK: req.PSK, Provisional: req.Provisional}
		c := ctl
		if req.Op == OpPlan {
			c = h.Planner()
		}
		res, err := c.Apply(ctx, r)
		return resultResp(res, err)
	case OpConfirm:
		res, err := ctl.Confirm(req.TxID)
		return resultResp(res, err)
	case OpFallback:
		res, err := ctl.Apply(ctx, netctl.Request{Mode: netctl.ModeFallback})
		return resultResp(res, err)
	case OpForget:
		if err := validate.SSID(req.SSID); err != nil {
			return Response{Error: err.Error()}
		}
		if err := h.Forget(ctx, req.SSID); err != nil {
			return Response{Error: err.Error()}
		}
		return Response{OK: true}
	case OpMCStart, OpMCStop, OpMCRestart, OpMCState:
		return mcOp(ctx, h.Minecraft(), req.Op)
	case OpTrust:
		if err := validate.SSID(req.SSID); err != nil {
			return Response{Error: err.Error()}
		}
		if err := h.Trust(ctx, req.SSID, req.Trusted); err != nil {
			return Response{Error: err.Error()}
		}
		return Response{OK: true}
	case OpWifiInfo:
		wi := h.WifiInfo()
		return Response{OK: true, Wifi: &wi}
	case OpReboot, OpPoweroff:
		if err := h.Power(req.Op); err != nil {
			return Response{Error: err.Error()}
		}
		return Response{OK: true}
	}
	return Response{Error: fmt.Sprintf("unknown operation %q", req.Op)}
}

func mcOp(ctx context.Context, c Container, op Op) Response {
	if c == nil {
		return Response{Error: "Minecraft is not configured"}
	}
	var err error
	switch op {
	case OpMCStart:
		err = c.Start(ctx)
	case OpMCStop:
		err = c.Stop(ctx)
	case OpMCRestart:
		err = c.Restart(ctx)
	}
	if err != nil {
		return Response{Error: err.Error()}
	}
	st, err := c.State(ctx)
	if err != nil {
		return Response{Error: err.Error()}
	}
	return Response{OK: true, MC: &st}
}

// MinecraftClient implements minecraft.Lifecycle over the helper socket.
type MinecraftClient struct{ Client Client }

func (m MinecraftClient) call(ctx context.Context, op Op) (container.State, error) {
	r, err := m.Client.Do(ctx, Request{Op: op})
	if err != nil {
		return container.State{}, err
	}
	if r.MC == nil {
		return container.State{}, errors.New("helper returned no container state")
	}
	return *r.MC, nil
}

func (m MinecraftClient) Start(ctx context.Context) error {
	_, err := m.call(ctx, OpMCStart)
	return err
}
func (m MinecraftClient) Stop(ctx context.Context) error { _, err := m.call(ctx, OpMCStop); return err }
func (m MinecraftClient) Restart(ctx context.Context) error {
	_, err := m.call(ctx, OpMCRestart)
	return err
}
func (m MinecraftClient) State(ctx context.Context) (container.State, error) {
	return m.call(ctx, OpMCState)
}

func resultResp(res netctl.Result, err error) Response {
	r := Response{OK: err == nil, Result: &res}
	if err != nil {
		r.Error = err.Error()
	}
	return r
}

// Listen creates the socket with mode 0660 so only root and the craftbox
// group can connect.
func Listen(path string, gid int) (net.Listener, error) {
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is not a socket", path)
		}
		os.Remove(path)
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o660); err != nil {
		l.Close()
		return nil, err
	}
	if gid >= 0 {
		if err := os.Chown(path, 0, gid); err != nil {
			l.Close()
			return nil, err
		}
	}
	return l, nil
}

// Client talks to netd.
type Client struct {
	Socket  string
	Timeout time.Duration
}

func (c Client) Do(ctx context.Context, req Request) (Response, error) {
	sock := c.Socket
	if sock == "" {
		sock = DefaultSocket
	}
	timeout := c.Timeout
	if timeout == 0 {
		timeout = 5 * time.Minute
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", sock)
	if err != nil {
		return Response{}, fmt.Errorf("cannot reach craftbox-netd: %w", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(timeout))
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return Response{}, err
	}
	var resp Response
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		return Response{}, err
	}
	if !resp.OK && resp.Error != "" {
		return resp, errors.New(resp.Error)
	}
	return resp, nil
}
