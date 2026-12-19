package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/adover06/mineport/internal/auth"
	"github.com/adover06/mineport/internal/container"
	"github.com/adover06/mineport/internal/minecraft"
	"github.com/adover06/mineport/internal/netapi"
	"github.com/adover06/mineport/internal/netctl"
	"github.com/adover06/mineport/internal/sysinfo"
)

const pw = "correct horse battery"

type fakeLife struct {
	mu      sync.Mutex
	running bool
	calls   []string
}

func (f *fakeLife) set(name string, run bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name)
	f.running = run
	return nil
}
func (f *fakeLife) Start(context.Context) error   { return f.set("start", true) }
func (f *fakeLife) Stop(context.Context) error    { return f.set("stop", false) }
func (f *fakeLife) Restart(context.Context) error { return f.set("restart", true) }
func (f *fakeLife) State(context.Context) (container.State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return container.State{Exists: true, Running: f.running}, nil
}

type fakeConsole struct{}

func (fakeConsole) Exec(_ context.Context, cmd string) (string, error) {
	if cmd == "list" {
		return "There are 1 of a max of 10 players online: Steve", nil
	}
	return "ran " + cmd, nil
}

type fakeNet struct {
	mu   sync.Mutex
	reqs []netapi.Request
}

func (f *fakeNet) Do(_ context.Context, r netapi.Request) (netapi.Response, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, r)
	f.mu.Unlock()
	switch r.Op {
	case netapi.OpStatus:
		return netapi.Response{OK: true, Status: &netapi.StatusInfo{Mode: netctl.ModeClient}}, nil
	case netapi.OpApply:
		return netapi.Response{OK: true, Result: &netctl.Result{TxID: "tx1", To: r.Mode, Outcome: netctl.OutcomePending}}, nil
	case netapi.OpConfirm:
		if r.TxID != "tx1" {
			return netapi.Response{Result: &netctl.Result{}, Error: "no pending"}, errors.New("no pending")
		}
		return netapi.Response{OK: true, Result: &netctl.Result{TxID: "tx1", Outcome: netctl.OutcomeConfirmed}}, nil
	case netapi.OpWifiInfo:
		return netapi.Response{OK: true, Wifi: &netapi.WifiInfo{APSSID: "CraftBox"}}, nil
	}
	return netapi.Response{OK: true}, nil
}

func (f *fakeNet) last() netapi.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reqs[len(f.reqs)-1]
}

type env struct {
	srv  *httptest.Server
	c    *http.Client
	life *fakeLife
	net  *fakeNet
	mc   *minecraft.Manager
	logs *bytes.Buffer
	pass auth.PasswordFile
}

func setup(t *testing.T, withPassword bool) *env {
	t.Helper()
	root := t.TempDir()
	life := &fakeLife{}
	mc := &minecraft.Manager{
		Dir: filepath.Join(root, "mc"), BackupDir: filepath.Join(root, "backups"), Keep: 3, Life: life,
		Console: func(context.Context) (minecraft.Console, error) {
			if !life.running {
				return nil, errors.New("connection refused")
			}
			return fakeConsole{}, nil
		},
		Log: slog.New(slog.DiscardHandler),
	}
	os.MkdirAll(mc.Dir, 0o750)
	os.WriteFile(filepath.Join(mc.Dir, "server.properties"), []byte("motd=hi\nlevel-name=worlds/world\nrcon.password=x\n"), 0o640)
	pass := auth.PasswordFile{Path: filepath.Join(root, "web", "admin.json")}
	if withPassword {
		if err := pass.Set(pw); err != nil {
			t.Fatal(err)
		}
	}
	os.MkdirAll(filepath.Join(root, "client"), 0o755)
	os.WriteFile(filepath.Join(root, "client", "CraftBox-26.4.1.mrpack"), []byte("PK pack"), 0o644)
	os.WriteFile(filepath.Join(root, "secret.mrpack"), []byte("outside"), 0o644)
	logs := &bytes.Buffer{}
	n := &fakeNet{}
	s := &Server{
		Passwords: pass, Sessions: &auth.Sessions{}, Limiter: &auth.Limiter{Free: 3},
		MC: mc, Net: n, Host: &sysinfo.Prober{},
		Static:    fstest.MapFS{"index.html": {Data: []byte("<!doctype html>craftbox")}},
		Info:      Info{Version: "test", Hostname: "craftbox"},
		ClientDir: filepath.Join(root, "client"),
		Log:       slog.New(slog.NewTextHandler(logs, nil)),
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	return &env{srv: srv, c: &http.Client{Jar: jar}, life: life, net: n, mc: mc, logs: logs, pass: pass}
}

func (e *env) req(t *testing.T, method, path string, body any, hdr ...string) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	r, _ := http.NewRequest(method, e.srv.URL+path, rd)
	r.Header.Set("Content-Type", "application/json")
	if method != "GET" {
		r.Header.Set("X-CraftBox", "1")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		if hdr[i+1] == "" {
			r.Header.Del(hdr[i])
		} else {
			r.Header.Set(hdr[i], hdr[i+1])
		}
	}
	resp, err := e.c.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (e *env) login(t *testing.T) {
	t.Helper()
	if code, out := e.req(t, "POST", "/api/login", map[string]string{"password": pw}); code != 200 {
		t.Fatalf("login: %d %v", code, out)
	}
}

func TestStaticAndHeaders(t *testing.T) {
	e := setup(t, true)
	resp, err := http.Get(e.srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), "craftbox") {
		t.Fatal("index not served")
	}
	for _, h := range []string{"Content-Security-Policy", "X-Frame-Options", "X-Content-Type-Options"} {
		if resp.Header.Get(h) == "" {
			t.Errorf("missing %s", h)
		}
	}
}

func TestAuthRequired(t *testing.T) {
	e := setup(t, true)
	for _, p := range []string{"/api/overview", "/api/mc", "/api/worlds", "/api/net", "/api/net/wifi", "/api/mc/logs"} {
		if code, _ := e.req(t, "GET", p, nil); code != 401 {
			t.Errorf("%s: %d", p, code)
		}
	}
	if code, _ := e.req(t, "POST", "/api/mc/start", nil); code != 401 {
		t.Errorf("start: %d", code)
	}
	if len(e.life.calls) != 0 {
		t.Fatal("unauthenticated request reached the server")
	}
	code, out := e.req(t, "GET", "/api/session", nil)
	if code != 200 || out["logged_in"] != false || out["password_set"] != true {
		t.Fatal(code, out)
	}
}

func TestLoginLogoutAndCookie(t *testing.T) {
	e := setup(t, true)
	if code, _ := e.req(t, "POST", "/api/login", map[string]string{"password": "wrong password"}); code != 401 {
		t.Fatal(code)
	}
	r, _ := http.NewRequest("POST", e.srv.URL+"/api/login", strings.NewReader(`{"password":"`+pw+`"}`))
	r.Header.Set("X-CraftBox", "1")
	resp, err := e.c.Do(r)
	if err != nil || resp.StatusCode != 200 {
		t.Fatal(err, resp.StatusCode)
	}
	sc := resp.Header.Get("Set-Cookie")
	for _, want := range []string{"HttpOnly", "SameSite=Strict", "Path=/"} {
		if !strings.Contains(sc, want) {
			t.Errorf("cookie lacks %s: %s", want, sc)
		}
	}
	if code, _ := e.req(t, "GET", "/api/overview", nil); code != 200 {
		t.Fatal("overview after login", code)
	}
	e.req(t, "POST", "/api/logout", nil)
	if code, _ := e.req(t, "GET", "/api/overview", nil); code != 401 {
		t.Fatal("still logged in after logout")
	}
	if strings.Contains(e.logs.String(), pw) {
		t.Fatal("password logged")
	}
}

func TestLoginThrottled(t *testing.T) {
	e := setup(t, true)
	for i := 0; i < 4; i++ {
		e.req(t, "POST", "/api/login", map[string]string{"password": "wrong password"})
	}
	code, _ := e.req(t, "POST", "/api/login", map[string]string{"password": pw})
	if code != 429 {
		t.Fatalf("want 429 even with the right password during lockout, got %d", code)
	}
}

func TestNoPasswordSet(t *testing.T) {
	e := setup(t, false)
	code, out := e.req(t, "POST", "/api/login", map[string]string{"password": "anything at all"})
	if code != 503 || !strings.Contains(out["error"].(string), "craftboxctl web passwd") {
		t.Fatal(code, out)
	}
	_, out = e.req(t, "GET", "/api/session", nil)
	if out["password_set"] != false {
		t.Fatal(out)
	}
}

func TestCSRF(t *testing.T) {
	e := setup(t, true)
	e.login(t)
	if code, _ := e.req(t, "POST", "/api/mc/start", nil, "X-CraftBox", ""); code != 403 {
		t.Fatalf("missing header: %d", code)
	}
	if code, _ := e.req(t, "POST", "/api/mc/start", nil, "Origin", "http://evil.example"); code != 403 {
		t.Fatalf("bad origin: %d", code)
	}
	if code, _ := e.req(t, "POST", "/api/mc/start", nil, "Sec-Fetch-Site", "cross-site"); code != 403 {
		t.Fatalf("cross-site: %d", code)
	}
	if code, _ := e.req(t, "POST", "/api/login", map[string]string{"password": pw}, "X-CraftBox", ""); code != 403 {
		t.Fatalf("login without header: %d", code)
	}
	if len(e.life.calls) != 0 {
		t.Fatal("forged request reached the server", e.life.calls)
	}
	host := strings.TrimPrefix(e.srv.URL, "http://")
	if code, _ := e.req(t, "POST", "/api/mc/start", nil, "Origin", "http://"+host); code != 200 {
		t.Fatalf("same origin refused: %d", code)
	}
}

func TestMinecraftFlow(t *testing.T) {
	e := setup(t, true)
	e.login(t)
	code, out := e.req(t, "POST", "/api/mc/start", nil)
	if code != 200 || out["running"] != true {
		t.Fatal(code, out)
	}
	code, out = e.req(t, "POST", "/api/mc/command", map[string]string{"command": "say secret plan"})
	if code != 200 || out["output"] != "ran say secret plan" {
		t.Fatal(code, out)
	}
	if strings.Contains(e.logs.String(), "secret plan") {
		t.Fatal("command arguments logged")
	}
	if code, _ := e.req(t, "PUT", "/api/mc/settings", map[string]string{"rcon.password": "x"}); code != 400 {
		t.Fatal("rcon.password accepted", code)
	}
	if code, out := e.req(t, "PUT", "/api/mc/settings", map[string]string{"difficulty": "hard"}); code != 200 || out["restart_needed"] != true {
		t.Fatal(code, out)
	}
	_, out = e.req(t, "GET", "/api/mc/settings", nil)
	if out["values"].(map[string]any)["difficulty"] != "hard" {
		t.Fatal(out)
	}
	if code, _ := e.req(t, "POST", "/api/mc/explode", nil); code != 404 {
		t.Fatal("unknown action", code)
	}
}

func TestWorlds(t *testing.T) {
	e := setup(t, true)
	e.login(t)
	if code, out := e.req(t, "POST", "/api/worlds", map[string]string{"name": "flat1", "type": "flat"}); code != 200 {
		t.Fatal(code, out)
	}
	if code, _ := e.req(t, "POST", "/api/worlds", map[string]string{"name": "flat1"}); code != 409 {
		t.Fatal("duplicate", code)
	}
	if code, _ := e.req(t, "POST", "/api/worlds", map[string]string{"name": "../etc"}); code != 400 {
		t.Fatal("bad name", code)
	}
	_, out := e.req(t, "GET", "/api/worlds", nil)
	if len(out["worlds"].([]any)) != 1 {
		t.Fatal(out)
	}
	if code, _ := e.req(t, "DELETE", "/api/worlds/flat1", nil); code != 400 {
		t.Fatal("delete without confirm", code)
	}
	if code, out := e.req(t, "DELETE", "/api/worlds/flat1?confirm=flat1", nil); code != 200 {
		t.Fatal(code, out)
	}
	for _, p := range []string{"/api/worlds/world/backups/..%2f..%2fetc%2fpasswd", "/api/worlds/world/backups/x.tar.gz", "/api/worlds/..%2f/backups"} {
		if code, _ := e.req(t, "GET", p, nil); code == 200 {
			t.Errorf("%s served", p)
		}
	}
}

func TestPlayWorldStartsStoppedServer(t *testing.T) {
	e := setup(t, true)
	e.login(t)
	e.req(t, "POST", "/api/worlds", map[string]string{"name": "other"})
	if e.life.running {
		t.Fatal("precondition: server should be stopped")
	}
	if code, out := e.req(t, "POST", "/api/worlds/other/select", nil); code != 200 || out["running"] != true {
		t.Fatal(code, out)
	}
	if !e.life.running || e.mc.CurrentWorld() != "other" {
		t.Fatal("server not started on the selected world", e.life.calls, e.mc.CurrentWorld())
	}
}

func TestNetworkApplyIsProvisionalAndPSKNotLogged(t *testing.T) {
	e := setup(t, true)
	e.login(t)
	code, out := e.req(t, "POST", "/api/net/apply", map[string]string{"mode": "CLIENT", "ssid": "Airbnb", "psk": "supersecretpsk"})
	if code != 200 {
		t.Fatal(code, out)
	}
	last := e.net.last()
	if !last.Provisional || last.PSK != "supersecretpsk" || last.Op != netapi.OpApply {
		t.Fatalf("%+v", last)
	}
	if strings.Contains(e.logs.String(), "supersecretpsk") {
		t.Fatal("PSK logged")
	}
	if code, _ := e.req(t, "POST", "/api/net/apply", map[string]string{"mode": "CLIENT", "ssid": "", "psk": ""}); code != 400 {
		t.Fatal("empty SSID accepted", code)
	}
	if code, _ := e.req(t, "POST", "/api/net/apply", map[string]string{"mode": "ROOT"}); code != 400 {
		t.Fatal("bad mode accepted", code)
	}
	if code, _ := e.req(t, "POST", "/api/net/confirm", map[string]string{"tx_id": "nope"}); code != 400 {
		t.Fatal("bad confirm accepted", code)
	}
	if code, out := e.req(t, "POST", "/api/net/confirm", map[string]string{"tx_id": "tx1"}); code != 200 || out["outcome"] != "confirmed" {
		t.Fatal(code, out)
	}
	if code, _ := e.req(t, "POST", "/api/net/apply", map[string]any{"mode": "CLIENT", "ssid": "x", "provisional": false}); code != 400 {
		t.Fatal("unknown field accepted", code)
	}
}

func TestTrustForwarded(t *testing.T) {
	e := setup(t, true)
	if code, _ := e.req(t, "POST", "/api/net/trust", map[string]any{"ssid": "Home", "trusted": true}); code != 401 {
		t.Fatal("unauthenticated trust", code)
	}
	e.login(t)
	if code, out := e.req(t, "POST", "/api/net/trust", map[string]any{"ssid": "Home", "trusted": true}); code != 200 {
		t.Fatal(code, out)
	}
	if l := e.net.last(); l.Op != netapi.OpTrust || l.SSID != "Home" || !l.Trusted {
		t.Fatalf("%+v", l)
	}
	if code, _ := e.req(t, "POST", "/api/net/trust", map[string]any{"ssid": "", "trusted": true}); code != 400 {
		t.Fatal("empty SSID", code)
	}
}

func TestChangePasswordLogsOutOthers(t *testing.T) {
	e := setup(t, true)
	e.login(t)
	other := &env{srv: e.srv}
	jar, _ := cookiejar.New(nil)
	other.c = &http.Client{Jar: jar}
	other.login(t)

	if code, _ := e.req(t, "POST", "/api/password", map[string]string{"current": "wrong one!", "new": "another good one"}); code != 403 {
		t.Fatal(code)
	}
	if code, _ := e.req(t, "POST", "/api/password", map[string]string{"current": pw, "new": "short"}); code != 400 {
		t.Fatal(code)
	}
	if code, _ := e.req(t, "POST", "/api/password", map[string]string{"current": pw, "new": "another good one"}); code != 200 {
		t.Fatal(code)
	}
	if code, _ := e.req(t, "GET", "/api/overview", nil); code != 200 {
		t.Fatal("changer logged out", code)
	}
	if code, _ := other.req(t, "GET", "/api/overview", nil); code != 401 {
		t.Fatal("other session survived", code)
	}
	h, _ := e.pass.Load()
	if !auth.Verify(h, "another good one") {
		t.Fatal("not stored")
	}
}

func TestPowerStopsMinecraftFirst(t *testing.T) {
	e := setup(t, true)
	e.login(t)
	e.req(t, "POST", "/api/mc/start", nil)
	if code, out := e.req(t, "POST", "/api/system/reboot", nil); code != 200 {
		t.Fatal(code, out)
	}
	if e.life.running {
		t.Fatal("Minecraft still running")
	}
	if e.net.last().Op != netapi.OpReboot {
		t.Fatal(e.net.last())
	}
	if code, _ := e.req(t, "POST", "/api/system/selfdestruct", nil); code != 404 {
		t.Fatal(code)
	}
}

func TestPublicJoinAndClientFiles(t *testing.T) {
	e := setup(t, true)
	code, out := e.req(t, "GET", "/api/public/join", nil)
	if code != 200 || len(out["files"].([]any)) != 1 {
		t.Fatal(code, out)
	}
	resp, _ := http.Get(e.srv.URL + "/files/CraftBox-26.4.1.mrpack")
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(b) != "PK pack" {
		t.Fatal(resp.StatusCode, string(b))
	}
	for _, p := range []string{"/files/..%2fsecret.mrpack", "/files/secret.txt", "/files/.hidden.zip"} {
		if r, _ := http.Get(e.srv.URL + p); r.StatusCode == 200 {
			t.Errorf("%s served", p)
		}
	}
	// Managing files needs a login.
	if code, _ := e.req(t, "DELETE", "/api/client-files/CraftBox-26.4.1.mrpack", nil); code != 401 {
		t.Fatal("unauthenticated delete", code)
	}
	e.login(t)
	r, _ := http.NewRequest("PUT", e.srv.URL+"/api/client-files/new.zip", strings.NewReader("zipdata"))
	r.Header.Set("X-CraftBox", "1")
	resp, err := e.c.Do(r)
	if err != nil || resp.StatusCode != 200 {
		t.Fatal("upload", err, resp.StatusCode)
	}
	if code, out := e.req(t, "GET", "/api/client-files", nil); code != 200 || len(out["files"].([]any)) != 2 {
		t.Fatal(code, out)
	}
	r, _ = http.NewRequest("PUT", e.srv.URL+"/api/client-files/evil.sh", strings.NewReader("x"))
	r.Header.Set("X-CraftBox", "1")
	if resp, _ := e.c.Do(r); resp.StatusCode != 400 {
		t.Fatal("bad extension accepted", resp.StatusCode)
	}
}

func TestGuideAndRoadtripWorld(t *testing.T) {
	e := setup(t, true)
	if code, _ := e.req(t, "GET", "/api/guide", nil); code != 401 {
		t.Fatal(code)
	}
	e.login(t)
	if code, out := e.req(t, "POST", "/api/worlds", map[string]string{"name": "trip", "preset": "roadtrip"}); code != 200 {
		t.Fatal(code, out)
	}
	if code, _ := e.req(t, "POST", "/api/worlds", map[string]string{"name": "bad", "preset": "godmode"}); code != 400 {
		t.Fatal("unknown preset accepted", code)
	}
	e.req(t, "POST", "/api/worlds/trip/select", nil)
	code, out := e.req(t, "GET", "/api/guide", nil)
	g := out["guide"].(map[string]any)
	if code != 200 || g["preset"] != "roadtrip" || len(g["steps"].([]any)) < 6 {
		t.Fatal(code, out)
	}
	if code, _ := e.req(t, "POST", "/api/guide/steps/pearls", map[string]bool{"done": true}); code != 200 {
		t.Fatal(code)
	}
	if code, _ := e.req(t, "POST", "/api/guide/steps/nope", map[string]bool{"done": true}); code != 400 {
		t.Fatal(code)
	}
	if code, out := e.req(t, "POST", "/api/worlds/trip/backup", map[string]string{"label": "Before the Nether"}); code != 200 || out["label"] != "before the nether" {
		t.Fatal(code, out)
	}
}
