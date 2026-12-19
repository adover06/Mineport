#!/bin/bash
# Restores the pre-migration netplan/networkd Wi-Fi configuration.
# Usage: craftbox-wifi-rollback WIFI_DEV PROFILE_NAME
DEV=$1 NAME=$2
STATE=/var/lib/craftbox
exec >>"$STATE/migrate-wifi.log" 2>&1
echo "=== $(date -Is) ROLLBACK dev=$DEV"
nmcli connection down id "$NAME" 2>/dev/null
nmcli connection delete id "$NAME" 2>/dev/null
grep -q "interface-name:$DEV;" /etc/NetworkManager/conf.d/90-craftbox.conf || \
  sed -i "s/^unmanaged-devices=/unmanaged-devices=interface-name:$DEV;/" /etc/NetworkManager/conf.d/90-craftbox.conf
nmcli general reload conf
nmcli device set "$DEV" managed no 2>/dev/null
install -m 600 "$STATE/pre-wifi-netplan.yaml" /etc/netplan/00-installer-config.yaml
netplan generate
systemctl daemon-reload
networkctl reload
networkctl reconfigure "$DEV"
systemctl restart "netplan-wpa-$DEV.service"
sleep 20
ip -4 -br addr show "$DEV"
systemctl restart wg-quick@wg0
echo "=== $(date -Is) rollback done"
