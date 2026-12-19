package minecraft

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adover06/mineport/internal/container"
)

// ---- fakes

type fakeLife struct {
	mu      sync.Mutex
	running bool
	calls   []string
	failOn  map[string]error
}

func (f *fakeLife) do(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name)
	if err := f.failOn[name]; err != nil {
		return err
	}
	switch name {
	case "start":
		f.running = true
	case "stop":
		f.running = false
	}
	return nil
}
func (f *fakeLife) Start(context.Context) error { return f.do("start") }
func (f *fakeLife) Stop(context.Context) error  { return f.do("stop") }
func (f *fakeLife) Restart(context.Context) error {
	if err := f.do("stop"); err != nil {
		return err
	}
	return f.do("start")
}
func (f *fakeLife) State(context.Context) (container.State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return container.State{Exists: true, Running: f.running}, nil
}

type fakeConsole struct {
	mu    sync.Mutex
	cmds  []string
	fail  map[string]error
	reply map[string]string
}

func (c *fakeConsole) Exec(_ context.Context, cmd string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cmds = append(c.cmds, cmd)
	if err := c.fail[cmd]; err != nil {
		return "", err
	}
	return c.reply[cmd], nil
}

func setup(t *testing.T) (*Manager, *fakeLife, *fakeConsole) {
	t.Helper()
	root := t.TempDir()
	life := &fakeLife{failOn: map[string]error{}}
	con := &fakeConsole{fail: map[string]error{}, reply: map[string]string{
		"list": "There are 2 of a max of 20 players online: Steve, Alex",
	}}
	m := &Manager{
		Dir: filepath.Join(root, "minecraft"), BackupDir: filepath.Join(root, "backups"), Keep: 3,
		Life: life,
		Console: func(context.Context) (Console, error) {
			if !life.running {
				return nil, errors.New("connection refused")
			}
			return con, nil
		},
		Log: slog.New(slog.DiscardHandler),
	}
	os.MkdirAll(m.Dir, 0o750)
	os.WriteFile(m.propsPath(), []byte("#Minecraft server properties\nmotd=A Minecraft Server\nlevel-name=world\nenable-rcon=true\nrcon.password=secret\n"), 0o640)
	return m, life, con
}

func makeWorld(t *testing.T, m *Manager, name, content string) {
	t.Helper()
	d := m.worldDir(name)
	os.MkdirAll(filepath.Join(d, "region"), 0o750)
	os.WriteFile(filepath.Join(d, "level.dat"), []byte(content), 0o640)
	os.WriteFile(filepath.Join(d, "region", "r.0.0.mca"), []byte(strings.Repeat("x", 1000)), 0o640)
}

// ---- properties

func TestPropertiesRoundTrip(t *testing.T) {
	in := "#comment\nmotd=Hello\\u00e9 \\\\ world\nlevel-name=world\n\nmax-players=20\n"
	p := ParseProperties([]byte(in))
	if p.Get("motd") != `Helloé \ world` {
		t.Fatalf("%q", p.Get("motd"))
	}
	p.Set("motd", "Road trip ⛏ server")
	p.Set("difficulty", "hard")
	out := string(p.Bytes())
	if !strings.HasPrefix(out, "#comment\n") || !strings.Contains(out, "max-players=20") || !strings.HasSuffix(out, "difficulty=hard\n") {
		t.Fatal(out)
	}
	if ParseProperties(p.Bytes()).Get("motd") != "Road trip ⛏ server" {
		t.Fatal("unicode round trip failed:", out)
	}
	p.Set("motd", "a\nb")
	if strings.Count(string(p.Bytes()), "\n") != strings.Count(out, "\n") {
		t.Fatal("newline in value must not create a new line")
	}
}

func TestValidateSetting(t *testing.T) {
	ok := [][2]string{{"gamemode", "creative"}, {"difficulty", "peaceful"}, {"white-list", "true"}, {"max-players", "8"}, {"motd", "Hi ⛏"}}
	bad := [][2]string{{"gamemode", "god"}, {"white-list", "yes"}, {"max-players", "0"}, {"max-players", "x"},
		{"rcon.password", "x"}, {"enable-rcon", "false"}, {"level-name", "../../etc"}, {"motd", strings.Repeat("a", 121)}, {"motd", "a\x07"}}
	for _, kv := range ok {
		if err := ValidateSetting(kv[0], kv[1]); err != nil {
			t.Errorf("%v: %v", kv, err)
		}
	}
	for _, kv := range bad {
		if ValidateSetting(kv[0], kv[1]) == nil {
			t.Errorf("%v accepted", kv)
		}
	}
}

func TestUpdateSettings(t *testing.T) {
	m, _, _ := setup(t)
	if err := m.UpdateSettings(map[string]string{"difficulty": "hard", "motd": "CraftBox"}); err != nil {
		t.Fatal(err)
	}
	s, _ := m.Settings()
	if s["difficulty"] != "hard" || s["motd"] != "CraftBox" {
		t.Fatal(s)
	}
	if err := m.UpdateSettings(map[string]string{"difficulty": "easy", "rcon.password": "x"}); err == nil {
		t.Fatal("must reject the whole update")
	}
	if s, _ := m.Settings(); s["difficulty"] != "hard" {
		t.Fatal("partial update applied")
	}
}

// ---- status / lifecycle / console

func TestStatusPlayers(t *testing.T) {
	m, life, _ := setup(t)
	if s := m.Status(context.Background()); s.Running || s.Ready {
		t.Fatalf("%+v", s)
	}
	life.running = true
	s := m.Status(context.Background())
	if !s.Ready || s.MaxPlayers != 20 || !slices.Equal(s.Players, []string{"Steve", "Alex"}) {
		t.Fatalf("%+v", s)
	}
	if _, _, names, ok := parseList("There are 0 of a max of 10 players online: "); !ok || len(names) != 0 {
		t.Fatal("empty list")
	}
}

func TestStartCreatesDefaultWorldUnderWorlds(t *testing.T) {
	m, life, _ := setup(t)
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.CurrentWorld() != "world" || !life.running {
		t.Fatal(m.CurrentWorld())
	}
	p, _ := LoadProperties(m.propsPath())
	if p.Get("level-name") != "worlds/world" {
		t.Fatal(p.Get("level-name"))
	}
}

func TestStartFailureReported(t *testing.T) {
	m, life, _ := setup(t)
	life.failOn["start"] = errors.New("docker: image not found")
	if err := m.Start(context.Background()); err == nil || !strings.Contains(err.Error(), "image") {
		t.Fatalf("got %v", err)
	}
}

func TestStopFlushesFirst(t *testing.T) {
	m, life, con := setup(t)
	life.running = true
	if err := m.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(con.cmds, "save-all flush") || life.running {
		t.Fatal(con.cmds)
	}
	life.running = true
	life.failOn["stop"] = errors.New("timeout")
	if err := m.Stop(context.Background()); err == nil {
		t.Fatal("stop failure must surface")
	}
}

func TestCommandValidation(t *testing.T) {
	m, life, con := setup(t)
	if _, err := m.Command(context.Background(), "list"); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("got %v", err)
	}
	life.running = true
	for _, bad := range []string{"", "  ", "say hi\nop evil", strings.Repeat("a", 1001)} {
		if _, err := m.Command(context.Background(), bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	out, err := m.Command(context.Background(), "/list")
	if err != nil || !strings.Contains(out, "Steve") || con.cmds[len(con.cmds)-1] != "list" {
		t.Fatal(out, err, con.cmds)
	}
	if _, err := m.Whitelist(context.Background(), true, "bad name;op"); err == nil {
		t.Fatal("bad player accepted")
	}
	m.Whitelist(context.Background(), true, "Steve_01")
	if con.cmds[len(con.cmds)-1] != "whitelist add Steve_01" {
		t.Fatal(con.cmds)
	}
}

func TestLogsTail(t *testing.T) {
	m, _, _ := setup(t)
	os.MkdirAll(filepath.Join(m.Dir, "logs"), 0o750)
	var b strings.Builder
	for i := 0; i < 50; i++ {
		b.WriteString("line\n")
	}
	b.WriteString("[Server thread/INFO]: Starting minecraft server version 1.21.11\nlast\n")
	os.WriteFile(filepath.Join(m.Dir, "logs", "latest.log"), []byte(b.String()), 0o640)
	l, _ := m.Logs(3)
	if len(l) != 3 || l[2] != "last" {
		t.Fatal(l)
	}
	if m.detectVersion() != "1.21.11" {
		t.Fatal(m.detectVersion())
	}
}

// ---- worlds

func TestCreateAndSelectWorld(t *testing.T) {
	m, life, _ := setup(t)
	ctx := context.Background()
	for _, bad := range []string{"", "Bad", "../x", "a/b", strings.Repeat("a", 33), ".hidden"} {
		if m.CreateWorld(bad, "", "") == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if err := m.CreateWorld("flatland", "12345", "flat"); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(m.CreateWorld("flatland", "", ""), ErrWorldExists) {
		t.Fatal("duplicate allowed")
	}
	if m.CreateWorld("x", "", "skyblock") == nil {
		t.Fatal("bad type accepted")
	}
	life.running = true
	if err := m.SelectWorld(ctx, "flatland"); err != nil {
		t.Fatal(err)
	}
	p, _ := LoadProperties(m.propsPath())
	if p.Get("level-name") != "worlds/flatland" || p.Get("level-seed") != "12345" || p.Get("level-type") != "minecraft:flat" {
		t.Fatal(string(p.Bytes()))
	}
	if !slices.Equal(life.calls, []string{"stop", "start"}) || !life.running {
		t.Fatal("running server must be restarted on world switch", life.calls)
	}
	if !errors.Is(m.SelectWorld(ctx, "nope"), ErrNoSuchWorld) {
		t.Fatal("missing world selected")
	}
	ws, _ := m.Worlds()
	if len(ws) != 1 || !ws[0].Current || ws[0].Generated || ws[0].Type != "flat" {
		t.Fatalf("%+v", ws)
	}
}

func TestDeleteWorld(t *testing.T) {
	m, _, _ := setup(t)
	ctx := context.Background()
	makeWorld(t, m, "old", "data")
	makeWorld(t, m, "cur", "data")
	m.SelectWorld(ctx, "cur")
	if !errors.Is(m.DeleteWorld(ctx, "cur"), ErrCurrentWorld) {
		t.Fatal("deleted the current world")
	}
	if err := m.DeleteWorld(ctx, "old"); err != nil {
		t.Fatal(err)
	}
	if bs, _ := m.Backups("old"); len(bs) != 1 {
		t.Fatal("no final backup before delete")
	}
}

// ---- backups

func TestLiveBackupSuspendsAndResumesAutosave(t *testing.T) {
	m, life, con := setup(t)
	ctx := context.Background()
	makeWorld(t, m, "world", "v1")
	m.SelectWorld(ctx, "world")
	life.running = true
	b, err := m.Backup(ctx, "world")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"save-off", "save-all flush", "save-on"}
	if !slices.Equal(con.cmds, want) {
		t.Fatalf("console = %v, want %v", con.cmds, want)
	}
	if b.SizeBytes == 0 || !strings.HasPrefix(b.File, "world-") {
		t.Fatalf("%+v", b)
	}
	entries, _ := os.ReadDir(filepath.Join(m.BackupDir, "world"))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".partial") {
			t.Fatal("partial file left behind")
		}
	}
}

func TestBackupFailureStillResumesAutosave(t *testing.T) {
	m, life, con := setup(t)
	ctx := context.Background()
	makeWorld(t, m, "world", "v1")
	m.SelectWorld(ctx, "world")
	life.running = true
	con.fail["save-all flush"] = errors.New("timeout")
	if _, err := m.Backup(ctx, "world"); err == nil {
		t.Fatal("want error")
	}
	if con.cmds[len(con.cmds)-1] != "save-on" {
		t.Fatalf("autosave left off: %v", con.cmds)
	}
}

func TestLiveBackupRefusedWithoutConsole(t *testing.T) {
	m, life, _ := setup(t)
	ctx := context.Background()
	makeWorld(t, m, "world", "v1")
	m.SelectWorld(ctx, "world")
	life.running = true
	m.Console = func(context.Context) (Console, error) { return nil, errors.New("refused") }
	if _, err := m.Backup(ctx, "world"); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("got %v", err)
	}
}

func TestOfflineBackupDoesNotUseConsole(t *testing.T) {
	m, _, con := setup(t)
	makeWorld(t, m, "world", "v1")
	if _, err := m.Backup(context.Background(), "world"); err != nil {
		t.Fatal(err)
	}
	if len(con.cmds) != 0 {
		t.Fatal(con.cmds)
	}
}

func TestBackupRetention(t *testing.T) {
	m, _, _ := setup(t)
	makeWorld(t, m, "world", "v1")
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		m.Now = func() time.Time { return base.Add(time.Duration(i) * time.Hour) }
		if _, err := m.Backup(context.Background(), "world"); err != nil {
			t.Fatal(err)
		}
	}
	bs, _ := m.Backups("world")
	if len(bs) != 3 || !strings.Contains(bs[0].File, "040000") {
		t.Fatalf("%+v", bs)
	}
}

func TestRestoreStopsServerAndKeepsSafetyCopy(t *testing.T) {
	m, life, _ := setup(t)
	ctx := context.Background()
	makeWorld(t, m, "world", "v1")
	m.SelectWorld(ctx, "world")
	m.Now = func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }
	b1, _ := m.Backup(ctx, "world")
	os.WriteFile(filepath.Join(m.worldDir("world"), "level.dat"), []byte("v2"), 0o640)
	life.running = true
	life.calls = nil
	m.Now = func() time.Time { return time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC) }
	if err := m.Restore(ctx, "world", b1.File); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(m.worldDir("world"), "level.dat"))
	if string(got) != "v1" {
		t.Fatalf("restored %q", got)
	}
	if !slices.Equal(life.calls, []string{"stop", "start"}) {
		t.Fatal(life.calls)
	}
	bs, _ := m.Backups("world")
	if len(bs) != 2 {
		t.Fatal("expected a safety backup of v2", bs)
	}
}

func TestRestoreRejectsBadNames(t *testing.T) {
	m, _, _ := setup(t)
	for _, f := range []string{"../../etc/passwd", "world-x.tar.gz", "other-20260101-000000.tar.gz"} {
		if m.Restore(context.Background(), "world", f) == nil {
			t.Errorf("%q accepted", f)
		}
	}
}

// ---- import / export

func tgz(t *testing.T, files map[string]string, extra func(*tar.Writer)) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for n, c := range files {
		tw.WriteHeader(&tar.Header{Name: n, Mode: 0o644, Size: int64(len(c)), Typeflag: tar.TypeReg})
		tw.Write([]byte(c))
	}
	if extra != nil {
		extra(tw)
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func zipOf(t *testing.T, files map[string]string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for n, c := range files {
		w, _ := zw.Create(n)
		w.Write([]byte(c))
	}
	zw.Close()
	return buf.Bytes()
}

func TestImportZipWithNestedFolder(t *testing.T) {
	m, _, _ := setup(t)
	data := zipOf(t, map[string]string{"My World/level.dat": "L", "My World/region/r.0.0.mca": "R"})
	if err := m.Import(context.Background(), "imported", bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(m.worldDir("imported"), "region", "r.0.0.mca")); string(b) != "R" {
		t.Fatal("not extracted")
	}
	if !errors.Is(m.Import(context.Background(), "imported", bytes.NewReader(data)), ErrWorldExists) {
		t.Fatal("overwrote existing world")
	}
}

func TestImportTarGzAtRoot(t *testing.T) {
	m, _, _ := setup(t)
	data := tgz(t, map[string]string{"level.dat": "L", "region/r": "R"}, nil)
	if err := m.Import(context.Background(), "t", bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
}

func TestImportRejectsHostileArchives(t *testing.T) {
	cases := map[string][]byte{
		"traversal": tgz(t, map[string]string{"w/level.dat": "L", "../../evil": "x"}, nil),
		"absolute":  tgz(t, map[string]string{"/etc/cron.d/evil": "x", "level.dat": "L"}, nil),
		"symlink": tgz(t, map[string]string{"level.dat": "L"}, func(tw *tar.Writer) {
			tw.WriteHeader(&tar.Header{Name: "link", Linkname: "/etc/passwd", Typeflag: tar.TypeSymlink})
		}),
		"zip-traversal": zipOf(t, map[string]string{"level.dat": "L", "..\\..\\evil": "x"}),
		"no-level":      zipOf(t, map[string]string{"readme.txt": "hi"}),
		"two-worlds":    zipOf(t, map[string]string{"a/level.dat": "L", "b/level.dat": "L"}),
		"not-archive":   []byte("hello world, not an archive"),
	}
	for name, data := range cases {
		m, _, _ := setup(t)
		if err := m.Import(context.Background(), "w", bytes.NewReader(data)); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if _, err := os.Stat(m.worldDir("w")); err == nil {
			t.Errorf("%s: world dir created", name)
		}
		ents, _ := os.ReadDir(m.worldsDir())
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), ".") {
				t.Errorf("%s: left %s behind", name, e.Name())
			}
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(m.Dir), "evil")); err == nil {
			t.Errorf("%s: escaped!", name)
		}
	}
}

func TestExportRoundTrip(t *testing.T) {
	m, _, _ := setup(t)
	makeWorld(t, m, "world", "v1")
	var buf bytes.Buffer
	name, err := m.Export(context.Background(), "world", &buf)
	if err != nil || !strings.HasSuffix(name, ".tar.gz") {
		t.Fatal(name, err)
	}
	if err := m.Import(context.Background(), "copy", &buf); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(m.worldDir("copy"), "level.dat")); string(b) != "v1" {
		t.Fatal(string(b))
	}
}

func TestLANMessage(t *testing.T) {
	if got := string(LANMessage("Road [trip]\nserver", 25565)); got != "[MOTD]Road (trip) server[/MOTD][AD]25565[/AD]" {
		t.Fatal(got)
	}
	if got := string(LANMessage("", 25566)); got != "[MOTD]CraftBox[/MOTD][AD]25566[/AD]" {
		t.Fatal(got)
	}
}

func TestParseHelp(t *testing.T) {
	cs := parseHelp("/advancement (grant|revoke)/xp -> experience/gamerule (raids|minecraft:raids|keep_inventory)/time (set|add|query)")
	if len(cs) != 4 || cs[0].Name != "advancement" || cs[1].Name != "gamerule" || cs[3].Usage[0] != "xp -> experience" {
		t.Fatalf("%+v", cs)
	}
	if cs[1].Usage[0] != "gamerule (raids|minecraft:raids|keep_inventory)" {
		t.Fatal(cs[1].Usage)
	}
}
