#!/usr/bin/env python3
"""Mansion upgrade: factory, workshop island, spa wing, portal, elevator, beacon.

Same frame as mansion.py: u = right(+)/left(-), w = forward, y absolute.
Player origin X=-174, Z=-228 facing west; ground block y=63.
"""
PX, PZ, Y0 = -174, -228, 63
F = (-1, 0)
R = (-F[1], F[0])
D = {"forward": "west", "back": "east", "right": "north", "left": "south"}
cmds = []

def xz(u, w):
    return PX + u * R[0] + w * F[0], PZ + u * R[1] + w * F[1]

def fill(u1, w1, y1, u2, w2, y2, block, mode=""):
    x1, z1 = xz(u1, w1); x2, z2 = xz(u2, w2)
    cmds.append(f"fill {x1} {y1} {z1} {x2} {y2} {z2} {block} {mode}".strip())

def setb(u, w, y, block):
    x, z = xz(u, w)
    cmds.append(f"setblock {x} {y} {z} {block}")

def ring(u1, w1, u2, w2, y1, y2, block):
    fill(u1, w1, y1, u2, w1, y2, block); fill(u1, w2, y1, u2, w2, y2, block)
    fill(u1, w1, y1, u1, w2, y2, block); fill(u2, w1, y1, u2, w2, y2, block)

# ------------------------------------------------------------ 1. factory (ground floor, right wing)
fill(5, 4, 64, 10, 12, 68, "air")                     # remove the old cluttered workshop

def smelter_bank(u_f, u_fuel, w_from, w_to, block, face_furnace, face_fuel, out_chest_w):
    """Furnaces at u_f from w_from..w_to (w_from > w_to). Items flow toward w_to."""
    for w in range(w_to, w_from + 1):
        last = (w == w_to)
        setb(u_f, w, 65, f"{block}[facing={face_furnace}]")
        setb(u_f, w, 66, "hopper[facing=down]")                                   # feeder -> furnace top
        setb(u_f, w, 67, "hopper[facing=down]" if last else f"hopper[facing={D['back']}]")  # input chain
        setb(u_fuel, w, 65, f"hopper[facing={face_fuel}]")                         # fuel -> furnace side
        setb(u_fuel, w, 66, "hopper[facing=down]" if last else f"hopper[facing={D['back']}]")  # fuel chain
        setb(u_f, w, 64, f"hopper[facing={D['back']}]")                            # output chain
    setb(u_f, w_from, 68, f"chest[facing={D['back']}]")     # INPUT chest (top of the line)
    setb(u_fuel, w_from, 67, f"barrel[facing=up]")          # FUEL barrel (top of the fuel line)
    setb(u_f, out_chest_w, 64, f"chest[facing={D['back']}]")  # OUTPUT chest at the front

# Bank A: 8 furnaces along the right wall, facing into the room
smelter_bank(9, 10, 12, 5, "furnace", D["left"], D["left"], 4)
# Bank B: 4 blast furnaces along the partition side, facing into the room
smelter_bank(6, 5, 8, 5, "blast_furnace", D["right"], D["right"], 4)
# food corner: two smokers between the output chests
setb(7, 4, 64, f"smoker[facing={D['forward']}]")
setb(8, 4, 64, f"smoker[facing={D['forward']}]")
# factory floor + lighting
fill(7, 5, 63, 8, 12, 63, "polished_blackstone_bricks")
setb(7, 8, 68, "lantern[hanging=true]")
setb(8, 11, 68, "lantern[hanging=true]")

# ------------------------------------------------------------ 2. workshop island (upstairs, right wing)
fill(5, 5, 70, 9, 17, 74, "air")
island = [
    ("crafting_table", 6), ("crafting_table", 7), (f"anvil[facing={D['forward']}]", 8), ("smithing_table", 9),
    (f"grindstone[face=floor,facing={D['right']}]", 10), (f"stonecutter[facing={D['right']}]", 11),
    (f"loom[facing={D['right']}]", 12), ("cartography_table", 13), ("fletching_table", 14),
]
for block, w in island:
    setb(7, w, 70, block)
fill(6, 6, 69, 8, 14, 69, "polished_deepslate")       # island floor inlay
setb(7, 7, 69, "sea_lantern")                          # keep the factory's ceiling lights
setb(7, 11, 69, "sea_lantern")
setb(7, 8, 74, "lantern[hanging=true]")
setb(7, 12, 74, "lantern[hanging=true]")

# ------------------------------------------------------------ 3. elevator (bubble column, front-left of the hall)
EU, EW = -3, 4
setb(EU, EW, 63, "soul_sand")
fill(EU, EW, 64, EU, EW, 75, "bubble_column[drag=false]")
fill(EU, EW + 1, 64, EU, EW + 1, 75, "glass")           # glass on the hall-depth side
setb(EU + 1, EW, 64, f"spruce_door[facing={D['left']},half=lower,hinge=left]")
setb(EU + 1, EW, 65, f"spruce_door[facing={D['left']},half=upper,hinge=left]")
fill(EU + 1, EW, 66, EU + 1, EW, 68, "glass")
setb(EU + 1, EW, 70, f"spruce_door[facing={D['left']},half=lower,hinge=left]")
setb(EU + 1, EW, 71, f"spruce_door[facing={D['left']},half=upper,hinge=left]")
fill(EU + 1, EW, 72, EU + 1, EW, 74, "glass")
setb(EU + 1, EW, 69, "spruce_planks")
setb(EU + 1, EW, 75, "polished_deepslate")

# ------------------------------------------------------------ 4. spa wing behind the house
SW1, SW2 = 21, 35
fill(-13, 20, 64, 13, 37, 95, "air")                   # clear the site
fill(-13, 22, 58, 13, 37, 62, "cobbled_deepslate")      # foundation
fill(-13, 20, 63, 13, 37, 63, "polished_andesite")      # courtyard surface
fill(2, 19, 64, 3, 19, 66, "air")                       # back door out of the great hall
fill(2, 20, 63, 3, 20, 63, "polished_blackstone_bricks")
fill(-11, SW1, 63, 11, SW2, 70, "quartz_bricks", "hollow")
fill(-11, SW1, 70, 11, SW2, 70, "glass")                # glass roof
fill(2, SW1, 64, 3, SW1, 66, "air")                     # spa entrance
for a, b in [(-9, -6), (-4, -1)]:
    fill(a, SW2, 65, b, SW2, 68, "glass")               # back windows
for a, b in [(23, 26), (30, 33)]:
    fill(-11, a, 65, -11, b, 68, "glass")               # side windows
for u, w in [(-11, SW1), (11, SW1), (-11, SW2), (11, SW2)]:
    fill(u, w, 63, u, w, 71, "dark_oak_log")
    setb(u, w, 72, "lantern")
# pool
fill(-10, 22, 59, 0, 34, 63, "prismarine_bricks")
fill(-9, 23, 61, -1, 33, 63, "water")
for u in (-8, -5, -2):
    for w in (24, 28, 32):
        setb(u, w, 60, "sea_lantern")
for u, w in [(-10, 22), (0, 22), (-10, 34), (0, 34)]:
    setb(u, w, 64, "lantern")
# sauna
fill(2, 23, 63, 6, 28, 68, "spruce_planks", "hollow")
setb(2, 25, 64, f"spruce_door[facing={D['right']},half=lower,hinge=left]")
setb(2, 25, 65, f"spruce_door[facing={D['right']},half=upper,hinge=left]")
fill(5, 24, 64, 5, 26, 64, "spruce_slab[type=bottom]")
fill(4, 24, 64, 4, 24, 64, "spruce_slab[type=bottom]")
setb(5, 27, 64, "campfire[lit=true]")
fill(4, 27, 64, 4, 27, 64, "cobblestone_wall")
setb(4, 25, 67, "lantern[hanging=true]")
# steam room
fill(2, 29, 63, 6, 34, 68, "white_concrete", "hollow")
setb(2, 31, 64, f"spruce_door[facing={D['right']},half=lower,hinge=left]")
setb(2, 31, 65, f"spruce_door[facing={D['right']},half=upper,hinge=left]")
fill(5, 30, 64, 5, 32, 64, "quartz_slab[type=bottom]")
setb(5, 33, 64, "campfire[lit=true,signal_fire=true]")
setb(4, 33, 64, "water_cauldron[level=3]")
setb(3, 33, 64, "water_cauldron[level=3]")
setb(4, 31, 67, "lantern[hanging=true]")
# nether portal room (right side of the spa)
fill(8, 23, 63, 10, 33, 63, "polished_blackstone_bricks")
fill(9, 25, 64, 9, 28, 68, "obsidian")
fill(9, 26, 65, 9, 27, 67, "nether_portal[axis=x]")
for w in (24, 29):
    setb(9, w, 64, "soul_lantern")
setb(10, 23, 64, "crying_obsidian")
setb(10, 33, 64, "crying_obsidian")
# hedges around the new back courtyard
fill(-13, 22, 64, -13, 37, 64, "oak_leaves[persistent=true]")
fill(13, 22, 64, 13, 37, 64, "oak_leaves[persistent=true]")
fill(-13, 37, 64, 13, 37, 64, "oak_leaves[persistent=true]")
for u, w in [(-12, 36), (12, 36), (0, 36)]:
    fill(u, w, 64, u, w, 65, "spruce_fence")
    setb(u, w, 66, "lantern")

# ------------------------------------------------------------ 5. beacon on the tower
fill(6, 14, 85, 8, 16, 85, "iron_block")
setb(7, 15, 86, "beacon")

for c in cmds:
    print(c)
