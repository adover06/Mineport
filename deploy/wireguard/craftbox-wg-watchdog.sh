#!/usr/bin/env bash
# craftbox-wg-watchdog: recover the WireGuard tunnel after a power cut.
#
# The NUC's clock battery can't be relied on: after losing power the clock
# may be months behind. WireGuard servers silently ignore handshakes with
# timestamps older than ones they've seen, and with a full tunnel
# (AllowedIPs 0.0.0.0/0) chrony can't reach a time server either, so the
# box never reconnects. If the tunnel has had no handshake for 3 minutes,
# take it down briefly, let chrony fix the clock over the normal network,
# and bring it back up. Run by craftbox-wg-watchdog.timer.
set -u
IF=${1:-wg0}
STALE=${STALE:-180}   # override for testing

systemctl is-active --quiet "wg-quick@$IF" || exit 0

# Give a freshly started tunnel time to connect (monotonic, clock-jump safe).
started_us=$(systemctl show "wg-quick@$IF" -p ActiveEnterTimestampMonotonic --value)
uptime_us=$(awk '{printf "%d", $1 * 1000000}' /proc/uptime)
[ -n "$started_us" ] && [ $(( (uptime_us - started_us) / 1000000 )) -lt "$STALE" ] && exit 0

last=$(wg show "$IF" latest-handshakes 2>/dev/null | awk '{print $2}' | sort -n | tail -1)
now=$(date +%s)
if [ -n "$last" ] && [ "$last" -gt 0 ] && [ $(( now - last )) -lt "$STALE" ] && [ $(( now - last )) -gt -60 ]; then
  exit 0   # tunnel is healthy
fi

# Without a route outside the tunnel (e.g. road trip mode, no upstream) there
# is nothing to fix.
ip route show table main default | grep -q . || exit 0

logger -t craftbox-wg-watchdog "no WireGuard handshake for ${STALE}s; syncing the clock outside the tunnel"
systemctl stop "wg-quick@$IF"
chronyc -a 'burst 4/4' >/dev/null 2>&1
if chronyc waitsync 12 0 0 5 >/dev/null 2>&1; then
  chronyc -a makestep >/dev/null 2>&1
  hwclock --systohc >/dev/null 2>&1 || true
  logger -t craftbox-wg-watchdog "clock synced: $(date -u)"
else
  logger -t craftbox-wg-watchdog "clock sync failed (no Internet?); restarting the tunnel anyway"
fi
systemctl start "wg-quick@$IF"
