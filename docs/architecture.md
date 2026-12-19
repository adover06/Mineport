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
| `plan` / `apply` | mode ∈ {ROADTRIP, CLIENT, SHARE, FALLBACK}; SSID (1–32 bytes, no control chars); PSK (8–63 printable ASCII or 64 hex); provisional flag |
| `confirm` | transaction id |
| `forget` | saved network SSID |
| `fallback` | – |
| `wifi_info` | – (returns CraftBox's own AP/recovery names and passwords for the dashboard) |
| `reboot` / `poweroff` | – (fixed `systemctl` invocation, run 2 s after replying) |
| `mc_start` / `mc_stop` / `mc_restart` / `mc_state` | – (fixed `docker compose` invocations) |

The socket is `root:craftbox 0660`, so only root and members of the
`craftbox` group can call it.

netd executes binaries by absolute path through `execx.Runner`
(`exec.CommandContext`, no `sh -c`, minimal environment). Secrets are passed
via stdin or root-only files, never argv, and are redacted from logs.

A compromised `craftboxd` can therefore change network mode, read the AP
passwords, or reboot the box (all recoverable), but it cannot run arbitrary
commands as root.

## Web dashboard (craftboxd)

- Runs as `craftbox` with only `CAP_NET_BIND_SERVICE` (for port 80) and a
  strict systemd sandbox: it can write only `/srv/craftbox/minecraft`,
  `/srv/craftbox/backups` and its own `/var/lib/craftbox-web`.
- One admin account. Its PBKDF2-SHA256 hash (600k iterations) is stored in
  `/var/lib/craftbox-web/admin.json` (0600) and set with
  `sudo -u craftbox craftboxctl web passwd`. You can't set a password from an
  unauthenticated web form, so a fresh box can't be claimed by whoever
  reaches it first.
- Sessions are 256-bit random tokens kept in memory: HttpOnly,
  SameSite=Strict cookies, idle timeout 12 h, maximum age 7 days. Changing
  the password logs out every other session.
- Every state-changing request must carry `X-CraftBox: 1`, and a matching
  `Origin` if the browser sends one. Cross-site pages can't do that without
  a CORS preflight, which is never granted.
- Failed logins are throttled per address: 5 free tries, then an
  exponential lockout capped at 15 minutes.
- Strict CSP (`self` only, no inline script or style), `X-Frame-Options:
  DENY` and `nosniff`. All dynamic text is rendered with `textContent`.
- The UI is embedded in the binary and has no external assets, so it works
  offline.
- Every network change from the UI is *provisional*: the browser must
  confirm it within `fallback.confirm_timeout`, or netd reverts it.
- Plain HTTP only. The dashboard is reachable on CraftBox's own AP, Ethernet,
  `wg0`, and upstream Wi-Fi networks the owner has marked **trusted**
  ("This is my network" in the UI, `craftboxctl net trust -ssid …`). The
  trusted list is `/var/lib/craftbox/trusted-networks.json` (root, 0600).
  When joining any network the firewall is first applied as untrusted; admin
  ports open only after the join, once the SSID has been checked against the
  list. `management.allow_on_upstream: true` trusts every network.

## Discovery

- Host name `craftbox` → `craftbox.local` via Avahi, which also advertises
  `_http._tcp` (dashboard) and `_minecraft._tcp` (25565).
- craftboxd sends Minecraft's own LAN-discovery packets
  (`224.0.2.60:4445`) every 1.5 s while the server is ready, so the server
  shows up under Multiplayer → LAN games without typing an address.

## Offline operation

The Minecraft server runs a pinned jar (`TYPE=CUSTOM`) in an image pinned
by digest, started with `--pull never`, so starting or switching worlds
never needs the Internet. See docs/minecraft.md, "Updating Minecraft".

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
web/                 embedded static UI (vanilla JS, no build step)
tools/devserver      dashboard on localhost against simulated backends
deploy/              systemd units, compose file, nftables
scripts/             install / inspect (bash, bootstrap only)
docs/                architecture, hardware, operations
```
