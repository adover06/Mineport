# Target hardware survey (Phase 1)

Collected read-only over SSH on 2026-12-18. Nothing was modified.

## Platform

| Item | Value |
|---|---|
| OS | Ubuntu 26.04.1 LTS (server), kernel 7.0.0-28-generic |
| Arch | x86_64, 4 cores |
| RAM | 15 GiB |
| Disk | 112 GB SATA SSD (Micron M500IT), LVM root 54 GB, 35 GB free |
| Hostname | `tripp` (to be renamed `craftbox`) |
| systemd | 259 |
| Docker | 29.10.2, Compose v5.8.1 |

## Network interfaces

| Interface | Hardware | Driver | Notes |
|---|---|---|---|
| `wlp1s0` | Intel Wireless 8260 `[8086:24f3]` | iwlwifi (fw 8000C-36) | Current upstream, 192.168.2.20/24 via DHCP |
| `eno1` | Intel I219-V `[8086:1570]` | e1000e | No carrier at survey time |
| `wg0` | WireGuard (wg-quick) | – | 10.7.0.12/24, rides over Wi-Fi; current admin path |
| `docker0`, `br-*` | Docker bridges | – | Ignored by CraftBox |

Interface names are **not** hard-coded anywhere; CraftBox identifies NICs by MAC
address (stored in config) and falls back to sysfs discovery.

## Networking stack at survey time

- netplan → systemd-networkd + wpa_supplicant manage `wlp1s0` and `eno1`.
- NetworkManager, `iw`, `avahi-daemon`, `dnsmasq`, `hostapd` are **not installed**
  (all available from the Ubuntu archive).
- ufw is active. Docker-published ports bypass ufw, which is one reason CraftBox
  uses its own nftables table instead.

## Wi-Fi AP capability

The Intel 8260 supports AP mode under iwlwifi. Intel's Location Aware Regulatory
(LAR) normally prevents initiating radiation on 5 GHz without a regulatory hint,
so CraftBox's AP is **2.4 GHz only** by design. Concurrent AP+STA on one radio
is to be confirmed with `iw list` once `iw` is installed; the design does not
depend on it (Wi-Fi is either AP *or* client, Ethernet is always available).

## Implications

1. The current SSH session (WireGuard over Wi-Fi) dies on any Wi-Fi change.
   A laptop on `eno1` must be verified as a lifeline before Phase 5.
2. Migrating from networkd to NetworkManager is the riskiest single step; it is
   done interface-by-interface, Ethernet first, behind a rollback timer.
