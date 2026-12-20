#!/usr/bin/env python3
"""Generate Minecraft commands for a mansion in front of the player.

Local frame: u = right (+) / left (-), w = forward distance from the player,
y = absolute height. Player at X=-174, Z=-228 facing west, ground block y=63.
"""
PX, PZ, Y0 = -174, -228, 63
F = (-1, 0)          # forward = west
R = (-F[1], F[0])    # right   = north  -> (0, -1)
DIRS = {"forward": "west", "back": "east", "right": "north", "left": "south"}

cmds = []

def xz(u, w):
    return PX + u * R[0] + w * F[0], PZ + u * R[1] + w * F[1]

def fill(u1, w1, y1, u2, w2, y2, block, mode=""):
    x1, z1 = xz(u1, w1)
    x2, z2 = xz(u2, w2)
    cmds.append(f"fill {x1} {y1} {z1} {x2} {y2} {z2} {block} {mode}".strip())

def setb(u, w, y, block):
    x, z = xz(u, w)
    cmds.append(f"setblock {x} {y} {z} {block}")

def ring(u1, w1, u2, w2, y1, y2, block):
    """Four wall strips of a rectangle (outline only)."""
    fill(u1, w1, y1, u2, w1, y2, block)
    fill(u1, w2, y1, u2, w2, y2, block)
    fill(u1, w1, y1, u1, w2, y2, block)
    fill(u2, w1, y1, u2, w2, y2, block)

D = DIRS
U1, U2, W1, W2 = -11, 11, 3, 19          # house footprint (walls)
FLOOR2, ROOF = 69, 75

# 1. clear the site (trees, village bits) and lay a solid foundation
fill(-14, 1, 64, 14, 22, 95, "air")
fill(-13, 1, 58, 13, 21, 62, "cobbled_deepslate")
fill(-13, 1, 63, 13, 21, 63, "polished_andesite")

# 2. shell, floors, bands
fill(U1, W1, Y0, U2, W2, ROOF, "spruce_planks", "hollow")
fill(U1 + 1, W1 + 1, Y0, U2 - 1, W2 - 1, Y0, "dark_oak_planks")
ring(U1, W1, U2, W2, 64, 64, "stone_bricks")
ring(U1, W1, U2, W2, FLOOR2, FLOOR2, "polished_deepslate")
fill(U1, W1, ROOF, U2, W2, ROOF, "polished_deepslate")
fill(U1 + 1, W1 + 1, FLOOR2, U2 - 1, W2 - 1, FLOOR2, "spruce_planks")

# 3. timber pillars
for u, w in [(U1, W1), (U2, W1), (U1, W2), (U2, W2)]:
    fill(u, w, Y0, u, w, ROOF + 1, "dark_oak_log")
for u, w in [(U1, 11), (U2, 11), (-5, W1), (5, W1), (-5, W2), (5, W2)]:
    fill(u, w, Y0, u, w, ROOF, "dark_oak_log")

# 4. windows
for a, b in [(-9, -7), (-3, -2), (2, 3), (7, 9)]:
    fill(a, W1, 65, b, W1, 67, "glass")              # front, ground floor
for a, b in [(-9, -7), (-3, 3), (7, 9)]:
    fill(a, W1, 71, b, W1, 73, "glass")              # front, upstairs (big centre window)
for a, b in [(-9, -7), (-3, 1), (7, 9)]:
    fill(a, W2, 65, b, W2, 67, "glass")              # back, ground floor
for a, b in [(-9, -7), (7, 9)]:
    fill(a, W2, 71, b, W2, 73, "glass")              # back, upstairs
for a, b in [(5, 8), (14, 17)]:
    fill(U2, a, 65, U2, b, 67, "glass")              # right side, ground floor
    fill(U2, a, 71, U2, b, 73, "glass")              # right side, upstairs
    fill(U1, a, 71, U1, b, 73, "glass")              # left side, upstairs (storage below)

# 5. front door with glass sidelights and transom
fill(-1, W1, 64, 1, W1, 67, "glass")
setb(0, W1, 64, f"spruce_door[facing={D['forward']},half=lower,hinge=left]")
setb(0, W1, 65, f"spruce_door[facing={D['forward']},half=upper,hinge=left]")

# 6. interior partitions with doorways (both floors)
for u in (-4, 4):
    fill(u, W1 + 1, 64, u, W2 - 1, 68, "spruce_planks")
    fill(u, 10, 64, u, 11, 66, "air")
    fill(u, W1 + 1, 70, u, W2 - 1, 74, "spruce_planks")
    fill(u, 10, 70, u, 11, 72, "air")

# 7. storage hall (left wing): 54 barrels + ender chest
fill(-10, 5, 64, -10, 17, 66, "barrel[facing=up]")
fill(-9, 18, 64, -5, 18, 66, "barrel[facing=up]")
setb(-7, 11, 64, "ender_chest")
setb(-7, 8, 64, "crafting_table")

# 8. workshop (right wing) along the right wall and front wall
face_in = D["left"]   # items on the right wall face into the room
workshop = [
    ("crafting_table", 5), (f"furnace[facing={face_in}]", 6), (f"blast_furnace[facing={face_in}]", 7),
    (f"smoker[facing={face_in}]", 8), (f"anvil[facing={D['forward']}]", 9), ("smithing_table", 10),
    (f"grindstone[face=floor,facing={face_in}]", 11), (f"stonecutter[facing={face_in}]", 12),
]
for block, w in workshop:
    setb(10, w, 64, block)
setb(6, 4, 64, "brewing_stand")
setb(7, 4, 64, "water_cauldron[level=3]")
setb(8, 4, 64, f"loom[facing={D['forward']}]")
setb(9, 4, 64, "cartography_table")

# 9. enchanting room: table + bookshelf ring (2 high, gap for entry)
setb(7, 15, 64, "enchanting_table")
fill(5, 13, 64, 6, 13, 65, "bookshelf")
fill(8, 13, 64, 9, 13, 65, "bookshelf")
fill(5, 17, 64, 9, 17, 65, "bookshelf")
fill(5, 14, 64, 5, 16, 65, "bookshelf")
fill(9, 14, 64, 9, 16, 65, "bookshelf")

# 10. great hall: carpet runner, grand staircase to the upper floor
fill(-2, 4, 64, 2, 12, 64, "red_carpet")
for k in range(5):
    w, y = 13 + k, 64 + k
    if k:
        fill(-1, w, 64, 1, w, y - 1, "spruce_planks")
    fill(-1, w, y, 1, w, y, f"spruce_stairs[facing={D['forward']}]")
fill(-1, 13, FLOOR2, 1, 17, FLOOR2, "air")                       # stairwell
fill(-2, 13, 70, -2, 17, 70, "spruce_fence")                     # railings
fill(2, 13, 70, 2, 17, 70, "spruce_fence")
fill(-1, 12, 70, 1, 12, 70, "spruce_fence")
for u, w in [(-7, 7), (-7, 14), (0, 7), (0, 10), (7, 7), (7, 11)]:
    setb(u, w, FLOOR2, "sea_lantern")                            # ceiling lights

# 11. upstairs: bedroom (left), storage + brewing (right), lights
fill(-9, 4, 70, -5, 18, 70, "white_carpet")
setb(-9, 6, 70, f"red_bed[facing={D['left']},part=foot]")
setb(-10, 6, 70, f"red_bed[facing={D['left']},part=head]")
setb(-9, 9, 70, f"blue_bed[facing={D['left']},part=foot]")
setb(-10, 9, 70, f"blue_bed[facing={D['left']},part=head]")
setb(-10, 7, 70, "barrel[facing=up]")
setb(-10, 7, 71, "lantern")
setb(-10, 11, 70, "barrel[facing=up]")
fill(-10, 14, 70, -10, 17, 71, "bookshelf")
fill(10, 5, 70, 10, 17, 72, "barrel[facing=up]")
setb(6, 4, 70, "brewing_stand")
setb(7, 4, 70, "brewing_stand")
setb(8, 4, 70, "water_cauldron[level=3]")
for u, w in [(-7, 7), (-7, 14), (0, 7), (7, 7), (7, 14)]:
    setb(u, w, ROOF, "sea_lantern")

# 12. ladder to the roof (back wall, right of the stairs)
fill(3, 18, 70, 3, 18, ROOF, f"ladder[facing={D['back']}]")

# 13. roof terrace: parapet, lanterns, rooftop farm
ring(U1, W1, U2, W2, ROOF + 1, ROOF + 1, "deepslate_bricks")
for u, w in [(U1, W1), (U2, W1), (U1, W2), (U2, W2), (0, W1), (0, W2), (U1, 11), (U2, 11)]:
    setb(u, w, ROOF + 2, "lantern")
fill(-10, 5, ROOF + 1, 0, 17, ROOF + 1, "polished_deepslate")   # farm bed / border
fill(-9, 6, ROOF + 1, -1, 16, ROOF + 1, "farmland[moisture=7]")
fill(-5, 6, ROOF + 1, -5, 16, ROOF + 1, "water")
fill(-9, 6, ROOF + 2, -6, 16, ROOF + 2, "wheat[age=7]")
fill(-4, 6, ROOF + 2, -3, 16, ROOF + 2, "carrots[age=7]")
fill(-2, 6, ROOF + 2, -1, 16, ROOF + 2, "potatoes[age=7]")

# 14. lookout tower on the roof (back-right corner)
TU1, TU2, TW1, TW2, TTOP = 5, 10, 13, 18, 85
fill(TU1, TW1, ROOF + 1, TU2, TW2, TTOP, "stone_bricks", "hollow")
for (a, b) in [(TW1, TW2)]:
    pass
fill(TU1, 15, ROOF + 2, TU1, 16, ROOF + 3, "air")                 # doorway from the terrace
for y1, y2 in [(80, 83)]:
    fill(TU1, 15, y1, TU1, 16, y2, "glass")
    fill(TU2, 15, y1, TU2, 16, y2, "glass")
    fill(7, TW1, y1, 8, TW1, y2, "glass")
    fill(7, TW2, y1, 8, TW2, y2, "glass")
fill(9, 16, ROOF + 2, 9, 16, TTOP, f"ladder[facing={D['left']}]")     # ladder up the inside
ring(TU1, TW1, TU2, TW2, TTOP + 1, TTOP + 1, "deepslate_bricks")
for u, w in [(TU1, TW1), (TU2, TW1), (TU1, TW2), (TU2, TW2)]:
    setb(u, w, TTOP + 2, "lantern")
setb(7, 15, TTOP, "sea_lantern")

# 15. courtyard: path, hedge wall, lamp posts
fill(-1, 1, 63, 1, 2, 63, "polished_blackstone_bricks")
fill(-13, 1, 64, -3, 1, 64, "oak_leaves[persistent=true]")
fill(3, 1, 64, 13, 1, 64, "oak_leaves[persistent=true]")
fill(-13, 1, 64, -13, 21, 64, "oak_leaves[persistent=true]")
fill(13, 1, 64, 13, 21, 64, "oak_leaves[persistent=true]")
fill(-13, 21, 64, 13, 21, 64, "oak_leaves[persistent=true]")
for u, w in [(-2, 1), (2, 1), (-12, 2), (12, 2), (-12, 11), (12, 11), (-12, 20), (12, 20), (0, 20)]:
    fill(u, w, 64, u, w, 65, "spruce_fence")
    setb(u, w, 66, "lantern")

for c in cmds:
    print(c)
