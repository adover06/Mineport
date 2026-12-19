#!/usr/bin/env bash
# craftbox-config-backup: snapshot CraftBox's own settings (not worlds; those
# have their own backups) into /var/lib/craftbox/backup/config-<time>.tar.gz.
# Root-only: the archive contains Wi-Fi passwords and the admin password hash.
# Keeps the newest 10.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }

DEST=/var/lib/craftbox/backup
install -d -m 0700 "$DEST"
OUT="$DEST/config-$(date +%Y%m%d-%H%M%S).tar.gz"

paths=()
for p in /etc/craftbox /srv/craftbox/compose.yaml /srv/craftbox/.env \
         /srv/craftbox/minecraft.env /srv/craftbox/minecraft/server.properties \
         /srv/craftbox/minecraft/whitelist.json /srv/craftbox/minecraft/ops.json \
         /var/lib/craftbox/net.json /var/lib/craftbox/trusted-networks.json \
         /var/lib/craftbox-web/admin.json /etc/NetworkManager/conf.d/90-craftbox.conf \
         /etc/avahi/services/craftbox.service /etc/hosts; do
  [ -e "$p" ] && paths+=("$p")
done
# NetworkManager's CraftBox profiles (they hold saved Wi-Fi passwords).
for f in /etc/NetworkManager/system-connections/craftbox-* /etc/netplan/90-NM-*.yaml; do
  [ -e "$f" ] && paths+=("$f")
done

umask 077
tar -czf "$OUT" --absolute-names "${paths[@]}" 2>/dev/null
chmod 0600 "$OUT"
ls -1t "$DEST"/config-*.tar.gz 2>/dev/null | tail -n +11 | xargs -r rm -f
echo "$OUT"
