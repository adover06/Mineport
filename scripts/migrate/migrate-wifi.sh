#!/bin/bash
# One-time migration of the Wi-Fi interface from netplan/systemd-networkd to
# NetworkManager. Runs detached (systemd-run) so a dropped SSH session can't
# interrupt it. A rollback timer is armed FIRST; the operator must cancel it
# (systemctl stop craftbox-wifi-rollback.timer) after reconnecting, or the
# previous netplan configuration is restored automatically.
#
# Usage: migrate-wifi.sh WIFI_DEV "SSID" [ROLLBACK_SECONDS]
set -u
DEV=$1 SSID=$2 DELAY=${3:-240}
STATE=/var/lib/craftbox
LOG=$STATE/migrate-wifi.log
exec >>"$LOG" 2>&1
echo "=== $(date -Is) migrate-wifi start dev=$DEV ssid=$SSID"

NAME=craftbox-client-$(printf '%s' "$SSID" | sha256sum | cut -c1-8)
ROLLBACK=/usr/local/sbin/craftbox-wifi-rollback

fail() { echo "FAIL: $*"; systemctl stop craftbox-wifi-rollback.timer 2>/dev/null; "$ROLLBACK" "$DEV" "$NAME"; exit 1; }

# 0. Save the exact pre-migration netplan for rollback, arm the dead-man timer.
install -m 600 /etc/netplan/00-installer-config.yaml "$STATE/pre-wifi-netplan.yaml"
systemd-run --unit=craftbox-wifi-rollback --on-active="$DELAY" --timer-property=AccuracySec=1s \
  "$ROLLBACK" "$DEV" "$NAME" || { echo "cannot arm rollback timer; aborting before any change"; exit 1; }
echo "rollback armed for ${DELAY}s"

# 1. Read the current password from netplan's wpa_supplicant config (never printed).
PSK=$(python3 - "$DEV" <<'PY'
import re, sys
s = open(f"/run/netplan/wpa-{sys.argv[1]}.conf").read()
m = re.search(r'^\s*psk="(.*)"\s*$', s, re.M)
print(m.group(1) if m else "", end="")
PY
)
[ -n "$PSK" ] || fail "could not read current Wi-Fi password"

# 2. Create the NetworkManager client profile (inactive while the device is unmanaged).
nmcli connection delete id "$NAME" >/dev/null 2>&1
nmcli connection add type wifi con-name "$NAME" ifname "$DEV" ssid "$SSID" \
  connection.autoconnect yes wifi-sec.key-mgmt wpa-psk wifi-sec.psk placeholder1 \
  ipv4.method auto ipv6.method auto >/dev/null || fail "profile add"
printf 'set wifi-sec.psk %s\nsave persistent\nquit\n' "$PSK" | nmcli connection edit id "$NAME" >/dev/null 2>&1
[ "$(nmcli -s -g 802-11-wireless-security.psk connection show id "$NAME" | sed 's/\\\(.\)/\1/g')" = "$PSK" ] \
  || fail "stored password mismatch"
unset PSK
echo "profile $NAME ready"

# 3. Release the device from networkd (connectivity drops here).
printf 'network:\n  version: 2\n' > /etc/netplan/00-installer-config.yaml
chmod 600 /etc/netplan/00-installer-config.yaml
netplan generate || fail "netplan generate"
systemctl daemon-reload
networkctl reload
systemctl stop "netplan-wpa-$DEV.service" 2>/dev/null
networkctl reconfigure "$DEV" 2>/dev/null
echo "released from networkd"

# 4. Hand the device to NetworkManager.
sed -i "s/interface-name:$DEV;//" /etc/NetworkManager/conf.d/90-craftbox.conf
nmcli general reload conf
udevadm trigger --action=change "/sys/class/net/$DEV"; udevadm settle -t 10
nmcli device set "$DEV" managed yes || fail "set managed"
sleep 2
nmcli --wait 60 connection up id "$NAME" ifname "$DEV" || fail "connection up"

# 5. Verify: address + gateway reachable.
for i in $(seq 1 30); do
  ADDR=$(ip -4 -br addr show "$DEV" | awk '{print $3}')
  GW=$(ip -4 route show default dev "$DEV" | awk '{print $3; exit}')
  [ -n "$ADDR" ] && [ -n "$GW" ] && ping -c1 -W2 -I "$DEV" "$GW" >/dev/null && break
  sleep 2
done
[ -n "${ADDR:-}" ] && [ -n "${GW:-}" ] || fail "no address/gateway on $DEV"
echo "connected: $ADDR via $GW"
systemctl restart wg-quick@wg0 2>/dev/null && echo "wg0 restarted"
echo "=== $(date -Is) migrate-wifi OK; waiting for operator to cancel rollback timer"
