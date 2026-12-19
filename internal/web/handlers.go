package web

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/adover06/mineport/internal/minecraft"
	"github.com/adover06/mineport/internal/netapi"
	"github.com/adover06/mineport/internal/netctl"
	"github.com/adover06/mineport/internal/validate"
)

// userErr reports a failed operation as 400 unless a more specific status
// applies. Manager and netd errors are written for humans.
func userErr(err error) error {
	if err == nil || statusFor(err) != http.StatusInternalServerError {
		return err
	}
	return httpErr(http.StatusBadRequest, err.Error())
}

// --- Minecraft ---

func (s *Server) mcStatus(w http.ResponseWriter, r *http.Request) error {
	return ok(w, s.MC.Status(r.Context()))
}

func (s *Server) mcAction(w http.ResponseWriter, r *http.Request) error {
	ctx, cancel := longCtx(r)
	defer cancel()
	var err error
	switch r.PathValue("action") {
	case "start":
		err = s.MC.Start(ctx)
	case "stop":
		err = s.MC.Stop(ctx)
	case "restart":
		err = s.MC.Restart(ctx)
	default:
		return httpErr(http.StatusNotFound, "unknown action")
	}
	if err != nil {
		return userErr(err)
	}
	if r.PathValue("action") != "stop" {
		return ok(w, s.MC.WaitReady(ctx, readyWait))
	}
	return ok(w, s.MC.Status(ctx))
}

// readyWait is how long start/restart/world-switch requests wait for
// Minecraft to finish loading, so the UI can say "join now" truthfully.
var readyWait = 90 * time.Second

func (s *Server) mcLogs(w http.ResponseWriter, r *http.Request) error {
	n := 200
	if v := r.URL.Query().Get("n"); v != "" {
		var err error
		if n, err = strconv.Atoi(v); err != nil || n < 1 || n > 2000 {
			return httpErr(http.StatusBadRequest, "n must be 1-2000")
		}
	}
	lines, err := s.MC.Logs(n)
	if errors.Is(err, os.ErrNotExist) {
		lines, err = []string{}, nil
	}
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"lines": lines})
}

func (s *Server) mcCommand(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Command string `json:"command"`
	}
	if err := readJSON(r, &req); err != nil {
		return err
	}
	out, err := s.MC.Command(r.Context(), req.Command)
	if err != nil {
		return userErr(err)
	}
	s.Log.Info("console command", "cmd", firstToken(req.Command))
	return ok(w, map[string]string{"output": out})
}

func (s *Server) mcCommands(w http.ResponseWriter, r *http.Request) error {
	cs, err := s.MC.Commands(r.Context())
	if err != nil {
		return userErr(err)
	}
	return ok(w, map[string]any{"commands": cs})
}

// firstToken logs only the command name, not its arguments (which could be
// a player's chat or anything else the admin did not mean to persist).
func firstToken(s string) string {
	for i, c := range s {
		if c == ' ' {
			return s[:i]
		}
	}
	return s
}

func (s *Server) mcSettings(w http.ResponseWriter, r *http.Request) error {
	vals, err := s.MC.Settings()
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"values": vals, "fields": minecraft.Editable})
}

func (s *Server) mcUpdateSettings(w http.ResponseWriter, r *http.Request) error {
	var req map[string]string
	if err := readJSON(r, &req); err != nil {
		return err
	}
	if err := s.MC.UpdateSettings(req); err != nil {
		return userErr(err)
	}
	return ok(w, map[string]any{"ok": true, "restart_needed": s.MC.Status(r.Context()).Running})
}

func (s *Server) mcWhitelist(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Player string `json:"player"`
		Add    bool   `json:"add"`
	}
	if err := readJSON(r, &req); err != nil {
		return err
	}
	out, err := s.MC.Whitelist(r.Context(), req.Add, req.Player)
	if err != nil {
		return userErr(err)
	}
	return ok(w, map[string]string{"output": out})
}

// --- worlds and backups ---

func (s *Server) worlds(w http.ResponseWriter, r *http.Request) error {
	ws, err := s.MC.Worlds()
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"worlds": ws, "current": s.MC.CurrentWorld()})
}

func (s *Server) createWorld(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Name   string `json:"name"`
		Seed   string `json:"seed"`
		Type   string `json:"type"`
		Preset string `json:"preset"`
	}
	if err := readJSON(r, &req); err != nil {
		return err
	}
	if req.Type == "" {
		req.Type = "normal"
	}
	if err := s.MC.CreateWorldPreset(req.Name, req.Seed, req.Type, req.Preset); err != nil {
		return userErr(err)
	}
	return ok(w, nil)
}

func (s *Server) selectWorld(w http.ResponseWriter, r *http.Request) error {
	name, err := worldName(r)
	if err != nil {
		return err
	}
	ctx, cancel := longCtx(r)
	defer cancel()
	// "Play this world": switch (restarting if it was running), then make
	// sure the server is actually up, even if it had been stopped.
	if err := s.MC.SelectWorld(ctx, name); err != nil {
		return userErr(err)
	}
	if !s.MC.Status(ctx).Running {
		if err := s.MC.Start(ctx); err != nil {
			return userErr(fmt.Errorf("world selected, but the server did not start: %w", err))
		}
	}
	return ok(w, s.MC.WaitReady(ctx, readyWait))
}

func (s *Server) deleteWorld(w http.ResponseWriter, r *http.Request) error {
	name, err := worldName(r)
	if err != nil {
		return err
	}
	// Require the name to be typed back: an accidental click must not
	// delete a world (a final backup is still taken).
	if r.URL.Query().Get("confirm") != name {
		return httpErr(http.StatusBadRequest, "type the world name to confirm deletion")
	}
	ctx, cancel := longCtx(r)
	defer cancel()
	return okOr(w, userErr(s.MC.DeleteWorld(ctx, name)))
}

func (s *Server) backupWorld(w http.ResponseWriter, r *http.Request) error {
	name, err := worldName(r)
	if err != nil {
		return err
	}
	// Optional body {"label": "before the nether"} makes a named checkpoint.
	var req struct {
		Label string `json:"label"`
	}
	if r.ContentLength > 0 {
		if err := readJSON(r, &req); err != nil {
			return err
		}
	}
	ctx, cancel := longCtx(r)
	defer cancel()
	b, err := s.MC.Checkpoint(ctx, name, req.Label, false)
	if err != nil {
		return userErr(err)
	}
	return ok(w, b)
}

func (s *Server) listBackups(w http.ResponseWriter, r *http.Request) error {
	name, err := worldName(r)
	if err != nil {
		return err
	}
	bs, err := s.MC.Backups(name)
	if err != nil {
		return userErr(err)
	}
	if bs == nil {
		bs = []minecraft.Backup{}
	}
	return ok(w, map[string]any{"backups": bs})
}

func (s *Server) restoreWorld(w http.ResponseWriter, r *http.Request) error {
	name, err := worldName(r)
	if err != nil {
		return err
	}
	var req struct {
		File string `json:"file"`
	}
	if err := readJSON(r, &req); err != nil {
		return err
	}
	ctx, cancel := longCtx(r)
	defer cancel()
	return okOr(w, userErr(s.MC.Restore(ctx, name, req.File)))
}

func (s *Server) downloadBackup(w http.ResponseWriter, r *http.Request) error {
	name, err := worldName(r)
	if err != nil {
		return err
	}
	p, err := s.MC.BackupPath(name, r.PathValue("file"))
	if err != nil {
		return userErr(err)
	}
	f, err := os.Open(p)
	if err != nil {
		return httpErr(http.StatusNotFound, "no such backup")
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fi.Name()))
	http.ServeContent(w, r, fi.Name(), fi.ModTime(), f)
	return nil
}

func (s *Server) exportWorld(w http.ResponseWriter, r *http.Request) error {
	name, err := worldName(r)
	if err != nil {
		return err
	}
	ctx, cancel := longCtx(r)
	defer cancel()
	// The manager makes a fresh live-safe backup and streams it; headers are
	// sent before the first byte so errors after that just cut the download.
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q",
		fmt.Sprintf("%s-%s.tar.gz", name, time.Now().UTC().Format("20060102-150405"))))
	if _, err := s.MC.Export(ctx, name, w); err != nil {
		s.Log.Error("export failed", "world", name, "err", err)
		return userErr(err) // only rendered if nothing was written yet
	}
	return nil
}

func (s *Server) importWorld(w http.ResponseWriter, r *http.Request) error {
	name, err := worldName(r)
	if err != nil {
		return err
	}
	if r.ContentLength > MaxUpload {
		return httpErr(http.StatusRequestEntityTooLarge, "upload too large")
	}
	body := http.MaxBytesReader(w, r.Body, MaxUpload)
	ctx, cancel := longCtx(r)
	defer cancel()
	return okOr(w, userErr(s.MC.Import(ctx, name, body)))
}

func okOr(w http.ResponseWriter, err error) error {
	if err != nil {
		return err
	}
	return ok(w, nil)
}

// --- network ---

func (s *Server) netDo(r *http.Request, req netapi.Request) (netapi.Response, error) {
	resp, err := s.Net.Do(r.Context(), req)
	return resp, userErr(err)
}

func (s *Server) netStatus(w http.ResponseWriter, r *http.Request) error {
	resp, err := s.netDo(r, netapi.Request{Op: netapi.OpStatus})
	if err != nil {
		return err
	}
	return ok(w, resp.Status)
}

func (s *Server) netScan(w http.ResponseWriter, r *http.Request) error {
	resp, err := s.netDo(r, netapi.Request{Op: netapi.OpScan})
	if err != nil {
		return err
	}
	if resp.Scan == nil {
		return ok(w, map[string]any{"networks": []any{}})
	}
	return ok(w, map[string]any{"networks": resp.Scan})
}

func (s *Server) netWifiInfo(w http.ResponseWriter, r *http.Request) error {
	resp, err := s.netDo(r, netapi.Request{Op: netapi.OpWifiInfo})
	if err != nil {
		return err
	}
	return ok(w, resp.Wifi)
}

type modeRequest struct {
	Mode netctl.Mode `json:"mode"`
	SSID string      `json:"ssid"`
	PSK  string      `json:"psk"`
}

func (m modeRequest) validate() error {
	if !m.Mode.Valid() {
		return httpErr(http.StatusBadRequest, "unknown mode")
	}
	if m.Mode.NeedsUpstream() {
		if err := validate.SSID(m.SSID); err != nil {
			return badRequest(err)
		}
		if err := validate.OptionalPSK(m.PSK); err != nil {
			return badRequest(err)
		}
	}
	return nil
}

func (s *Server) netPlan(w http.ResponseWriter, r *http.Request) error {
	var m modeRequest
	if err := readJSON(r, &m); err != nil {
		return err
	}
	if err := m.validate(); err != nil {
		return err
	}
	resp, err := s.netDo(r, netapi.Request{Op: netapi.OpPlan, Mode: m.Mode, SSID: m.SSID, PSK: m.PSK})
	if err != nil {
		return err
	}
	return ok(w, resp.Result)
}

// netApply always asks for a provisional change: the browser must confirm
// over the new network within the confirm window or netd reverts it.
func (s *Server) netApply(w http.ResponseWriter, r *http.Request) error {
	var m modeRequest
	if err := readJSON(r, &m); err != nil {
		return err
	}
	if err := m.validate(); err != nil {
		return err
	}
	s.Log.Warn("network change requested", "mode", m.Mode, "ssid", m.SSID, "remote", clientAddr(r))
	ctx, cancel := longCtx(r)
	defer cancel()
	resp, err := s.Net.Do(ctx, netapi.Request{Op: netapi.OpApply, Mode: m.Mode, SSID: m.SSID, PSK: m.PSK, Provisional: true})
	if err != nil && resp.Result == nil {
		return userErr(err)
	}
	// A failed transaction still reports what happened (rolled back,
	// fallback, ...), which the UI needs to show.
	out := map[string]any{"result": resp.Result}
	if err != nil {
		out["error"] = err.Error()
	}
	return ok(w, out)
}

func (s *Server) netConfirm(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		TxID string `json:"tx_id"`
	}
	if err := readJSON(r, &req); err != nil {
		return err
	}
	resp, err := s.netDo(r, netapi.Request{Op: netapi.OpConfirm, TxID: req.TxID})
	if err != nil {
		return err
	}
	return ok(w, resp.Result)
}

func (s *Server) netForget(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		SSID string `json:"ssid"`
	}
	if err := readJSON(r, &req); err != nil {
		return err
	}
	if err := validate.SSID(req.SSID); err != nil {
		return badRequest(err)
	}
	_, err := s.netDo(r, netapi.Request{Op: netapi.OpForget, SSID: req.SSID})
	return okOr(w, err)
}

// netTrust marks a Wi-Fi network as the owner's own (dashboard reachable
// from it) or not. netd re-applies the firewall immediately.
func (s *Server) netTrust(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		SSID    string `json:"ssid"`
		Trusted bool   `json:"trusted"`
	}
	if err := readJSON(r, &req); err != nil {
		return err
	}
	if err := validate.SSID(req.SSID); err != nil {
		return badRequest(err)
	}
	s.Log.Warn("network trust change requested", "ssid", req.SSID, "trusted", req.Trusted, "remote", clientAddr(r))
	_, err := s.netDo(r, netapi.Request{Op: netapi.OpTrust, SSID: req.SSID, Trusted: req.Trusted})
	return okOr(w, err)
}
