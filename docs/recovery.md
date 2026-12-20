# Network recovery

CraftBox is built so a bad network change can't lock you out for good.
These are the layers, from automatic to fully manual.

## 1. Automatic (no action needed)

| Situation | What CraftBox does |
|---|---|
| New mode fails to come up (wrong password, no DHCP, command error, timeout) | Restores the previous mode within ~45 s |
| Previous mode can't be restored either | Starts the **CraftBox-Recovery** access point |
| You made a change from the web UI/CLI and didn't confirm it within 120 s | Reverts it (dead-man switch) |
| Power loss or crash in the middle of a change | Rolls the change back at next boot |
| After reboot the saved mode isn't actually up | Starts the recovery access point |

Ethernet (`eno1`, 10.42.0.1, with DHCP) is configured in **every** mode. A laptop
plugged into the NUC's Ethernet port gets an address automatically and can reach
`http://10.42.0.1` and `ssh adover@10.42.0.1`.

## 2. Recovery access point

- SSID: `CraftBox-Recovery`
- Password: `fallback_psk` in `/etc/craftbox/secrets.yaml` (write it down at install time)
- NUC address: `10.42.1.1` (web UI, SSH)

## 3. Force recovery mode at boot (no keyboard needed)

Create the flag file on the boot partition (pull the SSD and use another machine,
or from any shell):

```sh
sudo touch /boot/craftbox-recover
sudo reboot
```

At startup `craftbox-netd` sees the flag, deletes it, and starts the recovery AP.

## 4. Keyboard and monitor

Log in on the console, then:

```sh
craftboxctl net status                         # what does CraftBox think is going on?
sudo journalctl -u craftbox-netd -n 50         # what happened (transitions, rollbacks)
craftboxctl net fallback                       # recovery AP now
craftboxctl net apply -to CLIENT -ssid "Home WiFi" -ask-psk -permanent
craftboxctl net apply -to ROADTRIP -permanent
```

If `craftbox-netd` itself is broken:

```sh
sudo systemctl stop craftbox-netd
sudo nft delete table inet craftbox            # drop the CraftBox firewall
nmcli device wifi connect "Home WiFi" --ask    # plain NetworkManager
```

## 5. Undo the NetworkManager migration completely

The pre-migration configuration is backed up in `/var/lib/craftbox/backup/<timestamp>/`
(netplan, WireGuard, firewall state). The Wi-Fi handover can be reversed with:

```sh
sudo /usr/local/sbin/craftbox-wifi-rollback wlp1s0 craftbox-client-3e692497
```

which restores the netplan/systemd-networkd Wi-Fi configuration that existed before
CraftBox. Remove `/etc/systemd/network/zzzz-dracut-default.network` to let networkd
DHCP on all interfaces again.

## Where things live

| Path | Contents |
|---|---|
| `/etc/craftbox/craftbox.yaml` | configuration |
| `/etc/craftbox/secrets.yaml` (0600) | AP + recovery passwords |
| `/var/lib/craftbox/net.json` (0600) | committed mode + in-flight transaction journal (no passwords) |
| `/var/lib/craftbox/backup/` | pre-CraftBox network configuration |
| `/etc/NetworkManager/conf.d/90-craftbox.conf` | interfaces NetworkManager must ignore (wg*, docker*) |
| `/etc/modprobe.d/craftbox-regdom.conf` | Wi-Fi regulatory domain |

## Settings backups

`sudo craftbox-config-backup` saves CraftBox's own settings (config, Wi-Fi
passwords, trusted networks, admin password hash, NetworkManager profiles,
Minecraft settings, whitelist) to `/var/lib/craftbox/backup/config-*.tar.gz`
(root only, newest 10 kept). The installer runs it before changing anything.
Worlds are backed up separately from the dashboard.

## Automatic road trip

If CraftBox was on a Wi-Fi network (Join Wi-Fi) and that network is
**missing at boot**, it starts its own "CraftBox" Wi-Fi (road trip mode)
instead of waiting. If the network **disappears while running** for
`fallback.auto_roadtrip` (default 3 minutes), it does the same. Join
"CraftBox" with the usual password and open http://10.42.1.1.

It never switches back by itself; pick your Wi-Fi again on the Network page
when you're home. If the road trip Wi-Fi can't start, the recovery network
("CraftBox-Recovery") comes up instead, and the Ethernet port
(http://10.42.0.1) works in every case. Set `auto_roadtrip: 0` to turn this
off.

## WireGuard after a power cut

The NUC's clock battery may be flat, so after losing power the clock can be
months behind. WireGuard servers ignore handshakes with old timestamps, and
with a full tunnel the box then can't reach a time server either: the tunnel
never comes back and the box has no Internet.

Two fixes are installed when `/etc/wireguard/wg0.conf` exists:

- `wg-quick@wg0` waits up to ~45 s for chrony to sync before starting.
- `craftbox-wg-watchdog.timer` checks every 2 minutes; if the tunnel has had
  no handshake for 3 minutes it stops the tunnel, lets chrony fix the clock
  over the normal network, and starts it again (`journalctl -t craftbox-wg-watchdog`).

Manual fix: `sudo date -u -s "YYYY-MM-DD HH:MM:SS"` then
`sudo systemctl restart wg-quick@wg0`. Long term, replace the CR2032 battery.
