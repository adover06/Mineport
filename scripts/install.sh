#!/usr/bin/env bash
# CraftBox installer. Run as root on the NUC from an unpacked release
# (make dist), while the NUC has Internet:
#
#   sudo ./install.sh [--accept-eula] [--hostname craftbox] [--mc-version 26.4.1]
#
# Safe to re-run: existing config, secrets, worlds, passwords and Minecraft
# settings are never overwritten. It does NOT change how the NUC connects to
# the network; see "Network" at the end for the one-time Wi-Fi migration.
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
HOSTNAME_WANT=craftbox
MC_VERSION=26.4.1
ACCEPT_EULA=0
MC_IMAGE_REF=itzg/minecraft-server:latest

while [ $# -gt 0 ]; do
  case "$1" in
    --accept-eula) ACCEPT_EULA=1 ;;
    --hostname) HOSTNAME_WANT="$2"; shift ;;
    --mc-version) MC_VERSION="$2"; shift ;;
    -h|--help) sed -n '2,12p' "$0"; exit 0 ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
  shift
done

say()  { printf '\n\033[1m== %s\033[0m\n' "$*"; }
ok()   { printf '   %s\n' "$*"; }
die()  { printf '\033[31merror:\033[0m %s\n' "$*" >&2; exit 1; }

[ "$(id -u)" = 0 ] || die "run as root (sudo ./install.sh)"
[ "$(uname -m)" = x86_64 ] || die "CraftBox is built for x86_64"
[ -x "$HERE/bin/craftboxd" ] || die "run from an unpacked release (bin/ missing); build one with 'make dist'"
[[ "$HOSTNAME_WANT" =~ ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$ ]] || die "invalid hostname"

# ------------------------------------------------------------------ EULA
say "Minecraft licence"
if [ "$ACCEPT_EULA" != 1 ]; then
  echo "   Running a Minecraft server requires accepting Mojang's EULA:"
  echo "   https://aka.ms/MinecraftEULA"
  read -r -p "   Do you accept it? [y/N] " a
  [[ "$a" =~ ^[Yy] ]] || die "EULA not accepted; nothing was changed"
fi
ok "accepted"

# ------------------------------------------------------------------ backup
if [ -x /usr/local/sbin/craftbox-config-backup ]; then
  say "Backing up current CraftBox settings"
  /usr/local/sbin/craftbox-config-backup
fi

# ------------------------------------------------------------------ packages
say "Packages"
need=()
for p in network-manager avahi-daemon libnss-mdns nftables iw ca-certificates; do
  dpkg -s "$p" >/dev/null 2>&1 || need+=("$p")
done
if ! command -v docker >/dev/null; then
  need+=(docker.io docker-compose-v2)
elif ! docker compose version >/dev/null 2>&1; then
  need+=(docker-compose-v2)
fi
if [ ${#need[@]} -gt 0 ]; then
  ok "installing: ${need[*]}"
  apt-get update -q
  DEBIAN_FRONTEND=noninteractive apt-get install -y -q "${need[@]}"
else
  ok "all present"
fi
[ -x /usr/bin/docker ] || die "/usr/bin/docker not found"

# ------------------------------------------------------------------ user
say "User and directories"
getent group craftbox >/dev/null || groupadd --system craftbox
id craftbox >/dev/null 2>&1 || useradd --system --gid craftbox --home-dir /srv/craftbox --no-create-home --shell /usr/sbin/nologin craftbox
CB_UID=$(id -u craftbox); CB_GID=$(getent group craftbox | cut -d: -f3)
install -d -m 0755 -o root -g root /etc/craftbox /srv/craftbox
install -d -m 0750 -o craftbox -g craftbox /srv/craftbox/minecraft /srv/craftbox/backups
install -d -m 0755 -o craftbox -g craftbox /srv/craftbox/client
install -d -m 0700 -o root -g root /var/lib/craftbox /var/lib/craftbox/backup
install -d -m 0700 -o craftbox -g craftbox /var/lib/craftbox-web
if [ -n "${SUDO_USER:-}" ] && [ "$SUDO_USER" != root ]; then
  usermod -aG craftbox "$SUDO_USER"
  ok "$SUDO_USER may use craftboxctl (craftbox group; log in again to apply)"
fi
ok "craftbox uid=$CB_UID gid=$CB_GID"

# ------------------------------------------------------------------ programs
say "Programs and services"
install -m 0755 "$HERE"/bin/craftboxd "$HERE"/bin/craftbox-netd "$HERE"/bin/craftboxctl /usr/local/bin/
install -m 0755 "$HERE/scripts/config-backup.sh" /usr/local/sbin/craftbox-config-backup
install -m 0755 "$HERE/scripts/migrate/migrate-wifi.sh" /usr/local/sbin/craftbox-migrate-wifi
install -m 0755 "$HERE/scripts/migrate/wifi-rollback.sh" /usr/local/sbin/craftbox-wifi-rollback
install -m 0644 "$HERE"/deploy/systemd/craftbox-netd.service "$HERE"/deploy/systemd/craftboxd.service /etc/systemd/system/
install -d /etc/avahi/services
install -m 0644 "$HERE/deploy/avahi/craftbox.service" /etc/avahi/services/craftbox.service
ok "installed"

# ------------------------------------------------------------------ config
say "Configuration"
if [ ! -f /etc/craftbox/craftbox.yaml ]; then
  sed "s/^hostname: .*/hostname: $HOSTNAME_WANT          # reachable as $HOSTNAME_WANT.local via mDNS/" \
    "$HERE/config/craftbox.example.yaml" > /etc/craftbox/craftbox.yaml
  chmod 0644 /etc/craftbox/craftbox.yaml
  ok "wrote /etc/craftbox/craftbox.yaml (edit to taste)"
else
  ok "keeping /etc/craftbox/craftbox.yaml"
fi
/usr/local/bin/craftboxctl config check -config /etc/craftbox/craftbox.yaml >/dev/null || die "config check failed"

rand() { LC_ALL=C tr -dc 'A-Za-z0-9' </dev/urandom | head -c "$1"; }
if [ ! -f /etc/craftbox/secrets.yaml ]; then
  umask 077
  printf 'ap_psk: "%s"\nfallback_psk: "%s"\n' "$(rand 16)" "$(rand 16)" > /etc/craftbox/secrets.yaml
  umask 022
  ok "generated Wi-Fi passwords in /etc/craftbox/secrets.yaml (shown in the dashboard)"
else
  ok "keeping /etc/craftbox/secrets.yaml"
fi
chmod 0600 /etc/craftbox/secrets.yaml

# ------------------------------------------------------------------ minecraft
say "Minecraft $MC_VERSION"
MCDIR=/srv/craftbox/minecraft
JAR="minecraft_server.$MC_VERSION.jar"
if [ ! -f "$MCDIR/$JAR" ]; then
  runuser -u craftbox -- /usr/local/bin/craftboxctl mc fetch-server "$MC_VERSION" -dir "$MCDIR" >/dev/null
  ok "downloaded and verified $JAR"
else
  ok "have $JAR"
fi

if [ ! -f /srv/craftbox/.env ]; then
  docker image inspect "$MC_IMAGE_REF" >/dev/null 2>&1 || docker pull -q "$MC_IMAGE_REF" >/dev/null
  DIGEST=$(docker image inspect "$MC_IMAGE_REF" --format '{{index .RepoDigests 0}}')
  printf '# Exact image the server runs; pinned so it never needs a download.\nMC_IMAGE=%s\n' "$DIGEST" > /srv/craftbox/.env
  chmod 0644 /srv/craftbox/.env
  ok "pinned image $DIGEST"
else
  ok "keeping pinned image in /srv/craftbox/.env"
fi

install -m 0644 "$HERE/deploy/docker/compose.yaml" /srv/craftbox/compose.yaml

if [ ! -f /srv/craftbox/minecraft.env ]; then
  RCON=$(rand 24)
  cat > /srv/craftbox/minecraft.env <<EOF
EULA=TRUE
TYPE=CUSTOM
# Pinned: run this exact jar, never download (works offline).
CUSTOM_SERVER=/data/$JAR
MEMORY=4G
UID=$CB_UID
GID=$CB_GID
TZ=UTC
SKIP_SERVER_PROPERTIES=true
RCON_PORT=25575
RCON_PASSWORD=$RCON
EOF
  chown root:craftbox /srv/craftbox/minecraft.env; chmod 0640 /srv/craftbox/minecraft.env
  if [ ! -f "$MCDIR/server.properties" ]; then
    cat > "$MCDIR/server.properties" <<EOF
#Minecraft server properties (CraftBox owns this file)
motd=CraftBox
level-name=worlds/world
server-port=25565
online-mode=true
max-players=10
white-list=false
enable-rcon=true
rcon.port=25575
rcon.password=$RCON
broadcast-rcon-to-ops=false
EOF
    chown craftbox:craftbox "$MCDIR/server.properties"; chmod 0640 "$MCDIR/server.properties"
  fi
  echo "eula=true" > "$MCDIR/eula.txt"; chown craftbox:craftbox "$MCDIR/eula.txt"
  ok "wrote minecraft.env and server.properties"
else
  ok "keeping minecraft.env (to pin a new version, see docs/minecraft.md)"
fi

# ------------------------------------------------------------------ host
say "Host name and discovery"
if [ "$(hostnamectl --static)" != "$HOSTNAME_WANT" ]; then
  cp -a /etc/hosts "/var/lib/craftbox/backup/hosts.$(date +%Y%m%d-%H%M%S)"
  old=$(hostnamectl --static)
  hostnamectl set-hostname "$HOSTNAME_WANT"
  if grep -q '^127\.0\.1\.1' /etc/hosts; then
    sed -i "s/^127\.0\.1\.1[[:space:]].*/127.0.1.1 $HOSTNAME_WANT/" /etc/hosts
  else
    echo "127.0.1.1 $HOSTNAME_WANT" >> /etc/hosts
  fi
  ok "renamed $old -> $HOSTNAME_WANT"
fi
COUNTRY=$(awk '/^ *country:/{print $2; exit}' /etc/craftbox/craftbox.yaml)
COUNTRY=${COUNTRY:-US}
echo "options cfg80211 ieee80211_regdom=$COUNTRY" > /etc/modprobe.d/craftbox-regdom.conf
iw reg set "$COUNTRY" 2>/dev/null || true
# Publish IPv4 only: Java clients often fail on the link-local IPv6
# address and time out instead of falling back to IPv4.
AV=/etc/avahi/avahi-daemon.conf
if [ -f "$AV" ]; then
  sed -i 's/^#\?use-ipv6=.*/use-ipv6=no/' "$AV"
  if grep -q '^#\?publish-aaaa-on-ipv4' "$AV"; then
    sed -i 's/^#\?publish-aaaa-on-ipv4=.*/publish-aaaa-on-ipv4=no/' "$AV"
  else
    sed -i '/^\[publish\]/a publish-aaaa-on-ipv4=no' "$AV"
  fi
fi
systemctl enable --now avahi-daemon >/dev/null 2>&1 || true
systemctl restart avahi-daemon || true
ok "$HOSTNAME_WANT.local, Wi-Fi region $COUNTRY"

# ------------------------------------------------------------------ wireguard (optional)
if [ -f /etc/wireguard/wg0.conf ]; then
  say "WireGuard recovery"
  install -m 0755 "$HERE/deploy/wireguard/craftbox-wg-watchdog.sh" /usr/local/sbin/craftbox-wg-watchdog
  install -m 0644 "$HERE/deploy/wireguard/craftbox-wg-watchdog.service" "$HERE/deploy/wireguard/craftbox-wg-watchdog.timer" /etc/systemd/system/
  install -d /etc/systemd/system/wg-quick@wg0.service.d
  install -m 0644 "$HERE/deploy/wireguard/wg-quick-timesync.conf" /etc/systemd/system/wg-quick@wg0.service.d/craftbox-timesync.conf
  systemctl daemon-reload
  systemctl enable --now craftbox-wg-watchdog.timer >/dev/null 2>&1
  ok "tunnel waits for a correct clock at boot; watchdog re-syncs it if the tunnel stalls"
fi

# ------------------------------------------------------------------ start
say "Starting"
systemctl daemon-reload
systemctl enable craftbox-netd craftboxd >/dev/null 2>&1
systemctl restart craftbox-netd
sleep 2
systemctl restart craftboxd
docker compose -f /srv/craftbox/compose.yaml -p craftbox up -d --no-build --pull never minecraft >/dev/null
ok "craftbox-netd: $(systemctl is-active craftbox-netd), craftboxd: $(systemctl is-active craftboxd)"

# ------------------------------------------------------------------ admin password
if [ ! -f /var/lib/craftbox-web/admin.json ]; then
  say "Dashboard admin password"
  if [ -t 0 ]; then
    runuser -u craftbox -- /usr/local/bin/craftboxctl web passwd
  else
    echo "   Not a terminal. Set it later with: sudo -u craftbox craftboxctl web passwd"
  fi
fi

# ------------------------------------------------------------------ network
say "Done"
echo "   Dashboard: http://$HOSTNAME_WANT.local/"
if ! nmcli -t -f DEVICE,STATE device 2>/dev/null | grep -Eq '^(wl[^:]*):(connected|disconnected)'; then
  cat <<EOF

   Network: NetworkManager does not manage the Wi-Fi yet. CraftBox can't
   switch networks until it does. Read docs/recovery.md, keep a keyboard and
   monitor (or an Ethernet cable) handy, then run the one-time migration:
     sudo craftbox-migrate-wifi
EOF
fi
