# World builds

Python scripts that print Minecraft commands (one per line) for builds made
on the CraftBox. Run one, copy the output to the box and feed it to the
server line by line:

```sh
python3 tools/builds/arcade.py > /tmp/arcade.txt
# on the box: while read -r c; do sudo -u craftbox craftboxctl mc cmd "$c"; done < arcade.txt
```

- `arcade.py`: the arcade world (hub, Spleef, Vanishing Floor, Dropper,
  Parkour, PvP arena) for a superflat world. Needs `enable-command-block=true`.
- `mansion.py`, `mansion2.py`: the road trip mansion and its upgrade
  (factory, spa, portal, elevator). Coordinates are tied to where it was built.
