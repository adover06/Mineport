package minecraft

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The "roadtrip" preset makes a world beatable in an evening: no losing
// items on death, one sleeper skips the night, no phantoms, easy
// difficulty, and every player starts with iron gear, food, building
// blocks and a ready-made Nether portal kit. All vanilla: nothing for the
// players to install.
const PresetRoadtrip = "roadtrip"

// Game rule names as of Minecraft 26.x (snake_case; verified against the
// 26.4.1 server).
var roadtripRules = [][2]string{
	{"keep_inventory", "true"},
	{"players_sleeping_percentage", "1"},
	{"spawn_phantoms", "false"},
	{"immediate_respawn", "true"},
}

// KitItem is one stack in the starter kit.
type KitItem struct {
	ID    string `json:"id"`
	Count int    `json:"count"`
}

var RoadtripKit = []KitItem{
	{"minecraft:iron_pickaxe", 1}, {"minecraft:iron_axe", 1}, {"minecraft:iron_shovel", 1},
	{"minecraft:iron_sword", 1}, {"minecraft:shield", 1},
	{"minecraft:iron_helmet", 1}, {"minecraft:iron_chestplate", 1},
	{"minecraft:iron_leggings", 1}, {"minecraft:iron_boots", 1},
	{"minecraft:bow", 1}, {"minecraft:arrow", 64},
	{"minecraft:cooked_beef", 48}, {"minecraft:white_bed", 1},
	{"minecraft:torch", 64}, {"minecraft:oak_log", 64},
	{"minecraft:cobblestone", 64}, {"minecraft:crafting_table", 1},
	{"minecraft:furnace", 1}, {"minecraft:water_bucket", 1},
	{"minecraft:obsidian", 10}, {"minecraft:flint_and_steel", 1},
}

// worldMeta lives in <world>/craftbox-world.json.
type worldMetaV2 struct {
	worldMeta
	Preset        string          `json:"preset,omitempty"`
	PresetApplied bool            `json:"preset_applied,omitempty"`
	Kitted        []string        `json:"kitted,omitempty"`
	Checked       map[string]bool `json:"checked,omitempty"`
}

func (m *Manager) readMeta(name string) worldMetaV2 {
	var w worldMetaV2
	if b, err := os.ReadFile(filepath.Join(m.worldDir(name), metaFile)); err == nil {
		json.Unmarshal(b, &w)
	}
	return w
}

// updateMeta applies fn to a world's metadata and saves it atomically.
func (m *Manager) updateMeta(name string, fn func(*worldMetaV2)) error {
	m.metaMu.Lock()
	defer m.metaMu.Unlock()
	w := m.readMeta(name)
	fn(&w)
	b, _ := json.MarshalIndent(w, "", "  ")
	d := m.worldDir(name)
	tmp, err := os.CreateTemp(d, ".meta-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	tmp.Chmod(0o640)
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(d, metaFile))
}

// Preset returns the preset a world was created with ("" for none).
func (m *Manager) Preset(name string) string { return m.readMeta(name).Preset }

var playerNameRe = regexp.MustCompile(`^[A-Za-z0-9_]{1,16}$`)

// Tick is called every few seconds while craftboxd runs. For a road-trip
// world it applies the game rules once the server is up and hands each
// player their starter kit the first time they're seen online.
func (m *Manager) Tick(ctx context.Context, st Status) {
	if !st.Ready || st.World == "" {
		return
	}
	meta := m.readMeta(st.World)
	if meta.Preset != PresetRoadtrip {
		return
	}
	c, err := m.Console(ctx)
	if err != nil {
		return
	}
	if !meta.PresetApplied {
		ok := true
		for _, r := range roadtripRules {
			out, err := c.Exec(ctx, "gamerule "+r[0]+" "+r[1])
			if err != nil || !strings.Contains(out, r[0]) {
				ok = false
				m.log().Warn("road trip rule not applied", "rule", r[0], "out", out, "err", err)
			}
		}
		if _, err := c.Exec(ctx, "difficulty easy"); err != nil {
			ok = false
		}
		if ok {
			m.updateMeta(st.World, func(w *worldMetaV2) { w.PresetApplied = true })
			m.log().Info("road trip rules applied", "world", st.World)
		}
	}
	for _, p := range st.Players {
		if !playerNameRe.MatchString(p) || slices.Contains(meta.Kitted, p) {
			continue
		}
		if m.giveKit(ctx, c, p) {
			m.updateMeta(st.World, func(w *worldMetaV2) {
				if !slices.Contains(w.Kitted, p) {
					w.Kitted = append(w.Kitted, p)
				}
			})
			m.log().Info("starter kit given", "world", st.World, "player", p)
		}
	}
}

func (m *Manager) giveKit(ctx context.Context, c Console, p string) bool {
	for _, it := range RoadtripKit {
		out, err := c.Exec(ctx, fmt.Sprintf("give %s %s %d", p, it.ID, it.Count))
		if err != nil || strings.Contains(out, "No player was found") || strings.Contains(out, "Unknown") || strings.Contains(out, "Incorrect") {
			m.log().Warn("starter kit item failed", "player", p, "item", it.ID, "out", out, "err", err)
			return false
		}
	}
	c.Exec(ctx, fmt.Sprintf(`tellraw %s {"text":"Starter kit delivered! Open the CraftBox dashboard's Guide to see what to do next.","color":"green"}`, p))
	return true
}

// ---------------------------------------------------------------- guide

// GuideStep is one stage on the road to the Ender Dragon.
type GuideStep struct {
	ID    string   `json:"id"`
	Title string   `json:"title"`
	Goal  string   `json:"goal"`
	Tips  []string `json:"tips"`
	// Advancement that completes the step automatically, if any.
	Advancement string `json:"advancement,omitempty"`
	// Locate is a structure the dashboard can find for the players.
	Locate string `json:"locate,omitempty"`
	Done   bool   `json:"done"`
	Auto   bool   `json:"auto"` // completed by an advancement
}

// GuideSteps is the plan for beating the game with the road-trip kit.
func GuideSteps() []GuideStep {
	return []GuideStep{
		{ID: "base", Title: "Set up camp",
			Goal: "Place your bed and make a small shelter before the first night.",
			Tips: []string{
				"Your kit has everything: place the crafting table and furnace, and sleep in the bed so you respawn here.",
				"Only one of you needs to sleep to skip the night.",
				"You keep your items when you die, so don't be afraid to take risks.",
			}},
		{ID: "nether", Title: "Light a Nether portal", Advancement: "minecraft:story/enter_the_nether",
			Goal: "Build the portal frame from your 10 obsidian and step through.",
			Tips: []string{
				"Portal frame: 4 wide by 5 tall, corners can be left empty (that's exactly 10 obsidian).",
				"Light the inside with flint and steel.",
				"Before going in, put a few cobblestone blocks in your hotbar to block lava.",
			}},
		{ID: "fortress", Title: "Find a Nether fortress", Advancement: "minecraft:nether/find_fortress", Locate: "fortress",
			Goal: "Fortresses are big dark-brick castles. Blazes live there.",
			Tips: []string{
				"Use the 'Find it' button to get the coordinates, then press F3 in game to see your own.",
				"Bridge across lava lakes with cobblestone; never dig straight down.",
			}},
		{ID: "blaze", Title: "Collect 7 blaze rods", Advancement: "minecraft:nether/obtain_blaze_rod",
			Goal: "Kill blazes (flying fire mobs) at the fortress's spawner until you have about 7 rods.",
			Tips: []string{
				"Fight them around a corner so they come to you; their fireballs are slow.",
				"Bow and arrows from your kit work well. Eat to heal between fights.",
				"This ticks itself when you get the first rod; untick and keep going until you have 7.",
			}},
		{ID: "pearls", Title: "Get 12 ender pearls",
			Goal: "You need about 12 pearls, which combine with blaze powder to make eyes of ender.",
			Tips: []string{
				"Fastest: trade gold with piglins at a bastion (use 'Find it'). Drop gold ingots near them.",
				"Or hunt endermen (tall black mobs) at night in the Overworld. Don't look them in the eye until you're ready.",
				"Tick this one yourself when you have 12 between you.",
			}, Locate: "bastion"},
		{ID: "stronghold", Title: "Find the stronghold", Advancement: "minecraft:story/follow_ender_eye", Locate: "stronghold",
			Goal: "Craft eyes of ender (blaze powder + ender pearl) and follow them to the stronghold.",
			Tips: []string{
				"Grind blaze rods into blaze powder in the crafting grid first.",
				"'Find it' shows where the stronghold is; throw an eye now and then to check.",
				"Strongholds are always 1,300+ blocks away. Shortcut: walk there in the Nether, where 1 block = 8 Overworld blocks. Divide the stronghold's X and Z by 8, walk to that spot in the Nether, build a portal there, and you come out right next to it.",
				"Dig down where the eyes sink, then search for the room with the portal.",
			}},
		{ID: "end", Title: "Open the End portal", Advancement: "minecraft:story/enter_the_end",
			Goal: "Fill every empty frame block with an eye of ender, then jump in.",
			Tips: []string{
				"Sleep and set your spawn nearby first, and bring food, blocks and your bow.",
				"Kill the silverfish spawner (if you see one) so it doesn't bother you.",
			}},
		{ID: "dragon", Title: "Defeat the Ender Dragon", Advancement: "minecraft:end/kill_dragon",
			Goal: "Destroy the crystals on the tall towers, then hit the dragon when it lands.",
			Tips: []string{
				"Shoot the crystals with arrows; caged ones need you to climb up (pillar with blocks).",
				"Don't put beds down in the End: they explode.",
				"When the dragon perches on the middle pillar, hit it with your sword.",
			}},
	}
}

// doneAdvancements returns every advancement any player has completed in
// a world (supports both the current players/advancements layout and the
// older advancements/ one).
func (m *Manager) doneAdvancements(name string) map[string]bool {
	done := map[string]bool{}
	for _, sub := range []string{filepath.Join("players", "advancements"), "advancements"} {
		ents, err := os.ReadDir(filepath.Join(m.worldDir(name), sub))
		if err != nil {
			continue
		}
		for _, e := range ents {
			if !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			b, err := os.ReadFile(filepath.Join(m.worldDir(name), sub, e.Name()))
			if err != nil {
				continue
			}
			var adv map[string]json.RawMessage
			if json.Unmarshal(b, &adv) != nil {
				continue
			}
			for k, v := range adv {
				var st struct{ Done bool }
				if json.Unmarshal(v, &st) == nil && st.Done {
					done[k] = true
				}
			}
		}
	}
	return done
}

// Guide is the guide's state for a world.
type Guide struct {
	World  string      `json:"world"`
	Preset string      `json:"preset"`
	Kitted []string    `json:"kitted"`
	Steps  []GuideStep `json:"steps"`
}

func (m *Manager) Guide(name string) (Guide, error) {
	if err := ValidateWorldName(name); err != nil {
		return Guide{}, err
	}
	if _, err := os.Stat(m.worldDir(name)); err != nil {
		return Guide{}, ErrNoSuchWorld
	}
	meta := m.readMeta(name)
	adv := m.doneAdvancements(name)
	steps := GuideSteps()
	for i := range steps {
		s := &steps[i]
		if s.Advancement != "" && adv[s.Advancement] {
			s.Done, s.Auto = true, true
		}
		if v, ok := meta.Checked[s.ID]; ok {
			s.Done = v // a manual tick/untick overrides
		}
	}
	kitted := meta.Kitted
	if kitted == nil {
		kitted = []string{}
	}
	return Guide{World: name, Preset: meta.Preset, Kitted: kitted, Steps: steps}, nil
}

// SetGuideStep records a manual tick or untick.
func (m *Manager) SetGuideStep(name, id string, done bool) error {
	if err := ValidateWorldName(name); err != nil {
		return err
	}
	if !slices.ContainsFunc(GuideSteps(), func(s GuideStep) bool { return s.ID == id }) {
		return errors.New("unknown guide step")
	}
	if _, err := os.Stat(m.worldDir(name)); err != nil {
		return ErrNoSuchWorld
	}
	return m.updateMeta(name, func(w *worldMetaV2) {
		if w.Checked == nil {
			w.Checked = map[string]bool{}
		}
		w.Checked[id] = done
	})
}

// ---------------------------------------------------------------- locate

var locateTargets = map[string]struct {
	structure string
	dim       string // dimension the structure is in
	label     string
}{
	"fortress":   {"minecraft:fortress", "minecraft:the_nether", "Nether fortress"},
	"bastion":    {"minecraft:bastion_remnant", "minecraft:the_nether", "bastion"},
	"stronghold": {"minecraft:stronghold", "minecraft:overworld", "stronghold"},
	"village":    {"#minecraft:village", "minecraft:overworld", "village"},
}

var (
	posRe    = regexp.MustCompile(`\[(-?[\d.]+)d, (-?[\d.]+)d, (-?[\d.]+)d\]`)
	dimRe    = regexp.MustCompile(`"(minecraft:[a-z_]+)"`)
	locateRe = regexp.MustCompile(`at \[(-?\d+), [^,]+, (-?\d+)\] \((\d+) blocks away\)`)
)

// LocateResult says where a structure is, in the dimension it's in.
type LocateResult struct {
	Target    string `json:"target"`
	Label     string `json:"label"`
	Dimension string `json:"dimension"`
	X         int    `json:"x"`
	Z         int    `json:"z"`
	Distance  int    `json:"distance"`
	From      string `json:"from"` // player it was measured from ("" = world centre)
}

// Locate finds the nearest structure to a player (or the world centre).
// Coordinates are converted between the Overworld and the Nether (1:8) so
// it works from either side.
func (m *Manager) Locate(ctx context.Context, target, player string) (LocateResult, error) {
	t, ok := locateTargets[target]
	if !ok {
		return LocateResult{}, errors.New("unknown thing to find")
	}
	if player != "" && !playerNameRe.MatchString(player) {
		return LocateResult{}, errors.New("invalid player name")
	}
	c, err := m.Console(ctx)
	if err != nil {
		return LocateResult{}, ErrNotRunning
	}
	x, z := 0.0, 0.0
	if player != "" {
		posOut, err1 := c.Exec(ctx, "data get entity "+player+" Pos")
		dimOut, err2 := c.Exec(ctx, "data get entity "+player+" Dimension")
		pm, dm := posRe.FindStringSubmatch(posOut), dimRe.FindStringSubmatch(dimOut)
		if err1 != nil || err2 != nil || pm == nil || dm == nil {
			return LocateResult{}, fmt.Errorf("%s doesn't seem to be online", player)
		}
		x, _ = strconv.ParseFloat(pm[1], 64)
		z, _ = strconv.ParseFloat(pm[3], 64)
		switch {
		case dm[1] == "minecraft:overworld" && t.dim == "minecraft:the_nether":
			x, z = x/8, z/8
		case dm[1] == "minecraft:the_nether" && t.dim == "minecraft:overworld":
			x, z = x*8, z*8
		case dm[1] == "minecraft:the_end":
			return LocateResult{}, errors.New("you're in the End already")
		}
	}
	out, err := c.Exec(ctx, fmt.Sprintf("execute in %s positioned %d 64 %d run locate structure %s", t.dim, int(x), int(z), t.structure))
	if err != nil {
		return LocateResult{}, err
	}
	lm := locateRe.FindStringSubmatch(out)
	if lm == nil {
		return LocateResult{}, fmt.Errorf("couldn't find a %s nearby", t.label)
	}
	r := LocateResult{Target: target, Label: t.label, Dimension: t.dim, From: player}
	r.X, _ = strconv.Atoi(lm[1])
	r.Z, _ = strconv.Atoi(lm[2])
	r.Distance, _ = strconv.Atoi(lm[3])
	return r, nil
}
