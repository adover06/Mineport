// Package web is craftboxd's HTTP layer: the embedded dashboard and a JSON
// API behind a single admin login.
//
// Security model (see docs/architecture.md, "Web dashboard"):
//   - Every /api route except login and session needs a valid session cookie
//     (HttpOnly, SameSite=Strict, 256-bit random token).
//   - State-changing requests must also carry X-CraftBox: 1 and, if the
//     browser sends Origin, it must match Host. Cross-site pages can neither
//     set that header without a CORS preflight (which we never grant) nor
//     send the cookie.
//   - Failed logins are throttled per client address.
//   - craftboxd is unprivileged; network and container changes are requests
//     to craftbox-netd, which validates them again.
package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/adover06/mineport/internal/auth"
	"github.com/adover06/mineport/internal/minecraft"
	"github.com/adover06/mineport/internal/netapi"
	"github.com/adover06/mineport/internal/sysinfo"
)

const (
	cookieName  = "craftbox_session"
	csrfHeader  = "X-CraftBox"
	maxJSONBody = 64 << 10
	// MaxUpload bounds world imports; the importer has its own limits too.
	MaxUpload = 8 << 30
)

// NetClient is the netd socket client (netapi.Client in production).
type NetClient interface {
	Do(ctx context.Context, req netapi.Request) (netapi.Response, error)
}

// Passwords stores the admin password hash (auth.PasswordFile).
type Passwords interface {
	Load() (string, error)
	Set(pw string) error
}

// Info is static information shown in the UI.
type Info struct {
	Version  string `json:"version"`
	Hostname string `json:"hostname"`
	MCPort   int    `json:"mc_port"`
	// ConfirmSeconds is how long the admin has to confirm a network change.
	ConfirmSeconds int `json:"confirm_seconds"`
}

type Server struct {
	Passwords Passwords
	Sessions  *auth.Sessions
	Limiter   *auth.Limiter
	MC        *minecraft.Manager
	Net       NetClient
	Host      *sysinfo.Prober
	Static    fs.FS
	Info      Info
	// ClientDir holds files players download from the public join page
	// (the Prism Launcher pack). Empty disables it.
	ClientDir string
	Log       *slog.Logger
}

// Handler returns the complete HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	api := func(pattern string, h func(http.ResponseWriter, *http.Request) error) {
		mux.Handle(pattern, s.authed(h))
	}

	mux.Handle("POST /api/login", s.guard(s.login))
	mux.Handle("GET /api/session", s.guard(s.session))
	api("POST /api/logout", s.logout)
	api("POST /api/password", s.changePassword)

	api("GET /api/overview", s.overview)
	api("GET /api/system", s.system)
	api("POST /api/system/{action}", s.power)

	api("GET /api/mc", s.mcStatus)
	api("POST /api/mc/{action}", s.mcAction)
	api("GET /api/mc/logs", s.mcLogs)
	api("POST /api/mc/command", s.mcCommand)
	api("GET /api/mc/commands", s.mcCommands)
	api("GET /api/mc/settings", s.mcSettings)
	api("PUT /api/mc/settings", s.mcUpdateSettings)
	api("POST /api/mc/whitelist", s.mcWhitelist)

	api("GET /api/worlds", s.worlds)
	api("POST /api/worlds", s.createWorld)
	api("POST /api/worlds/{name}/select", s.selectWorld)
	api("DELETE /api/worlds/{name}", s.deleteWorld)
	api("POST /api/worlds/{name}/backup", s.backupWorld)
	api("GET /api/worlds/{name}/backups", s.listBackups)
	api("POST /api/worlds/{name}/restore", s.restoreWorld)
	api("GET /api/worlds/{name}/export", s.exportWorld)
	api("POST /api/worlds/{name}/import", s.importWorld)
	api("GET /api/worlds/{name}/backups/{file}", s.downloadBackup)

	api("GET /api/net", s.netStatus)
	api("GET /api/net/scan", s.netScan)
	api("GET /api/net/wifi", s.netWifiInfo)
	api("POST /api/net/plan", s.netPlan)
	api("POST /api/net/apply", s.netApply)
	api("POST /api/net/confirm", s.netConfirm)
	api("POST /api/net/forget", s.netForget)
	api("POST /api/net/trust", s.netTrust)

	api("GET /api/guide", s.guide)
	api("POST /api/guide/steps/{id}", s.guideStep)
	api("POST /api/guide/locate", s.guideLocate)

	api("GET /api/client-files", s.clientFiles)
	api("PUT /api/client-files/{file}", s.uploadClientFile)
	api("DELETE /api/client-files/{file}", s.deleteClientFile)

	// Public, no login: the page players use to get set up.
	mux.Handle("GET /api/public/join", s.guard(s.publicJoin))
	mux.Handle("GET /files/{file}", s.guard(s.downloadClientFile))

	mux.Handle("/api/", s.guard(func(w http.ResponseWriter, r *http.Request) error {
		return httpErr(http.StatusNotFound, "no such endpoint")
	}))
	if s.Static != nil {
		mux.Handle("/", staticHandler(s.Static))
	}
	return securityHeaders(mux)
}

// --- errors and helpers ---

type apiError struct {
	code int
	msg  string
}

func (e *apiError) Error() string { return e.msg }

func httpErr(code int, msg string) error { return &apiError{code, msg} }

func badRequest(err error) error { return httpErr(http.StatusBadRequest, err.Error()) }

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func ok(w http.ResponseWriter, v any) error {
	if v == nil {
		v = map[string]bool{"ok": true}
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, maxJSONBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return httpErr(http.StatusBadRequest, "invalid JSON body")
	}
	return nil
}

func statusFor(err error) int {
	var ae *apiError
	switch {
	case errors.As(err, &ae):
		return ae.code
	case errors.Is(err, minecraft.ErrNoSuchWorld):
		return http.StatusNotFound
	case errors.Is(err, minecraft.ErrWorldExists), errors.Is(err, minecraft.ErrCurrentWorld):
		return http.StatusConflict
	case errors.Is(err, minecraft.ErrNotRunning):
		return http.StatusConflict
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout
	}
	// Validation failures from the Minecraft manager and netd are reported
	// as 400 by the specific handlers; anything else is a server error.
	return http.StatusInternalServerError
}

// guard wraps a handler with logging, CSRF checks and error rendering.
func (s *Server) guard(h func(http.ResponseWriter, *http.Request) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if err := checkCSRF(r); err != nil {
				s.Log.Warn("rejected cross-site request", "path", r.URL.Path, "remote", clientAddr(r), "why", err.Error())
				writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
				return
			}
		}
		start := time.Now()
		err := h(w, r)
		if err != nil {
			code := statusFor(err)
			lvl := slog.LevelWarn
			if code >= 500 {
				lvl = slog.LevelError
			}
			s.Log.Log(r.Context(), lvl, "api error", "method", r.Method, "path", r.URL.Path, "code", code, "err", err.Error())
			writeJSON(w, code, map[string]string{"error": err.Error()})
			return
		}
		if r.Method != http.MethodGet {
			s.Log.Info("api", "method", r.Method, "path", r.URL.Path, "remote", clientAddr(r), "ms", time.Since(start).Milliseconds())
		}
	})
}

func (s *Server) authed(h func(http.ResponseWriter, *http.Request) error) http.Handler {
	return s.guard(func(w http.ResponseWriter, r *http.Request) error {
		if !s.Sessions.Valid(sessionToken(r)) {
			return httpErr(http.StatusUnauthorized, "not logged in")
		}
		return h(w, r)
	})
}

func checkCSRF(r *http.Request) error {
	if r.Header.Get(csrfHeader) != "1" {
		return errors.New("missing " + csrfHeader + " header")
	}
	if o := r.Header.Get("Origin"); o != "" {
		u, err := url.Parse(o)
		if err != nil || u.Host != r.Host {
			return errors.New("origin does not match host")
		}
	}
	if sf := r.Header.Get("Sec-Fetch-Site"); sf != "" && sf != "same-origin" && sf != "none" {
		return errors.New("cross-site request")
	}
	return nil
}

func sessionToken(r *http.Request) string {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return ""
	}
	return c.Value
}

func clientAddr(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		next.ServeHTTP(w, r)
	})
}

func staticHandler(root fs.FS) http.Handler {
	files := http.FileServerFS(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
}

// --- auth ---

func (s *Server) setCookie(w http.ResponseWriter, r *http.Request, tok string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: tok, Path: "/", MaxAge: maxAge,
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil,
	})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) error {
	addr := clientAddr(r)
	if wait := s.Limiter.Allow(addr); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		return httpErr(http.StatusTooManyRequests, "too many failed attempts; try again in "+wait.Round(time.Second).String())
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := readJSON(r, &req); err != nil {
		return err
	}
	hash, err := s.Passwords.Load()
	if errors.Is(err, auth.ErrNoPassword) {
		return httpErr(http.StatusServiceUnavailable, err.Error())
	}
	if err != nil {
		return err
	}
	if !auth.Verify(hash, req.Password) {
		s.Limiter.Fail(addr)
		s.Log.Warn("login failed", "remote", addr)
		return httpErr(http.StatusUnauthorized, "wrong password")
	}
	s.Limiter.Success(addr)
	s.setCookie(w, r, s.Sessions.New(), int((7 * 24 * time.Hour).Seconds()))
	s.Log.Info("login", "remote", addr)
	return ok(w, nil)
}

func (s *Server) session(w http.ResponseWriter, r *http.Request) error {
	_, err := s.Passwords.Load()
	return ok(w, map[string]any{
		"logged_in":    s.Sessions.Valid(sessionToken(r)),
		"password_set": err == nil,
		"info":         s.Info,
	})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) error {
	s.Sessions.Delete(sessionToken(r))
	s.setCookie(w, r, "", -1)
	return ok(w, nil)
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := readJSON(r, &req); err != nil {
		return err
	}
	addr := clientAddr(r)
	if wait := s.Limiter.Allow(addr); wait > 0 {
		return httpErr(http.StatusTooManyRequests, "too many failed attempts; try again later")
	}
	hash, err := s.Passwords.Load()
	if err != nil {
		return err
	}
	if !auth.Verify(hash, req.Current) {
		s.Limiter.Fail(addr)
		return httpErr(http.StatusForbidden, "current password is wrong")
	}
	if err := auth.ValidatePassword(req.New); err != nil {
		return badRequest(err)
	}
	if err := s.Passwords.Set(req.New); err != nil {
		return err
	}
	s.Sessions.DeleteAll()
	s.setCookie(w, r, s.Sessions.New(), int((7 * 24 * time.Hour).Seconds()))
	s.Log.Warn("admin password changed", "remote", addr)
	return ok(w, nil)
}

// --- overview / system ---

func (s *Server) overview(w http.ResponseWriter, r *http.Request) error {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	out := map[string]any{"info": s.Info, "host": s.Host.Probe(), "mc": s.MC.Status(ctx)}
	if resp, err := s.Net.Do(ctx, netapi.Request{Op: netapi.OpStatus}); err == nil {
		out["net"] = resp.Status
	} else {
		out["net_error"] = err.Error()
	}
	return ok(w, out)
}

func (s *Server) system(w http.ResponseWriter, r *http.Request) error {
	return ok(w, map[string]any{"info": s.Info, "host": s.Host.Probe()})
}

func (s *Server) power(w http.ResponseWriter, r *http.Request) error {
	var op netapi.Op
	switch r.PathValue("action") {
	case "reboot":
		op = netapi.OpReboot
	case "poweroff":
		op = netapi.OpPoweroff
	default:
		return httpErr(http.StatusNotFound, "unknown action")
	}
	// Stop Minecraft cleanly first so the world is saved; the container
	// would also get a SIGTERM from Docker, but this is the gentle path.
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	if st := s.MC.Status(ctx); st.Running {
		if err := s.MC.Stop(ctx); err != nil {
			return errors.New("could not stop Minecraft cleanly: " + err.Error())
		}
	}
	if _, err := s.Net.Do(ctx, netapi.Request{Op: op}); err != nil {
		return err
	}
	return ok(w, nil)
}

// --- helpers for path values ---

func worldName(r *http.Request) (string, error) {
	n := r.PathValue("name")
	if err := minecraft.ValidateWorldName(n); err != nil {
		return "", badRequest(err)
	}
	return n, nil
}

// longCtx is for operations that may take minutes (backups, restores,
// restarts). It is detached from the request so a closed browser tab
// cannot abort a restore half-way.
func longCtx(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Minute)
}

func trimLower(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
