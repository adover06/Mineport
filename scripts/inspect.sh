#!/usr/bin/env bash
# Read-only hardware/network survey for a CraftBox host. Changes nothing.
set -u

section() { printf '\n== %s\n' "$1"; }
have() { command -v "$1" >/dev/null 2>&1; }

section os
. /etc/os-release && echo "$PRETTY_NAME"
uname -r -m
hostname

section hardware
nproc
free -h | head -2
df -h /
lsblk -d -o NAME,SIZE,MODEL

section interfaces
ip -br link
ip -br addr
ip route
for d in /sys/class/net/*; do
  n=$(basename "$d")
  drv=$(basename "$(readlink "$d/device/driver" 2>/dev/null)" 2>/dev/null)
  wl=n; [ -d "$d/wireless" ] && wl=y
  echo "$n driver=${drv:-none} mac=$(cat "$d/address") wireless=$wl"
done
have lspci && lspci -nn | grep -iE 'net|ether|wireless'

section network-stack
for u in NetworkManager systemd-networkd wpa_supplicant avahi-daemon docker ufw nftables; do
  printf '%s: %s\n' "$u" "$(systemctl is-active "$u" 2>/dev/null)"
done
have nmcli && { nmcli general; nmcli device; }
have networkctl && networkctl list

section wifi
if have iw; then
  iw list | sed -n '/Supported interface modes/,/Band 1/p;/valid interface combinations/,/^$/p'
else
  echo "iw not installed"
fi

section tools
for c in docker nmcli iw nft avahi-daemon dnsmasq; do
  printf '%s: %s\n' "$c" "$(command -v "$c" || echo missing)"
done
have docker && { docker --version; docker compose version; }
