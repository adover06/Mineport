#!/usr/bin/env python3
"""Arcade world: hub + Spleef, Vanishing Floor, Dropper, Parkour, PvP arena.

Everything floats at y~100 above a superflat world. Uses command blocks
(enable-command-block=true). Prints one command per line.
"""
import json
import random

random.seed(20261220)
cmds = []
def c(s): cmds.append(s)
def fill(x1, y1, z1, x2, y2, z2, b, mode=""):
    c(f"fill {x1} {y1} {z1} {x2} {y2} {z2} {b} {mode}".strip())
def setb(x, y, z, b): c(f"setblock {x} {y} {z} {b}")
def ring(x1, z1, x2, z2, y1, y2, b):
    fill(x1, y1, z1, x2, y2, z1, b); fill(x1, y1, z2, x2, y2, z2, b)
    fill(x1, y1, z1, x1, y2, z2, b); fill(x2, y1, z1, x2, y2, z2, b)

def snbt_str(s):
    return json.dumps(s)  # double-quoted, escaped

def cb(x, y, z, command, kind="command_block", facing="down", auto=False):
    """Command block with a command. kind: command_block | chain_command_block | repeating_command_block."""
    a = ",auto:1b" if auto else ""
    setb(x, y, z, f"minecraft:{kind}[facing={facing}]{{Command:{snbt_str(command)}{a}}}")

def button_station(x, y, z, cmds_chain, label_block, button_facing="south"):
    """Impulse CB at (x,y,z) with a button in front; chain CBs go straight down."""
    cb(x, y, z, cmds_chain[0], "command_block", "down")
    for i, cmd in enumerate(cmds_chain[1:], 1):
        last = i == len(cmds_chain) - 1
        cb(x, y - i, z, cmd, "chain_command_block", "down", auto=True)
    dx, dz = {"south": (0, 1), "north": (0, -1), "east": (1, 0), "west": (-1, 0)}[button_facing]
    setb(x + dx, y, z + dz, f"minecraft:polished_blackstone_button[face=wall,facing={button_facing}]")
    setb(x, y + 1, z, label_block)
    setb(x, y + 2, z, "minecraft:lantern")

HUB = (0, 101, 0)
def to_hub():
    return ["spawnpoint @p 0 101 0", "tp @p 0 101 0"]

TITLE = lambda sel, text, color: f'title {sel} title {{"text":{snbt_str(text)},"color":"{color}"}}'

# ------------------------------------------------------------------ world rules
for r in ["keep_inventory true", "spawn_monsters false", "advance_time false", "advance_weather false",
          "mob_griefing false", "immediate_respawn true", "command_block_output false", "players_sleeping_percentage 1"]:
    c(f"gamerule {r}")
c("time set noon")
c("weather clear")
c("setworldspawn 0 101 0")

# ------------------------------------------------------------------ hub
fill(-12, 100, -12, 12, 100, 12, "minecraft:polished_andesite")
fill(-2, 100, -2, 2, 100, 2, "minecraft:quartz_block")
for x in (-8, -4, 4, 8):
    for z in (-8, -4, 4, 8):
        setb(x, 100, z, "minecraft:sea_lantern")
ring(-12, -12, 12, 12, 101, 103, "minecraft:glass")
fill(-12, 96, -12, 12, 99, 12, "minecraft:stone_bricks")          # thickness so chains have room
GAMES = [
    # x on the hub's north row, label block, destination, yaw facing the game
    ("spleef",  -8, "minecraft:white_wool",  (119, 101, 0), 90),
    ("vanish",  -4, "minecraft:red_wool",    (0, 101, 119), 180),
    ("dropper",  0, "minecraft:blue_wool",   (-100, 252, -7), 0),
    ("parkour",  4, "minecraft:yellow_wool", (0, 101, -93), 180),
    ("pvp",      8, "minecraft:orange_wool", (-122, 101, -100), -90),
]
for name, x, label, (dx, dy, dz), yaw in GAMES:
    # die in this game -> respawn at its lobby, facing the game
    button_station(x, 101, -10, [f"spawnpoint @p {dx} {dy} {dz} {yaw} 0", f"tp @p {dx} {dy} {dz} {yaw} 0"], label)

# ------------------------------------------------------------------ 1. Spleef  (centre 100,0)
SX1, SX2, SZ1, SZ2 = 88, 112, -12, 12
fill(SX1 - 1, 88, SZ1 - 1, SX2 + 1, 89, SZ2 + 1, "minecraft:stone_bricks")        # basin floor
fill(SX1, 90, SZ1, SX2, 90, SZ2, "minecraft:lava")
ring(SX1 - 1, SZ1 - 1, SX2 + 1, SZ2 + 1, 90, 99, "minecraft:stone_bricks")
ring(SX1 - 1, SZ1 - 1, SX2 + 1, SZ2 + 1, 100, 104, "minecraft:glass")
fill(SX1, 100, SZ1, SX2, 100, SZ2, "minecraft:snow_block")
# lobby east of the arena
fill(116, 100, -4, 123, 100, 4, "minecraft:polished_andesite")
ring(116, -4, 123, 4, 101, 102, "minecraft:glass")
fill(116, 96, -4, 123, 99, 4, "minecraft:stone_bricks")
SPLEEF_LOBBY = "@a[x=86,y=90,z=-14,dx=38,dy=16,dz=28]"   # arena + lobby
shovel = 'minecraft:diamond_shovel[minecraft:unbreakable={},minecraft:enchantments={"minecraft:efficiency":5}]'
button_station(120, 101, -3, [
    f"fill {SX1} 100 {SZ1} {SX2} 100 {SZ2} minecraft:snow_block",
    f"clear {SPLEEF_LOBBY}",
    f"give {SPLEEF_LOBBY} {shovel} 1",
    TITLE(SPLEEF_LOBBY, "SPLEEF!", "aqua"),
    f"spreadplayers 100 0 5 10 false {SPLEEF_LOBBY}",
], "minecraft:lime_wool")
button_station(118, 101, -3, to_hub(), "minecraft:purple_wool")

# ------------------------------------------------------------------ 2. Vanishing Floor  (centre 0,100)
VX1, VX2, VZ1, VZ2 = -12, 12, 88, 112
fill(VX1 - 1, 78, VZ1 - 1, VX2 + 1, 79, VZ2 + 1, "minecraft:stone_bricks")
fill(VX1, 80, VZ1, VX2, 80, VZ2, "minecraft:lava")
ring(VX1 - 1, VZ1 - 1, VX2 + 1, VZ2 + 1, 80, 104, "minecraft:red_stained_glass")
def vanish_floors():
    return [
        f"fill {VX1} 81 {VZ1} {VX2} 89 {VZ2} minecraft:air",
        f"fill {VX1} 92 {VZ1} {VX2} 99 {VZ2} minecraft:air",
        f"fill {VX1} 90 {VZ1} {VX2} 90 {VZ2} minecraft:white_concrete",
        f"fill {VX1} 91 {VZ1} {VX2} 91 {VZ2} minecraft:sand",
        f"fill {VX1} 100 {VZ1} {VX2} 100 {VZ2} minecraft:white_concrete",
        f"fill {VX1} 101 {VZ1} {VX2} 101 {VZ2} minecraft:sand",
    ]
for cmd in vanish_floors():
    c(cmd)
fill(-4, 100, 116, 4, 100, 123, "minecraft:polished_andesite")
ring(-4, 116, 4, 123, 101, 102, "minecraft:glass")
fill(-4, 92, 116, 4, 99, 123, "minecraft:stone_bricks")
VANISH_LOBBY = "@a[x=-14,y=80,z=86,dx=28,dy=26,dz=38]"   # arena + lobby
button_station(-3, 101, 120, vanish_floors() + [
    "kill @e[type=minecraft:falling_block]",
    TITLE(VANISH_LOBBY, "KEEP MOVING!", "red"),
    f"spreadplayers 0 100 5 10 false {VANISH_LOBBY}",
], "minecraft:lime_wool", button_facing="east")
button_station(-3, 101, 118, to_hub(), "minecraft:purple_wool", button_facing="east")
# the vanishing mechanic: remove the support under the sand a player stands on
cb(3, 99, 121, f"execute as @a[x={VX1},y=91,z={VZ1},dx=24,dy=14,dz=24] at @s if block ~ ~-1 ~ minecraft:sand run setblock ~ ~-2 ~ minecraft:air",
   "repeating_command_block", "up", auto=True)

# ------------------------------------------------------------------ 3. Dropper  (shaft at -100,0)
DX1, DX2, DZ1, DZ2 = -103, -97, -3, 3          # inside of the shaft
ring(DX1 - 1, DZ1 - 1, DX2 + 1, DZ2 + 1, 108, 250, "minecraft:light_blue_stained_glass")
fill(DX1, 108, DZ1, DX2, 109, DZ2, "minecraft:stone_bricks")
fill(DX1, 110, DZ1, DX2, 110, DZ2, "minecraft:smooth_stone")
fill(-101, 110, -1, -99, 110, 1, "minecraft:water")                       # the 3x3 target
colors = ["red", "orange", "yellow", "lime", "cyan", "blue", "purple", "magenta", "pink"]
# 5 floors, 25 blocks apart; each has a 3x3 hole at most 2 blocks off the one above
# and a smaller 2x2 decoy hole elsewhere.
DROPPER_LAYERS = [
    (225, (-100, 0), (-102, 2)), (200, (-101, -1), (-98, 2)), (175, (-99, 1), (-102, -2)),
    (150, (-100, -1), (-98, 2)), (125, (-101, 1), (-98, -2)),
]
for i, (y, (hx, hz), (dx2, dz2)) in enumerate(DROPPER_LAYERS):
    fill(DX1, y, DZ1, DX2, y, DZ2, f"minecraft:{colors[i % len(colors)]}_concrete")
    fill(hx - 1, y, hz - 1, hx + 1, y, hz + 1, "minecraft:air")
    fill(dx2, y, dz2, dx2 + 1, y, dz2 + 1, "minecraft:air") if DX1 <= dx2 + 1 <= DX2 and DZ1 <= dz2 + 1 <= DZ2 else None
# jump-off ledge at the top
fill(DX1 - 1, 251, DZ1 - 5, DX2 + 1, 251, DZ1 - 2, "minecraft:quartz_block")
ring(DX1 - 1, DZ1 - 5, DX2 + 1, DZ1 - 2, 252, 252, "minecraft:glass")
fill(DX1, 252, DZ1 - 2, DX2, 252, DZ1 - 2, "minecraft:air")                # open toward the shaft
setb(-100, 251, -7, "minecraft:sea_lantern")
button_station(-96, 252, -7, to_hub(), "minecraft:purple_wool", button_facing="west")   # back to hub
# win detection at the bottom
DROP_VOL = f"@a[x={DX1},y=110,z={DZ1},dx=6,dy=2,dz=6]"
cb(-104, 107, -5, f"execute as {DROP_VOL} at @s if block ~ ~ ~ minecraft:water run tag @s add cb_dropwin",
   "repeating_command_block", "east", auto=True)
cb(-103, 107, -5, TITLE("@a[tag=cb_dropwin]", "YOU MADE IT!", "gold"), "chain_command_block", "east", auto=True)
cb(-102, 107, -5, "tp @a[tag=cb_dropwin] -100 252 -7 0 0", "chain_command_block", "east", auto=True)
cb(-101, 107, -5, "tag @a[tag=cb_dropwin] remove cb_dropwin", "chain_command_block", "east", auto=True)

# ------------------------------------------------------------------ 4. Parkour  (starts at 0,-93, heads north)
fill(-3, 100, -96, 3, 100, -90, "minecraft:gold_block")
# Gentle course: gaps of 1-2 blocks; a 2-block gap never goes up; the first
# ten pads are 2x2. Each pad is (x, y, near_z, size); it extends north from near_z.
prng = random.Random(42)
pads = []
x, y, edge = 0, 100, -96                 # edge = far (north) row of the previous platform
for i in range(40):
    size = 2 if i < 10 else 1
    dist = prng.choice([2, 2, 3])        # dist 2 = 1-block gap, 3 = 2-block gap
    dy = prng.choice([0, 0, 1, -1]) if dist == 2 else prng.choice([0, -1])
    dx = prng.choice([-1, 0, 1]) if dist == 2 else 0
    y = max(96, min(110, y + dy))
    x = max(-8, min(8, x + dx))
    near = edge - dist
    pads.append((x, y, near, size))
    edge = near - size + 1
colors_p = ["lime", "yellow", "orange", "cyan", "light_blue", "pink", "magenta", "white"]
for i, (px, py, pz, size) in enumerate(pads):
    if i % 9 == 8:                       # checkpoint: 3x3 emerald, plate on a command block
        fill(px - 1, py, pz - 2, px + 1, py, pz, "minecraft:emerald_block")
        cb(px, py, pz - 1, f"spawnpoint @p {px} {py + 1} {pz - 1} 180 0", "command_block", "down")   # face the course
        setb(px, py + 1, pz - 1, "minecraft:light_weighted_pressure_plate")
    else:
        fill(px, py, pz - size + 1, px + size - 1, py, pz, f"minecraft:{colors_p[i % len(colors_p)]}_concrete")
lx, ly, lz, lsize = pads[-1]
fx, fy, fz = lx, ly, lz - lsize - 3
fill(fx - 2, fy, fz - 2, fx + 2, fy, fz + 2, "minecraft:diamond_block")
cb(fx, fy, fz, TITLE("@p", "PARKOUR COMPLETE!", "green"), "command_block", "down")
cb(fx, fy - 1, fz, "spawnpoint @p 0 101 -93 180 0", "chain_command_block", "down", auto=True)
cb(fx, fy - 2, fz, "tp @p 0 101 -93 180 0", "chain_command_block", "down", auto=True)
setb(fx, fy + 1, fz, "minecraft:heavy_weighted_pressure_plate")
# falling off = instant respawn at the last checkpoint
zmin = fz - 10
cb(-2, 99, -93, f"kill @a[x=-40,y=60,z={zmin},dx=80,dy=30,dz={-93 - zmin}]", "repeating_command_block", "up", auto=True)
button_station(2, 101, -91, to_hub(), "minecraft:purple_wool", button_facing="north")

# ------------------------------------------------------------------ 5. PvP arena  (centre -100,-100)
PX1, PX2, PZ1, PZ2 = -115, -85, -115, -85
fill(PX1, 99, PZ1, PX2, 99, PZ2, "minecraft:stone_bricks")
fill(PX1, 100, PZ1, PX2, 100, PZ2, "minecraft:mossy_stone_bricks")
ring(PX1 - 1, PZ1 - 1, PX2 + 1, PZ2 + 1, 99, 106, "minecraft:glass")
for _ in range(14):                                    # cover pillars and low walls
    cx = random.randint(PX1 + 3, PX2 - 3); cz = random.randint(PZ1 + 3, PZ2 - 3)
    if random.random() < 0.5:
        fill(cx, 101, cz, cx, 103, cz, "minecraft:cobblestone")
    else:
        fill(cx - 1, 101, cz, cx + 1, 102, cz, "minecraft:stone_bricks")
for (lx, lz) in [(PX1 + 2, PZ1 + 2), (PX2 - 2, PZ1 + 2), (PX1 + 2, PZ2 - 2), (PX2 - 2, PZ2 - 2), (-100, -100)]:
    setb(lx, 101, lz, "minecraft:sea_lantern")
fill(-126, 100, -104, -119, 100, -96, "minecraft:polished_andesite")
ring(-126, -104, -119, -96, 101, 102, "minecraft:glass")
fill(-126, 92, -104, -119, 99, -96, "minecraft:stone_bricks")
PVP_LOBBY = "@a[x=-127,y=99,z=-117,dx=44,dy=10,dz=34]"   # arena + lobby
kit = [
    f"clear {PVP_LOBBY}",
    f"item replace entity {PVP_LOBBY} armor.head with minecraft:iron_helmet",
    f"item replace entity {PVP_LOBBY} armor.chest with minecraft:iron_chestplate",
    f"item replace entity {PVP_LOBBY} armor.legs with minecraft:iron_leggings",
    f"item replace entity {PVP_LOBBY} armor.feet with minecraft:iron_boots",
    f"item replace entity {PVP_LOBBY} hotbar.0 with minecraft:iron_sword",
    f"item replace entity {PVP_LOBBY} hotbar.1 with minecraft:bow",
    f"item replace entity {PVP_LOBBY} hotbar.2 with minecraft:golden_apple 2",
    f"item replace entity {PVP_LOBBY} hotbar.3 with minecraft:cooked_beef 8",
    f"item replace entity {PVP_LOBBY} hotbar.8 with minecraft:arrow 24",
    f"item replace entity {PVP_LOBBY} weapon.offhand with minecraft:shield",
    f"effect clear {PVP_LOBBY}",
    f"effect give {PVP_LOBBY} minecraft:instant_health 1 10",
    TITLE(PVP_LOBBY, "FIGHT!", "red"),
    f"spreadplayers -100 -100 12 13 false {PVP_LOBBY}",
]
button_station(-122, 101, -103, kit, "minecraft:lime_wool")
button_station(-124, 101, -103, to_hub(), "minecraft:purple_wool")

areas = [(-16, -16, 16, 16), (84, -16, 127, 16), (-16, 84, 16, 127), (-112, -16, -88, 16),
         (-16, zmin, 16, -80), (-130, -120, -80, -80)]
pre = [f"forceload add {a} {b} {c2} {d}" for a, b, c2, d in areas]
post = [f"forceload remove {a} {b} {c2} {d}" for a, b, c2, d in areas] + [
    "spawnpoint @a 0 101 0", "tp @a 0 101 0", "gamemode survival @a"]
print("\n".join(pre + cmds + post))
