# CraftBox architecture

CraftBox turns an Intel NUC into a headless Minecraft Java appliance with a web
console and safe, self-recovering network control.

## Components

```
 browser ──HTTPS/HTTP──▶ craftboxd (user: craftbox)
                          │  web UI, auth, Minecraft, backups, status
                          │
                          ├── docker compose ──▶ itzg/minecraft-server
                          │
                          └── unix socket ─────▶ craftbox-netd (root)
                              /run/craftbox/netd.sock   │ fixed operation set
                              (0660 root:craftbox)      ├── nmcli (NetworkManager)
                                                        ├── nft
                                                        └── hostnamectl / systemctl
```

| Binary | Runs as | Responsibility |
|---|---|---|
| `craftboxd` | `craftbox` (**not** in `docker`, which would be root-equivalent) | HTTP API + embedded UI, auth, Minecraft lifecycle via Compose/RCON, world backups |
| `craftbox-netd` | root | Privileged helper: network state machine, NetworkManager, firewall, Minecraft container start/stop/state, power actions |
| `craftboxctl` | admin over SSH | Status, dry-run planning, manual recovery |

## Privilege boundary

`craftboxd` never runs commands as root and never builds shell strings. It can
only ask `craftbox-netd` for one of these operations, as typed JSON:

| Operation | Arguments (validated in netd, not trusted from craftboxd) |
|---|---|
| `status` | – |
| `scan` | – |
| `apply_mode` | mode ∈ {ROADTRIP, CLIENT, SHARE, FALLBACK}; SSID (1–32 bytes, no control chars); PSK (8–63 printable ASCII or 64 hex) |
| `confirm` | transaction id |
| `forget` | saved network SSID |
| `set_ap` | SSID, PSK |
| `fallback` | – |
| `power` | action ∈ {reboot, shutdown, restart-craftbox} |
| `mc_start` / `mc_stop` / `mc_restart` / `mc_state` | – (fixed `docker compose` invocations) |

netd executes binaries by absolute path through `execx.Runner`
(`exec.CommandContext`, no `sh -c`, minimal environment). Secrets are passed
via stdin or root-only files, never argv, and are redacted from logs.

A compromised `craftboxd` can therefore change network mode or reboot the box —
both recoverable — but cannot run arbitrary commands as root.

## Network modes

| Mode | Wi-Fi (`wlp1s0`) | Ethernet (`eno1`) | Upstream trust |
|---|---|---|---|
| ROADTRIP | AP `CraftBox`, 10.42.1.1/24, DHCP | shared 10.42.0.1/24, DHCP | none |
| CLIENT | client of home/Airbnb Wi-Fi | shared 10.42.0.1/24, DHCP, no NAT | untrusted |
| SHARE | client of upstream Wi-Fi | shared + NAT to Wi-Fi | untrusted |
| FALLBACK | AP `CraftBox-Recovery` with known PSK | shared 10.42.0.1/24 | none |

Ethernet is up in **every** mode so a cable is always a way back in.

## Transactions and rollback

Every mode change goes through `netctl.Controller`:

1. Validate the request (before touching anything).
2. Snapshot the current backend state; journal the pending transaction to disk.
3. Execute planned steps, each under its own timeout.
4. Verify the target state by polling interface status until a deadline.
5. Failure → restore snapshot and verify the previous mode.
6. Restore failure → FALLBACK (recovery AP + Ethernet).
7. If the change may cut off the browser, it is *provisional*: the client must
   call `confirm` over the new path before the confirm deadline, or the
   controller reverts automatically (dead-man switch).
8. On daemon start, an unfinished journal entry triggers rollback/fallback.

Dry-run mode prints the planned steps and changes nothing.

## Firewall policy

Management (web UI, SSH) is allowed on AP, Ethernet and `wg0` only.
Minecraft 25565/tcp is allowed on AP and Ethernet, and on upstream Wi-Fi only
when `minecraft.expose_upstream: true`. Docker-published ports are filtered in
the `DOCKER-USER` chain so Docker cannot bypass this policy.

## Repository layout

```
cmd/craftboxd        web/API daemon (unprivileged)
cmd/craftbox-netd    privileged network helper
cmd/craftboxctl      CLI: status, dry-run, recovery
internal/config      config + secrets loading/validation
internal/validate    SSID/PSK/hostname/... validators
internal/execx       structured command execution, dry-run, redaction
internal/sysinfo     interface discovery, CPU/RAM/disk/uptime
internal/netctl      mode state machine, transactions, journal
internal/nm          NetworkManager backend (Phase 5)
internal/minecraft   Compose + RCON (Phase 6)
web/                 embedded static UI (Phase 7)
deploy/              systemd units, compose file, nftables
scripts/             install / inspect (bash, bootstrap only)
docs/                architecture, hardware, operations
```
