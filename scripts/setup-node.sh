#!/usr/bin/env bash
# setup-node.sh — free-vpn ノード(VPS)の一度切りセットアップ.
#
#   sudo ./setup-node.sh <iface> <port> <subnet> <wan-iface>
#   sudo ./setup-node.sh wg0 51820 10.7.0.0/24 eth0
#
# WireGuard トンネルの出口として NAT します。Go エージェントはピア同期のみを
# 担当し、カーネル/iptables の設定はここで一度だけ行います。
set -euo pipefail

IFACE="${1:-wg0}"
PORT="${2:-51820}"
SUBNET="${3:-10.7.0.0/24}"
WAN="${4:-eth0}"

if [[ $EUID -ne 0 ]]; then
  echo "run as root (sudo)" >&2
  exit 1
fi

echo "[1/4] wireguard-tools"
if ! command -v wg >/dev/null 2>&1; then
  apt-get update -y
  apt-get install -y wireguard-tools
fi

echo "[2/4] ip_forward"
sysctl -w net.ipv4.ip_forward=1
grep -q '^net.ipv4.ip_forward=1' /etc/sysctl.conf || echo 'net.ipv4.ip_forward=1' >> /etc/sysctl.conf

echo "[3/4] nftables/iptables NAT for ${SUBNET} -> ${WAN}"
if command -v iptables >/dev/null 2>&1; then
  iptables -t nat -C POSTROUTING -s "${SUBNET}" -o "${WAN}" -j MASQUERADE 2>/dev/null || \
    iptables -t nat -A POSTROUTING -s "${SUBNET}" -o "${WAN}" -j MASQUERADE
  iptables -C FORWARD -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT 2>/dev/null || \
    iptables -A FORWARD -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT
  iptables -C FORWARD -i "${IFACE}" -j ACCEPT 2>/dev/null || \
    iptables -A FORWARD -i "${IFACE}" -j ACCEPT
fi

echo "[4/4] UDP ${PORT} firewall"
if command -v ufw >/dev/null 2>&1 && ufw status | grep -q active; then
  ufw allow "${PORT}/udp"
fi

cat <<EOF

setup complete.
  iface : ${IFACE}
  udp   : ${PORT}
  subnet: ${SUBNET} (gateway is the first usable host)
  wan   : ${WAN}

next: ./freevpn-node -config node.json -keygen, then register the printed
publicKey with the control plane's admin API, then run the agent.
EOF