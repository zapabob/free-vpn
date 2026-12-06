#!/usr/bin/env bash
# deploy-vps.sh — VPS ノードのワンショットデプロイメント.
#
#   sudo ./deploy-vps.sh <CONTROL_URL> <NODE_NAME> <NODE_TOKEN> <UDP_PORT> <SUBNET> <WAN_IFACE>
#   sudo ./deploy-vps.sh https://control.example.com:8443 tokyo-1 'e2e-node-...' 51820 10.7.0.0/24 eth0
#
# 1. wireguard-tools / NAT / ip_forward を設定
# 2. freevpn-node をビルド(または /usr/local/bin に配置済みならそれを使用)
# 3. ノード鍵を生成し、-keygen 出力を表示(制御プレーンへの登録は一度だけ)
# 4. systemd サービスとして常駐
set -euo pipefail

CONTROL_URL="${1:?control url (https://host:8443)}"
NODE_NAME="${2:?node name}"
NODE_TOKEN="${3:?node agent token}"
UDP_PORT="${4:-51820}"
SUBNET="${5:-10.7.0.0/24}"
WAN="${6:-eth0}"
ENDPOINT="${7:-}"   # public host:port clients dial (NAT VPS では転送ポート!)
GATEWAY="${SUBNET%.*}.1"
INSTALL_DIR=/usr/local/bin
DATA_DIR=/etc/freevpn
SRC_DIR="${SRC_DIR:-/opt/free-vpn}"

if [[ $EUID -ne 0 ]]; then
  echo "run as root (sudo)" >&2
  exit 1
fi

echo "[1/6] packages"
if command -v apk >/dev/null 2>&1; then
  # Alpine(Mikr.us FROG 等)。注意: Alpine 本家リポジトリに wireguard-go は無い。
  # 実行時にカーネルモジュールが使えない場合は freevpn-node が wireguard-go を
  # 探してフォールバックする(無ければ /usr/local/bin/wireguard-go を自前配置)。
  apk add --no-cache wireguard-tools iptables iproute2 curl ca-certificates openrc
  apk add --no-cache wireguard-go 2>/dev/null || \
    echo "  (wireguard-go package not available on this distro; kernel module or a manual wireguard-go will be used)"
  GO_PKG="go"
elif command -v apt-get >/dev/null 2>&1; then
  apt-get update -y
  apt-get install -y --no-install-recommends wireguard-tools wireguard-go iptables iproute2 curl ca-certificates
  GO_PKG="golang-go"
else
  echo "unsupported package manager (need apk or apt)" >&2
  exit 1
fi
if [[ -d "$SRC_DIR" ]]; then
  if command -v go >/dev/null 2>&1; then :; else
    (command -v apk >/dev/null 2>&1 && apk add --no-cache go) || \
    apt-get install -y --no-install-recommends "$GO_PKG" || true
  fi
fi

echo "[2/6] kernel + NAT"
sysctl -w net.ipv4.ip_forward=1 2>/dev/null || echo "  (sysctl skipped: unprivileged container)"
grep -q '^net.ipv4.ip_forward=1' /etc/sysctl.conf 2>/dev/null || echo 'net.ipv4.ip_forward=1' >> /etc/sysctl.conf 2>/dev/null || true
iptables -t nat -C POSTROUTING -s "$SUBNET" -o "$WAN" -j MASQUERADE 2>/dev/null || \
  iptables -t nat -A POSTROUTING -s "$SUBNET" -o "$WAN" -j MASQUERADE 2>/dev/null || \
  echo "  (iptables NAT skipped; check the container's capabilities)"
iptables -C FORWARD -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT 2>/dev/null || \
  iptables -A FORWARD -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT 2>/dev/null || true
if command -v netfilter-persistent >/dev/null 2>&1; then
  netfilter-persistent save
elif [[ -d /etc/iptables ]]; then
  iptables-save > /etc/iptables/rules-save 2>/dev/null || true
fi

echo "[3/6] binary"
if [[ -d "$SRC_DIR" ]]; then
  (cd "$SRC_DIR" && go build -o "$INSTALL_DIR/freevpn-node" ./cmd/node)
elif [[ ! -x "$INSTALL_DIR/freevpn-node" ]]; then
  echo "no source at $SRC_DIR and no binary at $INSTALL_DIR/freevpn-node" >&2
  exit 1
fi

echo "[4/6] node config + key"
mkdir -p "$DATA_DIR"
chmod 700 "$DATA_DIR"
cat > "$DATA_DIR/node.json" <<EOF
{
  "controlUrl": "$CONTROL_URL",
  "caCert": "$DATA_DIR/ca.crt",
  "name": "$NODE_NAME",
  "token": "$NODE_TOKEN",
  "keyFile": "$DATA_DIR/node.key",
  "port": $UDP_PORT,
  "endpoint": "$(curl -s -4 --max-time 10 https://api.ipify.org || hostname -I | awk '{print $1}'):$UDP_PORT",
  "subnet": "$SUBNET",
  "gateway": "$GATEWAY",
  "interval": "20s"
}
EOF
if [[ ! -f "$DATA_DIR/ca.crt" ]]; then
  echo "!! $DATA_DIR/ca.crt に制御プレーンのCA証明書を置いてから再実行してください" >&2
fi

# endpoint: 明示引数が無い場合は自動検出するが、NAT VPS(共有IPv4+ポート転送)では
# 自動検出値は「コンテナ自身の出口IP」になり誤り。転送アドレスを第7引数で渡すこと。
if [[ -z "$ENDPOINT" ]]; then
  DETECTED="$(curl -s -4 --max-time 10 https://api.ipify.org 2>/dev/null || true)"
  if [[ -n "$DETECTED" ]]; then
    ENDPOINT="$DETECTED:$UDP_PORT"
    echo "  !! endpoint を自動検出しました($ENDPOINT)。NAT VPS の場合は"
    echo "     実際の転送アドレス(例: frog01.mikr.us:20123:51820)で登録し直してください" >&2
  else
    echo "  !! endpoint を自動検出できません。第7引数に host:port を渡してください" >&2
  fi
fi

if [[ ! -f "$DATA_DIR/node.key" ]]; then
  echo "[5/6] node keygen(制御プレーンへの登録は一度だけ):"
  "$INSTALL_DIR/freevpn-node" -config "$DATA_DIR/node.json" -keygen
else
  echo "[5/6] node key exists"
fi

echo "[6/6] service"
if command -v systemctl >/dev/null 2>&1; then
  cat > /etc/systemd/system/freevpn-node.service <<EOF
[Unit]
Description=free-vpn node agent ($NODE_NAME)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=$INSTALL_DIR/freevpn-node -config $DATA_DIR/node.json
Restart=always
RestartSec=5
AmbientCapabilities=CAP_NET_ADMIN CAP_NET_RAW
NoNewPrivileges=false

[Install]
WantedBy=multi-user.target
EOF
  systemctl daemon-reload
  systemctl enable --now freevpn-node
  systemctl status freevpn-node --no-pager | head -5 || true
elif [[ -x /sbin/openrc-run ]]; then
  cat > /etc/init.d/freevpn-node <<EOF
#!/sbin/openrc-run
command="$INSTALL_DIR/freevpn-node"
command_args="-config $DATA_DIR/node.json"
command_background=true
pidfile="/run/freevpn-node.pid"
depend() { need net; after firewall; }
EOF
  chmod +x /etc/init.d/freevpn-node
  rc-update add freevpn-node default 2>/dev/null || true
  rc-service freevpn-node start || true
else
  echo "no systemd/openrc found; start manually:" >&2
  echo "  $INSTALL_DIR/freevpn-node -config $DATA_DIR/node.json" >&2
fi

cat <<EOF

deploy complete.
  control   : $CONTROL_URL
  node      : $NODE_NAME
  endpoint  : $(grep -o '"endpoint":"[^"]*' "$DATA_DIR/node.json" | cut -d'"' -f4)
  subnet    : $SUBNET (gateway $GATEWAY)

next:
  1. -keygen 出力の publicKey で制御プレーンにノード登録(admin API)
  2. サービスを再起動: systemctl restart freevpn-node
  3. 出口IP検証: ./scripts/verify-exit.ps1 -NodeEndpoint "$(grep -o '"endpoint":"[^"]*' "$DATA_DIR/node.json" | cut -d'"' -f4)"
EOF