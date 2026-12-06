# QUICKSTART — ローカルで一式を動かす

最小構成: 1台の制御サーバー + 1台のノード(同一Linuxマシンで可) + 1台のWindowsクライアント。
実運用では制御サーバーとノードを別ホストに分け、ノードはVPSに置きます。

## 0. 前提

- Go 1.27+
- ノード機: Linux + `wireguard-tools`(`wg`) と `iptables`
- クライアント機: Windows + **WireGuard for Windows**(https://www.wireguard.com/install/)

## 1. 制御サーバー(TLS は必須)

```powershell
# Windows で自己署名証明書を発行(運用時は Let's Encrypt 等の正式証明書を使う)
scripts\gen-cert.ps1 -Out cert
```

```powershell
go build -o freevpn-control ./cmd/control
# examples/control.json を編集:
#   listen    : 0.0.0.0:8443 など(TLS)
#   certFile/keyFile : 発行した証明書
#   dataFile  : 例 C:\freevpn-data\control.json
#   adminTokens : 推測できない長いランダム文字列(必須)
.\freevpn-control -config examples\control.json
```

## 2. ノード(制御サーバーに登録)

ノード機で:

```bash
# wg-tools と NAT
sudo scripts/setup-node.sh wg0 51820 10.7.0.0/24 eth0

go build -o freevpn-node ./cmd/node
./freevpn-node -config examples/node.json -keygen
# → {"name":"wg0","endpoint":"vpn.example.com:51820","publicKey":"...","subnet":"10.7.0.0/24", ...}
```

表示されたJSON(publicKey など)で制御サーバーにノード登録:

```powershell
curl.exe -k -X POST https://<control>:8443/v1/admin/nodes -H "Authorization: Bearer <adminToken>" -H "Content-Type: application/json" -d '{\"name\":\"wg0\",\"endpoint\":\"vpn.example.com:51820\",\"publicKey\":\"<keygen出力>\",\"subnet\":\"10.7.0.0/24\",\"gateway\":\"10.7.0.1\",\"dns\":[\"10.7.0.1\"],\"port\":51820,\"token\":\"<ノード用の長いランダムトークン>\"}'
```

エージェントトークンは**登録時の1回だけ**必要な値です。`examples/node.json` の `token` に設定して起動:

```bash
./freevpn-node -config examples/node.json            # 通常運用
./freevpn-node -config examples/node.json -dry-run    # conf をレンダリングだけ(変更なし)
```

`-dry-run` は `wg` を叩かないため、ノードでなくても設定確認ができます。

## 3. Windows クライアント

```powershell
go build -o freevpn-client ./cmd/client
# examples/client.json:
#   controlUrl: https://<control>:8443
#   caCert    : 自己署名時は cert\ca.crt(gen-cert.ps1 が出力)
#   token     : アカウント発行で受け取ったトークン(一度だけ表示されます)
#   node      : "wg0"
#   keyFile   : %APPDATA%\FreeVPN\wg0.key (0600)
.\freevpn-client -config examples\client.json connect
.\freevpn-client -config examples\client.json status
.\freevpn-client -config examples\client.json usage
.\freevpn-client -config examples\client.json disconnect
```

アカウント発行(無料):

```powershell
curl.exe -k -X POST https://<control>:8443/v1/account
# → {"accountId":"acct_...","token":"<一度だけ表示>","quotaBytes":...,"usedBytes":0}
```

## 4. 接続確認

```powershell
# クライアント機で
curl.exe https://api.ipify.org        # VPN前のIP
curl.exe https://check.torproject.org # Torではないが「あなたのIPは◯◯」

# WireGuard トンネル内からのIP(ノードの出口)に変わることを確認
```

## つまずきやすい点

| 症状 | 対処 |
|---|---|
| `installtunnelservice` が動かない | 管理者として実行。WireGuard for Windows のインストールが必要 |
| 接続できるが通信できない | ノードの `ip_forward` と MASQUERADE(`scripts/setup-node.sh`)、UDP 51820 の開放を確認 |
| 403/トークンエラー | トークンは発行時のみ表示。再発行は管理APIから |
| クライアント鍵をなくした | `disconnect` → keyFile を削除 → `connect` で新規鍵(旧束縛は管理画面で失踏) |