# Minecraft on CraftBox

The server is the [itzg/minecraft-server](https://github.com/itzg/docker-minecraft-server)
image (vanilla Java Edition) run by Docker Compose, with all data in plain files.

## Layout

```
/srv/craftbox/
  compose.yaml          container definition (host networking)
  minecraft.env         image settings: version, memory, UID/GID, RCON password (0640 root:craftbox)
  minecraft/            the server directory (/data in the container), owned by craftbox
    server.properties   managed by CraftBox (the image is told not to rewrite it)
    worlds/<name>/      one directory per world; level-name=worlds/<name>
    logs/latest.log
    whitelist.json ops.json ...
  backups/<world>/<world>-YYYYMMDD-HHMMSS.tar.gz
```

## Who does what

| Action | Done by | Privilege |
|---|---|---|
| start / stop / restart / container state | `craftbox-netd` helper: fixed `docker compose up/stop/ps` | root |
| console, player list, whitelist, save-off/on | RCON on 127.0.0.1:25575 | craftbox |
| worlds, backups, import/export, settings | files under /srv/craftbox | craftbox |

The web service is deliberately **not** in the `docker` group (that would be
equivalent to root). RCON listens on all interfaces but the CraftBox firewall
never opens 25575, so it is reachable only from the NUC itself.

## Safety rules

- **Live backups** run `save-off` → `save-all flush` → archive → `save-on`;
  `save-on` is always sent, even if archiving fails. If the server is running
  but its console can't be reached, the backup is refused rather than copying a
  world that's being written.
- **Restore** stops the server if it is using that world, takes a safety backup of
  the current state first, extracts into a staging directory, and only then swaps
  the world into place.
- **Import** accepts `.zip` or `.tar.gz`, staged on disk, with: no absolute paths,
  no `..`, no symlinks or special files, ≤ 8 GiB, exactly one `level.dat`.
- **Stop** flushes via RCON, then Docker sends SIGTERM and the server saves and exits
  (90 s grace period).
- Only a fixed list of `server.properties` keys can be edited (gamemode, difficulty,
  MOTD, whitelist, max players, ...). RCON settings, ports and level-name cannot.

## CLI (until the web UI)

```sh
sudo -u craftbox craftboxctl mc status
sudo -u craftbox craftboxctl mc cmd "list"
sudo -u craftbox craftboxctl mc set difficulty=hard gamemode=creative
sudo -u craftbox craftboxctl mc create islands -seed 1234 -type normal
sudo -u craftbox craftboxctl mc select islands
sudo -u craftbox craftboxctl mc backup islands
sudo -u craftbox craftboxctl mc restore islands islands-20261219-120000.tar.gz
```

## Offline play and accounts

With `online-mode=true` (the default) the server checks every player's
Microsoft/Mojang account with Mojang's session servers **when they join**. In
ROADTRIP mode there is no Internet, so joins fail with "Failed to verify
username".

For a trusted private network with no Internet you can set
`online-mode=false` (`craftboxctl mc set online-mode=false`, then restart). Be
aware of what that means:

- Anyone who can reach port 25565 can join **as any username**, including an
  operator's. Use it only on the CraftBox AP / Ethernet, never on Airbnb or
  public Wi-Fi (set `minecraft.expose_upstream: false` if you might forget).
- Player UUIDs are derived differently offline, so inventories and positions are
  stored per offline-UUID: switching modes makes players appear as new players.
- Skins don't load.

CraftBox never changes this setting on its own.

## Moving the server to another machine

1. `craftboxctl mc stop` (or export a world from the UI).
2. Copy `/srv/craftbox/` (at least `compose.yaml`, `minecraft.env`, `minecraft/`).
3. On the new machine (Linux or macOS with Docker): `docker compose up -d` in that
   directory. On macOS remove `network_mode: host` and add `ports: ["25565:25565"]`.
4. Or use any vanilla server: point it at `minecraft/` — worlds are standard
   Java Edition worlds under `worlds/`.

## Mojang EULA

The installer sets `EULA=TRUE` in `minecraft.env`. Running the server means you
accept the [Minecraft EULA](https://aka.ms/MinecraftEULA).

## Updating Minecraft (needs Internet)

The server is pinned so it starts offline: `minecraft.env` runs one exact
jar (`TYPE=CUSTOM`, `CUSTOM_SERVER=/data/minecraft_server.<version>.jar`) and
`/srv/craftbox/.env` pins the Docker image by digest. Nothing is downloaded
when the server starts.

To move to a new version while on home Wi-Fi:

1. Back up every world (dashboard → Worlds → Back up now). Worlds opened in a
   newer version can't be opened by an older one.
2. Download the new server jar from Mojang into `/srv/craftbox/minecraft/`
   as `minecraft_server.<version>.jar` (owned by `craftbox`).
3. Change `CUSTOM_SERVER` in `/srv/craftbox/minecraft.env` to the new file.
4. Optionally `sudo docker pull itzg/minecraft-server:latest` and put its new
   digest in `/srv/craftbox/.env`.
5. Restart the server from the dashboard. Players need the same game version.
