// Package minecraft manages the CraftBox Minecraft server: lifecycle (via
// the privileged helper), console (RCON), worlds, backups and settings.
// It runs unprivileged, as the user that owns the data directory.
//
// Data layout (portable: copy the directory to any machine running the
// itzg/minecraft-server image, or any vanilla server):
//
//	<Dir>/server.properties
//	<Dir>/worlds/<name>/          one directory per world
//	<Dir>/logs/latest.log
//	<BackupDir>/<name>/<name>-YYYYMMDD-HHMMSS.tar.gz
package minecraft

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/adover06/mineport/internal/container"
)

// Lifecycle starts and stops the container (implemented by the helper).
type Lifecycle interface {
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
	Restart(ctx context.Context) error
	State(ctx context.Context) (container.State, error)
}

// Console executes server commands (RCON).
type Console interface {
	Exec(ctx context.Context, cmd string) (string, error)
}

type Manager struct {
	Dir       string
	BackupDir string
	Keep      int
	Life      Lifecycle
	// Console opens an RCON session using the password in server.properties.
	Console func(ctx context.Context) (Console, error)
	Log     *slog.Logger
	Now     func() time.Time

	// KeepAuto is how many automatic checkpoints to keep per world
	// (default 12). Named checkpoints are never pruned automatically.
	KeepAuto int

	// ops serializes operations that touch world files or server state.
	ops sync.Mutex
	// metaMu serializes craftbox-world.json updates.
	metaMu sync.Mutex
}

var (
	ErrNotRunning   = errors.New("the Minecraft server is not running")
	ErrWorldExists  = errors.New("a world with that name already exists")
	ErrNoSuchWorld  = errors.New("no such world")
	ErrCurrentWorld = errors.New("that world is currently selected")
	worldNameRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	// <world>-<YYYYmmdd-HHMMSS>[--<tag>].tar.gz; tag is "auto" or a
	// checkpoint label slug.
	backupNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}-\d{8}-\d{6}(--[a-z0-9][a-z0-9-]{0,39})?\.tar\.gz$`)
)

func ValidateWorldName(n string) error {
	if !worldNameRe.MatchString(n) {
		return errors.New("world names use 1–32 lowercase letters, digits, '-' or '_'")
	}
	return nil
}

func (m *Manager) log() *slog.Logger {
	if m.Log == nil {
		return slog.Default()
	}
	return m.Log
}

func (m *Manager) now() time.Time {
	if m.Now == nil {
		return time.Now()
	}
	return m.Now()
}

func (m *Manager) propsPath() string { return filepath.Join(m.Dir, "server.properties") }
func (m *Manager) worldsDir() string { return filepath.Join(m.Dir, "worlds") }
func (m *Manager) worldDir(n string) string {
	return filepath.Join(m.worldsDir(), n)
}

// ---------------------------------------------------------------- status

type Status struct {
	Container  container.State `json:"container"`
	Running    bool            `json:"running"`
	Ready      bool            `json:"ready"` // RCON answers
	Players    []string        `json:"players"`
	MaxPlayers int             `json:"max_players"`
	World      string          `json:"world"`
	Version    string          `json:"version,omitempty"`
	Error      string          `json:"error,omitempty"`
}

var listRe = regexp.MustCompile(`There are (\d+) of a max(?: of)? (\d+) players online:?\s*(.*)`)

func parseList(s string) (n, max int, names []string, ok bool) {
	m := listRe.FindStringSubmatch(s)
	if m == nil {
		return 0, 0, nil, false
	}
	n, _ = strconv.Atoi(m[1])
	max, _ = strconv.Atoi(m[2])
	for _, p := range strings.Split(m[3], ",") {
		if p = strings.TrimSpace(p); p != "" {
			names = append(names, p)
		}
	}
	return n, max, names, true
}

func (m *Manager) Status(ctx context.Context) Status {
	st := Status{World: m.CurrentWorld(), Players: []string{}}
	cs, err := m.Life.State(ctx)
	if err != nil {
		st.Error = "container status: " + err.Error()
		return st
	}
	st.Container, st.Running = cs, cs.Running
	st.Version = m.detectVersion()
	if !cs.Running {
		return st
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	c, err := m.Console(cctx)
	if err != nil {
		return st // still starting up
	}
	out, err := c.Exec(cctx, "list")
	if err != nil {
		return st
	}
	if _, max, names, ok := parseList(out); ok {
		st.Ready, st.MaxPlayers = true, max
		if names != nil {
			st.Players = names
		}
	}
	return st
}

var versionRe = regexp.MustCompile(`Starting minecraft server version (\S+)`)

func (m *Manager) detectVersion() string {
	lines, _ := m.Logs(400)
	for i := len(lines) - 1; i >= 0; i-- {
		if v := versionRe.FindStringSubmatch(lines[i]); v != nil {
			return v[1]
		}
	}
	return ""
}

// ------------------------------------------------------------- lifecycle

func (m *Manager) Start(ctx context.Context) error {
	m.ops.Lock()
	defer m.ops.Unlock()
	if err := m.ensureWorldSelected(); err != nil {
		return err
	}
	m.log().Info("minecraft start")
	if err := m.Life.Start(ctx); err != nil {
		m.log().Error("minecraft start failed", "err", err)
		return err
	}
	return nil
}

func (m *Manager) Stop(ctx context.Context) error {
	m.ops.Lock()
	defer m.ops.Unlock()
	return m.stopLocked(ctx)
}

func (m *Manager) stopLocked(ctx context.Context) error {
	m.log().Info("minecraft stop")
	// Belt and braces: flush explicitly, then let the container's graceful
	// shutdown run "stop" (which saves again).
	if c, err := m.Console(ctx); err == nil {
		c.Exec(ctx, "save-all flush")
	}
	if err := m.Life.Stop(ctx); err != nil {
		m.log().Error("minecraft stop failed", "err", err)
		return err
	}
	return nil
}

func (m *Manager) Restart(ctx context.Context) error {
	m.ops.Lock()
	defer m.ops.Unlock()
	if err := m.stopLocked(ctx); err != nil {
		return err
	}
	m.log().Info("minecraft start")
	return m.Life.Start(ctx)
}

// WaitReady polls until the server answers on its console (it has finished
// loading the world and accepts players), the container stops, or max
// elapses. It returns the last status seen.
func (m *Manager) WaitReady(ctx context.Context, max time.Duration) Status {
	deadline := time.Now().Add(max)
	for {
		st := m.Status(ctx)
		if st.Ready || !st.Running || time.Now().After(deadline) || ctx.Err() != nil {
			return st
		}
		select {
		case <-ctx.Done():
			return st
		case <-time.After(time.Second):
		}
	}
}

func (m *Manager) running(ctx context.Context) bool {
	s, err := m.Life.State(ctx)
	return err == nil && s.Running
}

// --------------------------------------------------------------- console

// Command runs one console command. Commands are single-line; a leading
// "/" is accepted and stripped.
func (m *Manager) Command(ctx context.Context, cmd string) (string, error) {
	cmd = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(cmd), "/"))
	if cmd == "" || len(cmd) > 1000 || strings.ContainsAny(cmd, "\r\n\x00") {
		return "", errors.New("enter a single-line command (max 1000 characters)")
	}
	c, err := m.Console(ctx)
	if err != nil {
		return "", fmt.Errorf("%w (or still starting): %v", ErrNotRunning, err)
	}
	m.log().Info("minecraft console command", "cmd", firstWord(cmd))
	return c.Exec(ctx, cmd)
}

func firstWord(s string) string {
	w, _, _ := strings.Cut(s, " ")
	return w
}

// Logs returns the last n lines of logs/latest.log.
func (m *Manager) Logs(n int) ([]string, error) {
	if n <= 0 || n > 5000 {
		n = 200
	}
	f, err := os.Open(filepath.Join(m.Dir, "logs", "latest.log"))
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, err
	}
	defer f.Close()
	// Read at most the last 1 MiB.
	if st, err := f.Stat(); err == nil && st.Size() > 1<<20 {
		f.Seek(st.Size()-1<<20, io.SeekStart)
	}
	ring := make([]string, 0, n)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		if len(ring) == n {
			ring = ring[1:]
		}
		ring = append(ring, sc.Text())
	}
	return ring, sc.Err()
}

// -------------------------------------------------------------- settings

func (m *Manager) Settings() (map[string]string, error) {
	p, err := LoadProperties(m.propsPath())
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, s := range Editable {
		out[s.Key] = p.Get(s.Key)
	}
	return out, nil
}

// UpdateSettings validates and writes settings. They take effect on the
// next restart; the caller tells the user so.
func (m *Manager) UpdateSettings(changes map[string]string) error {
	for k, v := range changes {
		if err := ValidateSetting(k, v); err != nil {
			return err
		}
	}
	m.ops.Lock()
	defer m.ops.Unlock()
	p, err := LoadProperties(m.propsPath())
	if err != nil {
		return err
	}
	keys := make([]string, 0, len(changes))
	for k, v := range changes {
		p.Set(k, v)
		keys = append(keys, k)
	}
	sort.Strings(keys)
	m.log().Info("minecraft settings changed", "keys", keys)
	return p.Save(m.propsPath())
}

// Whitelist adds or removes a player (server must be running so Minecraft
// can resolve the player's UUID).
func (m *Manager) Whitelist(ctx context.Context, add bool, player string) (string, error) {
	if !regexp.MustCompile(`^[A-Za-z0-9_]{3,16}$`).MatchString(player) {
		return "", errors.New("player names are 3–16 letters, digits or '_'")
	}
	verb := "remove"
	if add {
		verb = "add"
	}
	return m.Command(ctx, "whitelist "+verb+" "+player)
}

// ---------------------------------------------------------------- worlds

type World struct {
	Name      string    `json:"name"`
	Current   bool      `json:"current"`
	Generated bool      `json:"generated"` // has level.dat
	SizeBytes int64     `json:"size_bytes"`
	Modified  time.Time `json:"modified"`
	Seed      string    `json:"seed,omitempty"`
	Type      string    `json:"type,omitempty"`
	Preset    string    `json:"preset,omitempty"`
}

type worldMeta struct {
	Seed    string    `json:"seed,omitempty"`
	Type    string    `json:"type,omitempty"`
	Created time.Time `json:"created"`
}

const metaFile = "craftbox-world.json"

var LevelTypes = map[string]string{
	"normal":       "minecraft:normal",
	"flat":         "minecraft:flat",
	"large_biomes": "minecraft:large_biomes",
	"amplified":    "minecraft:amplified",
}

// CurrentWorld is the world named by level-name ("worlds/<name>").
func (m *Manager) CurrentWorld() string {
	p, err := LoadProperties(m.propsPath())
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(p.Get("level-name"), "worlds/")
}

func dirSize(dir string) (size int64, mod time.Time) {
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if i, err := d.Info(); err == nil {
				size += i.Size()
				if i.ModTime().After(mod) {
					mod = i.ModTime()
				}
			}
		}
		return nil
	})
	return
}

func (m *Manager) Worlds() ([]World, error) {
	ents, err := os.ReadDir(m.worldsDir())
	if os.IsNotExist(err) {
		return []World{}, nil
	}
	if err != nil {
		return nil, err
	}
	cur := m.CurrentWorld()
	out := []World{}
	for _, e := range ents {
		if !e.IsDir() || ValidateWorldName(e.Name()) != nil {
			continue
		}
		d := m.worldDir(e.Name())
		w := World{Name: e.Name(), Current: e.Name() == cur}
		_, err := os.Stat(filepath.Join(d, "level.dat"))
		w.Generated = err == nil
		w.SizeBytes, w.Modified = dirSize(d)
		meta := m.readMeta(e.Name())
		w.Seed, w.Type, w.Preset = meta.Seed, meta.Type, meta.Preset
		out = append(out, w)
	}
	return out, nil
}

// CreateWorld registers a new world. Minecraft generates it the first time
// it starts with this world selected.
func (m *Manager) CreateWorld(name, seed, levelType string) error {
	return m.CreateWorldPreset(name, seed, levelType, "")
}

// CreateWorldPreset creates a world; preset "roadtrip" makes it a road-trip
// world (rules + starter kits, applied once the server runs it).
func (m *Manager) CreateWorldPreset(name, seed, levelType, preset string) error {
	if preset != "" && preset != PresetRoadtrip {
		return errors.New("unknown world preset")
	}
	if err := ValidateWorldName(name); err != nil {
		return err
	}
	if levelType == "" {
		levelType = "normal"
	}
	if _, ok := LevelTypes[levelType]; !ok {
		return errors.New("world type must be normal, flat, large_biomes or amplified")
	}
	if len(seed) > 64 || strings.ContainsAny(seed, "\r\n\x00") {
		return errors.New("seed must be a single line of at most 64 characters")
	}
	m.ops.Lock()
	defer m.ops.Unlock()
	if err := os.MkdirAll(m.worldsDir(), 0o750); err != nil {
		return err
	}
	d := m.worldDir(name)
	if err := os.Mkdir(d, 0o750); err != nil {
		if os.IsExist(err) {
			return ErrWorldExists
		}
		return err
	}
	b, _ := json.MarshalIndent(worldMetaV2{worldMeta: worldMeta{Seed: seed, Type: levelType, Created: m.now()}, Preset: preset}, "", "  ")
	m.log().Info("minecraft world created", "world", name, "type", levelType)
	return os.WriteFile(filepath.Join(d, metaFile), b, 0o640)
}

// SelectWorld makes name the active world, restarting the server if it is
// running.
func (m *Manager) SelectWorld(ctx context.Context, name string) error {
	if err := ValidateWorldName(name); err != nil {
		return err
	}
	m.ops.Lock()
	defer m.ops.Unlock()
	if _, err := os.Stat(m.worldDir(name)); err != nil {
		return ErrNoSuchWorld
	}
	wasRunning := m.running(ctx)
	if wasRunning {
		if err := m.stopLocked(ctx); err != nil {
			return err
		}
	}
	if err := m.setLevel(name); err != nil {
		return err
	}
	m.log().Info("minecraft world selected", "world", name)
	if wasRunning {
		return m.Life.Start(ctx)
	}
	return nil
}

func (m *Manager) setLevel(name string) error {
	p, err := LoadProperties(m.propsPath())
	if err != nil {
		return err
	}
	p.Set("level-name", "worlds/"+name)
	var meta worldMeta
	if b, err := os.ReadFile(filepath.Join(m.worldDir(name), metaFile)); err == nil {
		json.Unmarshal(b, &meta)
	}
	// Seed and type only matter for generation; set them so a new world is
	// generated as requested.
	p.Set("level-seed", meta.Seed)
	if t, ok := LevelTypes[meta.Type]; ok {
		p.Set("level-type", t)
	} else {
		p.Set("level-type", LevelTypes["normal"])
	}
	return p.Save(m.propsPath())
}

// ensureWorldSelected makes sure level-name points into worlds/, creating
// a default world on first start.
func (m *Manager) ensureWorldSelected() error {
	cur := m.CurrentWorld()
	if cur != "" && ValidateWorldName(cur) == nil {
		if _, err := os.Stat(m.worldDir(cur)); err == nil {
			return nil
		}
	}
	if _, err := os.Stat(m.worldDir("world")); os.IsNotExist(err) {
		os.MkdirAll(m.worldDir("world"), 0o750)
	}
	return m.setLevel("world")
}

// --------------------------------------------------------------- backups

type Backup struct {
	World     string    `json:"world"`
	File      string    `json:"file"`
	SizeBytes int64     `json:"size_bytes"`
	Created   time.Time `json:"created"`
	Label     string    `json:"label,omitempty"` // checkpoint name, e.g. "before the nether"
	Auto      bool      `json:"auto,omitempty"`  // made by the automatic timer
}

var labelSlugRe = regexp.MustCompile(`[^a-z0-9]+`)

// labelSlug turns "Before the Nether!" into "before-the-nether".
func labelSlug(label string) (string, error) {
	s := strings.Trim(labelSlugRe.ReplaceAllString(strings.ToLower(label), "-"), "-")
	if len(s) > 40 {
		s = strings.Trim(s[:40], "-")
	}
	if label != "" && s == "" {
		return "", errors.New("checkpoint name needs some letters or numbers")
	}
	if s == "auto" {
		return "", errors.New(`"auto" is reserved`)
	}
	return s, nil
}

// Checkpoint is a named backup ("before the nether"), never auto-pruned.
// auto=true makes a rolling automatic one instead.
func (m *Manager) Checkpoint(ctx context.Context, name, label string, auto bool) (Backup, error) {
	if err := ValidateWorldName(name); err != nil {
		return Backup{}, err
	}
	tag, err := labelSlug(label)
	if err != nil {
		return Backup{}, err
	}
	if auto {
		tag = "auto"
	}
	m.ops.Lock()
	defer m.ops.Unlock()
	return m.backupTagged(ctx, name, tag)
}

// Backup snapshots a world safely. If it is the live world, autosave is
// suspended and everything flushed to disk first, and always resumed.
func (m *Manager) Backup(ctx context.Context, name string) (Backup, error) {
	if err := ValidateWorldName(name); err != nil {
		return Backup{}, err
	}
	m.ops.Lock()
	defer m.ops.Unlock()
	return m.backupLocked(ctx, name)
}

func (m *Manager) backupLocked(ctx context.Context, name string) (Backup, error) {
	return m.backupTagged(ctx, name, "")
}

func (m *Manager) backupTagged(ctx context.Context, name, tag string) (Backup, error) {
	src := m.worldDir(name)
	if _, err := os.Stat(src); err != nil {
		return Backup{}, ErrNoSuchWorld
	}
	live := name == m.CurrentWorld() && m.running(ctx)
	if live {
		c, err := m.Console(ctx)
		if err != nil {
			return Backup{}, fmt.Errorf("server is running but its console is unreachable; refusing to copy a live world: %w", err)
		}
		if _, err := c.Exec(ctx, "save-off"); err != nil {
			return Backup{}, fmt.Errorf("save-off: %w", err)
		}
		defer func() {
			if _, err := c.Exec(context.WithoutCancel(ctx), "save-on"); err != nil {
				m.log().Error("minecraft save-on after backup FAILED; autosave is off", "err", err)
			}
		}()
		if _, err := c.Exec(ctx, "save-all flush"); err != nil {
			return Backup{}, fmt.Errorf("save-all flush: %w", err)
		}
	}
	dir := filepath.Join(m.BackupDir, name)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return Backup{}, err
	}
	ts := m.now().UTC()
	file := fmt.Sprintf("%s-%s.tar.gz", name, ts.Format("20060102-150405"))
	if tag != "" {
		file = fmt.Sprintf("%s-%s--%s.tar.gz", name, ts.Format("20060102-150405"), tag)
	}
	final := filepath.Join(dir, file)
	tmp, err := os.CreateTemp(dir, ".partial-*")
	if err != nil {
		return Backup{}, err
	}
	defer os.Remove(tmp.Name())
	if err := tarDir(tmp, src); err != nil {
		tmp.Close()
		return Backup{}, fmt.Errorf("archiving world: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return Backup{}, err
	}
	tmp.Close()
	if err := os.Rename(tmp.Name(), final); err != nil {
		return Backup{}, err
	}
	st, _ := os.Stat(final)
	m.log().Info("minecraft backup created", "world", name, "file", file, "bytes", st.Size(), "live", live)
	m.prune(name)
	b := parseBackupName(name, file)
	b.SizeBytes = st.Size()
	return b, nil
}

// prune keeps the newest Keep plain backups and KeepAuto automatic ones.
// Named checkpoints are only removed by hand.
func (m *Manager) prune(name string) {
	bs, err := m.Backups(name)
	if err != nil {
		return
	}
	keepAuto := m.KeepAuto
	if keepAuto <= 0 {
		keepAuto = 12
	}
	var plain, auto int
	for _, b := range bs {
		drop := false
		switch {
		case b.Label != "":
			continue
		case b.Auto:
			auto++
			drop = auto > keepAuto
		default:
			plain++
			drop = m.Keep > 0 && plain > m.Keep
		}
		if drop {
			if err := os.Remove(filepath.Join(m.BackupDir, name, b.File)); err == nil {
				m.log().Info("minecraft backup pruned", "file", b.File)
			}
		}
	}
}

// parseBackupName reads world, time and tag from a backup file name.
func parseBackupName(world, file string) Backup {
	rest := strings.TrimSuffix(strings.TrimPrefix(file, world+"-"), ".tar.gz")
	b := Backup{World: world, File: file}
	if len(rest) >= 15 {
		b.Created, _ = time.Parse("20060102-150405", rest[:15])
		if tag, ok := strings.CutPrefix(rest[15:], "--"); ok {
			if tag == "auto" {
				b.Auto = true
			} else {
				b.Label = strings.ReplaceAll(tag, "-", " ")
			}
		}
	}
	return b
}

// Backups lists a world's backups, newest first.
func (m *Manager) Backups(name string) ([]Backup, error) {
	if err := ValidateWorldName(name); err != nil {
		return nil, err
	}
	ents, err := os.ReadDir(filepath.Join(m.BackupDir, name))
	if os.IsNotExist(err) {
		return []Backup{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Backup{}
	for _, e := range ents {
		if !backupNameRe.MatchString(e.Name()) || !strings.HasPrefix(e.Name(), name+"-") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		b := parseBackupName(name, e.Name())
		b.SizeBytes = info.Size()
		out = append(out, b)
	}
	slices.SortFunc(out, func(a, b Backup) int { return b.Created.Compare(a.Created) })
	return out, nil
}

// BackupPath validates a backup file name and returns its path.
func (m *Manager) BackupPath(world, file string) (string, error) {
	if ValidateWorldName(world) != nil || !backupNameRe.MatchString(file) || !strings.HasPrefix(file, world+"-") {
		return "", errors.New("invalid backup name")
	}
	p := filepath.Join(m.BackupDir, world, file)
	if _, err := os.Stat(p); err != nil {
		return "", errors.New("no such backup")
	}
	return p, nil
}

// Restore replaces a world with a backup. The server is stopped first if
// it is using that world; the replaced world is kept as a safety backup.
func (m *Manager) Restore(ctx context.Context, world, file string) error {
	p, err := m.BackupPath(world, file)
	if err != nil {
		return err
	}
	// Open first: the safety backup below may prune old backups, and an
	// open handle keeps this one readable even if it is pruned.
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	m.ops.Lock()
	defer m.ops.Unlock()
	live := world == m.CurrentWorld() && m.running(ctx)
	if _, err := os.Stat(m.worldDir(world)); err == nil {
		// Safety net: snapshot what we're about to overwrite.
		if _, err := m.backupLocked(ctx, world); err != nil {
			return fmt.Errorf("safety backup before restore failed: %w", err)
		}
	}
	if live {
		if err := m.stopLocked(ctx); err != nil {
			return err
		}
	}
	if err := m.installWorld(world, f, "tgz", true); err != nil {
		if live {
			m.Life.Start(ctx)
		}
		return err
	}
	m.log().Info("minecraft world restored", "world", world, "backup", file)
	if live {
		return m.Life.Start(ctx)
	}
	return nil
}

// Import installs an uploaded .zip/.tar.gz world under a new name.
func (m *Manager) Import(ctx context.Context, name string, r io.Reader) error {
	if err := ValidateWorldName(name); err != nil {
		return err
	}
	if err := os.MkdirAll(m.worldsDir(), 0o750); err != nil {
		return err
	}
	// Spool to disk first: zip needs random access, and we never extract
	// straight from the network into the worlds directory.
	tmp, err := os.CreateTemp(m.worldsDir(), ".upload-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err := io.Copy(tmp, io.LimitReader(r, MaxWorldBytes)); err != nil {
		return err
	}
	kind, err := sniffArchive(tmp)
	if err != nil {
		return err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	m.ops.Lock()
	defer m.ops.Unlock()
	if _, err := os.Stat(m.worldDir(name)); err == nil {
		return ErrWorldExists
	}
	if err := m.installWorld(name, tmp, kind, false); err != nil {
		return err
	}
	m.log().Info("minecraft world imported", "world", name, "format", kind)
	return nil
}

// installWorld extracts an archive into a staging directory, locates the
// world root, then swaps it into place. On any error the existing world is
// untouched.
func (m *Manager) installWorld(name string, src io.Reader, kind string, replace bool) error {
	stage, err := os.MkdirTemp(m.worldsDir(), ".stage-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	switch kind {
	case "zip":
		f, ok := src.(*os.File)
		if !ok {
			return errors.New("zip import needs a file")
		}
		err = extractZip(f, stage)
	default:
		err = extractTarGz(src, stage)
	}
	if err != nil {
		return err
	}
	root, err := findWorldRoot(stage)
	if err != nil {
		return err
	}
	dst := m.worldDir(name)
	var old string
	if replace {
		if _, err := os.Stat(dst); err == nil {
			old = filepath.Join(m.worldsDir(), fmt.Sprintf(".old-%s-%d", name, m.now().UnixNano()))
			if err := os.Rename(dst, old); err != nil {
				return err
			}
		}
	}
	if err := os.Rename(root, dst); err != nil {
		if old != "" {
			os.Rename(old, dst)
		}
		return err
	}
	if old != "" {
		os.RemoveAll(old)
	}
	return nil
}

// Export writes a fresh, consistent backup of the world to w.
func (m *Manager) Export(ctx context.Context, name string, w io.Writer) (string, error) {
	b, err := m.Backup(ctx, name)
	if err != nil {
		return "", err
	}
	f, err := os.Open(filepath.Join(m.BackupDir, name, b.File))
	if err != nil {
		return "", err
	}
	defer f.Close()
	_, err = io.Copy(w, f)
	return b.File, err
}

// DeleteWorld removes a world that is not selected. Its backups are kept.
func (m *Manager) DeleteWorld(ctx context.Context, name string) error {
	if err := ValidateWorldName(name); err != nil {
		return err
	}
	m.ops.Lock()
	defer m.ops.Unlock()
	if name == m.CurrentWorld() {
		return ErrCurrentWorld
	}
	d := m.worldDir(name)
	if _, err := os.Stat(d); err != nil {
		return ErrNoSuchWorld
	}
	if _, err := os.Stat(filepath.Join(d, "level.dat")); err == nil {
		if _, err := m.backupLocked(ctx, name); err != nil {
			return fmt.Errorf("final backup before delete failed: %w", err)
		}
	}
	m.log().Info("minecraft world deleted", "world", name)
	return os.RemoveAll(d)
}

// RCONConsole returns a Console factory that reads rcon.port and
// rcon.password from server.properties and connects over loopback.
func RCONConsole(dir string, dial func(ctx context.Context, addr, pw string) (Console, error)) func(context.Context) (Console, error) {
	return func(ctx context.Context) (Console, error) {
		p, err := LoadProperties(filepath.Join(dir, "server.properties"))
		if err != nil {
			return nil, err
		}
		if p.Get("enable-rcon") != "true" || p.Get("rcon.password") == "" {
			return nil, errors.New("RCON is not enabled in server.properties")
		}
		port := p.Get("rcon.port")
		if port == "" {
			port = "25575"
		}
		return dial(ctx, "127.0.0.1:"+port, p.Get("rcon.password"))
	}
}
