# Mineport / CraftBox

A portable Minecraft server in a box. An Intel NUC runs a Minecraft Java
server, makes its own Wi-Fi network when there's no Internet (road trips,
cabins, Airbnbs), and is managed from a web dashboard on your phone or
laptop. It's built to be hard to lock yourself out of.

![Overview](docs/images/overview.jpg)

## What it does

- **Plays anywhere.** In *Road trip* mode CraftBox broadcasts its own
  "CraftBox" Wi-Fi. Players join it and connect to `craftbox.local`; no
  Internet needed. At home it joins your Wi-Fi instead, and it switches to
  Road trip by itself if that network disappears.
- **Shows up in Minecraft by itself** under Multiplayer → LAN games.
- **Road trip worlds** make the game beatable in an evening: easy mode, keep
  your items on death, one sleeper skips the night, and everyone starts with
  iron gear, food, blocks and a Nether portal kit.
- **A guide to beating the game** that ticks itself off as you play, with
  *Find it* buttons that give exact coordinates for fortresses, bastions and
  the stronghold.
- **Checkpoints**: automatic saves every 20 minutes while people play, plus
  named checkpoints ("before the dragon") you can roll back to.
- **Safe network changes**: every change must be confirmed from the new
  network within two minutes or it undoes itself; a recovery Wi-Fi and the
  Ethernet port are always there as a way back in.

## Screenshots

These are taken from the development server (`go run ./tools/devserver`),
which runs the real dashboard against simulated players and network.

### Guide: the road to the Ender Dragon

Steps tick themselves when either player does them in game. *Find it* asks
the server where the nearest structure is.

![Guide](docs/images/guide.jpg)

### Worlds and checkpoints

Create a world (optionally a road trip world with a chosen seed), switch
worlds, save named checkpoints, back up, download and restore.

![Worlds](docs/images/worlds.jpg)

### Server: console and commands

Live server log and console, one-click common commands, and every command
the server supports with its usage.

![Server console](docs/images/server.jpg)

![Command reference](docs/images/commands.jpg)

### Network

Road trip (CraftBox's own Wi-Fi) or Join Wi-Fi, with a preview of what will
change and a confirm-or-revert safety net.

![Network](docs/images/network.jpg)

### Join page for players

Public page at `http://craftbox.local/join.html`: setup steps, the Prism
Launcher pack (shaders, performance, minimap, CraftBox pre-added) and a
controls cheat sheet. No password needed.

![Join page](docs/images/join.jpg)

### Login

One admin password, set on the box with `sudo -u craftbox craftboxctl web passwd`.

![Login](docs/images/login.jpg)

## Playing on it

1. **At home, with Internet:** install [Prism Launcher](https://prismlauncher.org),
   sign in with your Microsoft account, then open
   `http://craftbox.local/join.html`, download the pack and import it into
   Prism (*Add Instance → Import*). Launch once.
2. **Make the world:** dashboard → Worlds → New world. Keep *Road trip world*
   ticked (paste a seed if you have one; `tools/seedscout` can find good
   ones), create it, then *Play this world*.
3. **On the road:** power the box up. If it can't find your home Wi-Fi it
   starts the "CraftBox" Wi-Fi within about a minute. Join it, open Prism,
   and pick *CraftBox* in the server list.
4. Follow the **Guide** tab. Save a checkpoint before anything risky.

More: [docs/minecraft.md](docs/minecraft.md) (worlds, backups, offline play,
updating Minecraft) and [docs/recovery.md](docs/recovery.md) (locked out,
recovery Wi-Fi, automatic road trip).

## How it's built

Go, no web framework, vanilla HTML/CSS/JS embedded in the binary (no
external assets, works offline). Two daemons split by privilege:

- `craftboxd`: unprivileged web dashboard and API, manages world files.
- `craftbox-netd`: small root helper on a Unix socket that only accepts a
  fixed list of validated operations (network modes, firewall, starting and
  stopping the Minecraft container).

See [docs/architecture.md](docs/architecture.md) for the design and the
privilege boundary, and [docs/hardware.md](docs/hardware.md) for the target
hardware.

## Status

| Phase | State |
|---|---|
| 1. Hardware survey | done |
| 2. Architecture | done |
| 3. Read-only status/discovery | done (`craftboxctl status`) |
| 4. Network state machine, mocks, dry-run | done (`craftboxctl net plan`) |
| 5. NetworkManager backend, firewall, netd, migration | done; verified on the NUC incl. unconfirmed-change revert and reboot |
| 6. Minecraft (Docker Compose) | done; running Java 26.4.1 on the NUC (`craftboxctl mc`) |
| 7. Web UI | done; `craftboxd` on port 80 (`http://<box>/`) |
| 8. Installer, pinning, discovery | done (`make dist`, `sudo ./install.sh`) |
| Road trip features | done: road trip worlds, Guide with Find it, checkpoints, join page + Prism pack, seed scout, auto road trip, command reference |
| 9–10. Review, docs | planned |

## Development

```sh
make test      # unit tests (no network changes, runs on macOS or Linux)
make race      # tests with the race detector
make vet       # vet for host and linux/amd64
make linux     # static binaries in dist/linux-amd64/
go run ./tools/devserver   # dashboard on http://127.0.0.1:8080 with simulated network/Minecraft
make deploy    # update the dashboard on the NUC (HOST=user@host NUC_KEY=~/.ssh/key)
make deploy-all  # also the root network helper (re-applies network + firewall)
make dist      # release tarball for a fresh install
```

## Install on a fresh NUC

```sh
make dist                                   # on your computer
scp dist/craftbox-*.tar.gz nuc:             # copy it over
tar xzf craftbox-*.tar.gz && cd craftbox-*/
sudo ./install.sh                           # asks for the Minecraft EULA and an admin password
```

The installer needs Internet once (packages, the Minecraft server jar, the
Docker image). Afterwards everything runs offline. Re-running it never
overwrites settings, passwords or worlds. It does not touch how the NUC
connects to the network; the one-time Wi-Fi hand-over to NetworkManager is
`sudo craftbox-migrate-wifi` (see docs/recovery.md first).

## Try it on the NUC (read-only)

```sh
craftboxctl status                                  # host + interfaces
craftboxctl net plan -to ROADTRIP                   # what switching to AP would do
craftboxctl net plan -to CLIENT -ssid "Home WiFi" -ask-psk
```

`net plan` is always a dry run: it reads interface state and prints the steps;
it cannot change networking.
