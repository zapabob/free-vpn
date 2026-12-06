#!/usr/bin/env bash
# run-e2e.sh — Docker による end-to-end 実トンネル検証(制御+ノード+クライアント)
#
#   ./run-e2e.sh          # 一式起動→トンネル確立→転送量確認→片付け
#
# ノードもクライアントも同一ホストのDockerコンテナで動かすため、出口IPは
# ホストのIPのまま(= 差し替わりません)。トンネルの実挙動・wg互換・NAT・
# 使用量レポートの検証が目的です。出口IPの変化はVPSノードで確認してください。
set -euo pipefail

cd "$(dirname "$0")/.."

WORK="$(mktemp -d)"
trap 'docker rm -f fvpn-control fvpn-node fvpn-client 2>/dev/null || true; docker network rm fvpn 2>/dev/null || true; rm -rf "$WORK"' EXIT

echo "[1/8] linux binaries"
GOOS=linux GOARCH=amd64 go build -o e2e/freevpn-control-linux ./cmd/control
GOOS=linux GOARCH=amd64 go build -o e2e/freevpn-node-linux     ./cmd/node
GOOS=linux GOARCH=amd64 go build -o e2e/freevpn-client-linux   ./cmd/client

echo "[2/8] image"
docker build -q -t freevpn-e2e e2e

echo "[3/8] network + certs(openssl)"
docker network create --subnet 10.99.0.0/24 fvpn >/dev/null
docker run --rm -v "$WORK:/data" freevpn-e2e /bin/bash -c "
  set -e; cd /data
  openssl req -x509 -newkey rsa:2048 -days 2 -nodes -keyout ca.key -out ca.crt -subj '/CN=free-vpn-e2e-ca' 2>/dev/null
  openssl req -newkey rsa:2048 -nodes -keyout server.key -out server.csr -subj '/CN=control' 2>/dev/null
  printf 'subjectAltName=DNS:control,DNS:localhost,IP:127.0.0.1\nextendedKeyUsage=serverAuth\n' > san.txt
  openssl x509 -req -in server.csr -CA ca.crt -CAkey ca.key -CAcreateserial -out server.crt -days 2 -extfile san.txt 2>/dev/null
"
ADMIN_TOKEN="e2e-admin-$(openssl rand -hex 12)"
NODE_TOKEN="e2e-node-$(openssl rand -hex 12)"
cat > "$WORK/control.json" <<EOF
{"listen":"0.0.0.0:8443","certFile":"/data/server.crt","keyFile":"/data/server.key",
 "dataFile":"/data/store/control.json","adminTokens":["$ADMIN_TOKEN"]}
EOF
mkdir -p "$WORK/store"

echo "[4/8] control plane"
docker run -d --name fvpn-control --network fvpn --network-alias control --ip 10.99.0.10 \
  -p 18443:8443 -v "$WORK:/data" freevpn-e2e /usr/local/bin/freevpn-control -config /data/control.json >/dev/null
sleep 2
curl -sS --cacert "$WORK/ca.crt" https://localhost:18443/healthz; echo

echo "[5/8] node keygen + registration"
cat > "$WORK/node.json" <<EOF
{"controlUrl":"https://control:8443","caCert":"/data/ca.crt","name":"wg0",
 "token":"$NODE_TOKEN","keyFile":"/data/node.key","port":51820,
 "endpoint":"10.99.0.20:51820","subnet":"10.7.0.0/24","gateway":"10.7.0.1","interval":"20s"}
EOF
docker run --rm --network fvpn --ip 10.99.0.20 -v "$WORK:/data" freevpn-e2e \
  /usr/local/bin/freevpn-node -config /data/node.json -keygen > "$WORK/keygen.json"
NODE_PUB=$(grep -o '"publicKey": "[^"]*' "$WORK/keygen.json" | cut -d'"' -f4)
# 互換性チェック: 本物の wg pubkey と一致するか
WG_PUB=$(docker run --rm -v "$WORK:/data" freevpn-e2e /bin/bash -c "tail -1 /data/node.key | tr -d '\n' | wg pubkey")
echo "  keygen=$NODE_PUB"
echo "  wg pubkey=$WG_PUB"
[ "$NODE_PUB" = "$WG_PUB" ] && echo "  => MATCH (WireGuard compatible)" || { echo "  => MISMATCH"; exit 1; }

curl -sS --cacert "$WORK/ca.crt" -X POST https://localhost:18443/v1/admin/nodes \
  -H "Authorization: Bearer $ADMIN_TOKEN" -H "Content-Type: application/json" -d "{
  \"name\":\"wg0\",\"endpoint\":\"10.99.0.20:51820\",\"publicKey\":\"$NODE_PUB\",
  \"subnet\":\"10.7.0.0/24\",\"gateway\":\"10.7.0.1\",\"dns\":[\"10.7.0.1\"],
  \"port\":51820,\"token\":\"$NODE_TOKEN\"}"; echo

echo "[6/8] account + client registration"
ACCOUNT=$(curl -sS --cacert "$WORK/ca.crt" -X POST https://localhost:18443/v1/account)
TOKEN=$(echo "$ACCOUNT" | grep -o '"token":"[^"]*' | cut -d'"' -f4)
cat > "$WORK/client.json" <<EOF
{"controlUrl":"https://control:8443","caCert":"/data/ca.crt","token":"$TOKEN",
 "node":"wg0","keyFile":"/data/client.key","confDir":"/data/conf"}
EOF
docker run --rm --network fvpn -v "$WORK:/data" freevpn-e2e \
  /usr/local/bin/freevpn-client -config /data/client.json connect 2>&1 | grep -E 'config written|error' || true

echo "[7/8] node agent + tunnel up + traffic"
docker run -d --name fvpn-node --network fvpn --ip 10.99.0.20 --privileged \
  --sysctl net.ipv4.ip_forward=1 -v "$WORK:/data" freevpn-e2e /bin/bash -c "
  iptables -t nat -A POSTROUTING -s 10.7.0.0/24 -o eth0 -j MASQUERADE
  iptables -A FORWARD -i wg0 -j ACCEPT
  /usr/local/bin/freevpn-node -config /data/node.json" >/dev/null
sleep 5
docker run -d --name fvpn-client --network fvpn --ip 10.99.0.30 --privileged \
  -v "$WORK:/data" freevpn-e2e /bin/bash -c "
  mkdir -p /etc/wireguard && grep -v '^DNS' /data/conf/freevpn-wg0.conf > /etc/wireguard/wg0.conf
  wg-quick up wg0 && sleep infinity" >/dev/null
sleep 5
echo "  handshake: $(docker exec fvpn-client wg show | grep 'latest handshake' || echo NONE)"
echo "  transfer (node): $(docker exec fvpn-node wg show wg0 transfer | tr '\n' ' ')"
echo "  exit IP inside tunnel: $(docker exec fvpn-client curl -s -4 --max-time 20 https://ifconfig.me)"

echo "[8/8] usage reported to the control plane"
sleep 3
curl -sS --cacert "$WORK/ca.crt" -H "Authorization: Bearer $TOKEN" \
  https://localhost:18443/v1/account/usage; echo
echo "e2e done"