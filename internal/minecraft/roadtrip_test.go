package minecraft

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// scriptConsole answers commands with a function and records them.
type scriptConsole struct {
	mu   sync.Mutex
	cmds []string
	fn   func(cmd string) string
}

func (c *scriptConsole) Exec(_ context.Context, cmd string) (string, error) {
	c.mu.Lock()
	c.cmds = append(c.cmds, cmd)
	c.mu.Unlock()
	return c.fn(cmd), nil
}

func (c *scriptConsole) count(prefix string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, x := range c.cmds {
		if strings.HasPrefix(x, prefix) {
			n++
		}
	}
	return n
}

func gameConsole() *scriptConsole {
	return &scriptConsole{fn: func(cmd string) string {
		f := strings.Fields(cmd)
		switch {
		case f[0] == "gamerule":
			return "Game rule " + f[1] + " is now set to: " + f[2]
		case f[0] == "give":
			if f[1] == "Ghost" {
				return "No player was found"
			}
			return "Gave " + f[3] + " [x] to " + f[1]
		case strings.HasPrefix(cmd, "data get entity Steve Pos"):
			return "Steve has the following entity data: [800.5d, 70.0d, -1600.2d]"
		case strings.HasPrefix(cmd, "data get entity Steve Dimension"):
			return `Steve has the following entity data: "minecraft:overworld"`
		case strings.HasPrefix(cmd, "execute in minecraft:the_nether positioned 100 64 -200 run locate structure minecraft:fortress"):
			return "The nearest minecraft:fortress is at [160, ~, -240] (72 blocks away)"
		}
		return ""
	}}
}

func TestRoadtripTickAppliesRulesAndKitsOnce(t *testing.T) {
	m, _, _ := setup(t)
	con := gameConsole()
	m.Console = func(context.Context) (Console, error) { return con, nil }
	if err := m.CreateWorldPreset("trip", "", "normal", PresetRoadtrip); err != nil {
		t.Fatal(err)
	}
	st := Status{Ready: true, World: "trip", Players: []string{"Steve", "Alex"}}
	m.Tick(context.Background(), st)
	m.Tick(context.Background(), st)
	if n := con.count("gamerule "); n != len(roadtripRules) {
		t.Fatalf("rules applied %d times, want once each", n)
	}
	if n := con.count("give Steve "); n != len(RoadtripKit) {
		t.Fatalf("Steve got %d items, want one kit", n)
	}
	if n := con.count("give Alex "); n != len(RoadtripKit) {
		t.Fatalf("Alex got %d items", n)
	}
	g, _ := m.Guide("trip")
	if len(g.Kitted) != 2 || g.Preset != PresetRoadtrip {
		t.Fatalf("%+v", g)
	}
	// A failed give doesn't mark the player kitted, so it's retried.
	m.Tick(context.Background(), Status{Ready: true, World: "trip", Players: []string{"Ghost"}})
	if g, _ := m.Guide("trip"); len(g.Kitted) != 2 {
		t.Fatal("ghost marked kitted")
	}
	// Malicious names never reach the console.
	m.Tick(context.Background(), Status{Ready: true, World: "trip", Players: []string{"x; op Evil"}})
	if con.count("give x") != 0 {
		t.Fatal("bad name passed to give")
	}
}

func TestNonRoadtripWorldUntouched(t *testing.T) {
	m, _, _ := setup(t)
	con := gameConsole()
	m.Console = func(context.Context) (Console, error) { return con, nil }
	m.CreateWorld("plain", "", "normal")
	m.Tick(context.Background(), Status{Ready: true, World: "plain", Players: []string{"Steve"}})
	if len(con.cmds) != 0 {
		t.Fatal(con.cmds)
	}
}

func TestGuideAutoAndManual(t *testing.T) {
	m, _, _ := setup(t)
	m.CreateWorldPreset("trip", "", "normal", PresetRoadtrip)
	dir := filepath.Join(m.worldDir("trip"), "players", "advancements")
	os.MkdirAll(dir, 0o750)
	os.WriteFile(filepath.Join(dir, "a.json"), []byte(`{"minecraft:story/enter_the_nether":{"done":true},"minecraft:nether/find_fortress":{"done":false},"DataVersion":5141}`), 0o640)
	os.WriteFile(filepath.Join(dir, "b.json"), []byte(`{"minecraft:nether/obtain_blaze_rod":{"done":true}}`), 0o640)
	g, err := m.Guide("trip")
	if err != nil {
		t.Fatal(err)
	}
	state := map[string]GuideStep{}
	for _, s := range g.Steps {
		state[s.ID] = s
	}
	if !state["nether"].Done || !state["nether"].Auto || state["fortress"].Done || !state["blaze"].Done {
		t.Fatalf("%+v", state)
	}
	m.SetGuideStep("trip", "blaze", false) // only 1 rod: untick
	m.SetGuideStep("trip", "pearls", true)
	g, _ = m.Guide("trip")
	for _, s := range g.Steps {
		if s.ID == "blaze" && s.Done || s.ID == "pearls" && !s.Done {
			t.Fatalf("manual override failed: %+v", s)
		}
	}
	if err := m.SetGuideStep("trip", "nope", true); err == nil {
		t.Fatal("unknown step accepted")
	}
}

func TestLocateConvertsToNetherCoordinates(t *testing.T) {
	m, _, _ := setup(t)
	con := gameConsole()
	m.Console = func(context.Context) (Console, error) { return con, nil }
	r, err := m.Locate(context.Background(), "fortress", "Steve")
	if err != nil {
		t.Fatal(err, con.cmds)
	}
	if r.X != 160 || r.Z != -240 || r.Distance != 72 || r.Dimension != "minecraft:the_nether" {
		t.Fatalf("%+v", r)
	}
	if _, err := m.Locate(context.Background(), "fortress", "a b"); err == nil {
		t.Fatal("bad player name accepted")
	}
	if _, err := m.Locate(context.Background(), "spaceship", ""); err == nil {
		t.Fatal("unknown target accepted")
	}
}

func TestCheckpointsAndPruning(t *testing.T) {
	m, _, _ := setup(t)
	makeWorld(t, m, "trip", "x")
	m.Keep, m.KeepAuto = 2, 2
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	m.Now = func() time.Time { now = now.Add(time.Minute); return now }
	ctx := context.Background()
	named, err := m.Checkpoint(ctx, "trip", "Before the Nether!", false)
	if err != nil || named.Label != "before the nether" || !strings.HasSuffix(named.File, "--before-the-nether.tar.gz") {
		t.Fatal(named, err)
	}
	for i := 0; i < 4; i++ {
		if _, err := m.Checkpoint(ctx, "trip", "", true); err != nil {
			t.Fatal(err)
		}
		m.Backup(ctx, "trip")
	}
	bs, _ := m.Backups("trip")
	var autos, plain, labels int
	for _, b := range bs {
		switch {
		case b.Auto:
			autos++
		case b.Label != "":
			labels++
		default:
			plain++
		}
	}
	if autos != 2 || plain != 2 || labels != 1 {
		t.Fatalf("autos=%d plain=%d labels=%d: %v", autos, plain, labels, bs)
	}
	if _, err := m.BackupPath("trip", named.File); err != nil {
		t.Fatal("named checkpoint not addressable", err)
	}
	if _, err := m.Checkpoint(ctx, "trip", "auto", false); err == nil {
		t.Fatal(`"auto" label accepted`)
	}
	if _, err := m.Checkpoint(ctx, "trip", "!!!", false); err == nil {
		t.Fatal("empty slug accepted")
	}
}
