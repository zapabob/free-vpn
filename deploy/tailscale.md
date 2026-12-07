# Tailscale 経由の MUSEAI 構成(実証済み)

自宅回線をクラウドのAIエージェント(MuseAI)に貸す構成を、**Tailscale のメッシュ経由**で組む手順です。
ルーターのポート転送は不要、コントロールはテールネット内限定、ノードはTailscale IPに直接バインドします。

## 構成(2026-12-07 に実証)

```
MuseAI(cloud VM / テールネットpeer)                自宅PC(テールネットpeer)
  freevpn-client ── WireGuard(UDP) ──► 100.91.183.75:51820 ──► freevpn-node ──► 光回線 ──► internet
        │                                            ▲
        └── TLS(MagicDNS) ──► https://<magicdns>:18798 ┘  freevpn-control
```

| 要素 | 設定 | なぜ |
|---|---|---|
| コントロール | `tailscale cert <magicdns>` で発行した証明書を freevpn-control に使う | Tailscale の証明書は**公開 trusted**。CAピン不要。`listen` は `0.0.0.0:<port>` | 
| コントロールの公開範囲 | **Funnel は使わない**。テールネット内(MagicDNS)で直接到達 | 家族/個人の Tailscale には既に many services がぶら下がっている。パス衝突を避けるため専用ポートを選ぶ |
| ノードの endpoint | **Tailscale IP:51820**(`tailscale ip -4`) | UDP はメッシュ内を流れる。**ルーターのポート転送が不要**、自宅LANも晒さない |
| ノードのバインド | Docker なら `-p <tailscale-ip>:51820:51820/udp` | ホストのTailscale NICに直接バインド |
| クライアント | Linux(cloud VM)+ `CAP_NET_ADMIN` | `wg-quick up` に必要。`resolvconf` が無い場合DNS行は警告付きでドロップ(トンネルは成立) |

## 手順

### 1. 証明書(コントロール)

```powershell
tailscale cert --cert-file ts.crt --key-file ts.key <magicdns>
# control.json: listen=0.0.0.0:18798, certFile=ts.crt, keyFile=ts.key
.\freevpn-control.exe -config control.json
```

### 2. ノード(自宅)

```powershell
$tsip = tailscale ip -4      # 例 100.91.183.75
# node.json: controlUrl=https://<magicdns>:18798, caCert="" (Tailscale証明書はシステムCAでverify可),
#            endpoint=$tsip:51820, peerRateMbps=500
docker run -d --name ts-node --privileged --sysctl net.ipv4.ip_forward=1 `
  -p "$tsip`:51820:51820/udp" -v ./data:/data freevpn-node-image
```

`/v1/node/endpoint`(node token)で自宅IPが変わったら自動更新されます(DDNS watcher, 5分毎)。
ただし endpoint が Tailscale IP などの overlay アドレスの場合は watcher は無効です
(公開IPで上書きすると、ポート転送のない経路にクライアントが向いて 20 秒タイムアウトになります)。

### 3. クライアント(MuseAI側のcloud VM)

```bash
sudo apt-get install -y wireguard-tools iptables   # CAP_NET_ADMIN で実行
sudo freevpn-client -config museai.json connect
# museai.json: controlUrl=https://<magicdns>:18798, caCert="", node="wg0", handshakeTimeout="25s"
sudo freevpn-client -config museai.json doctor
sudo freevpn-client -config museai.json kill-switch on     # iptables キルスイッチ
```

### 4. 自動復帰

```bash
sudo cp deploy/museai/freevpn-museai.service /etc/systemd/system/
sudo systemctl enable --now freevpn-museai
```

## 実証結果(2026-12-07)

| 検証 | 結果 |
|---|---|
| コントロール(Tailscale MagicDNS + Tailscale証明書) | `healthz` OK、アカウント発行 OK(システムCAで検証) |
| ノードのUDP | `Get-NetUDPEndpoint 51820` → **LocalAddress=100.91.183.75**(Tailscale IP) |
| クライアント(from a privileged container) | `tunnel established` / `latest handshake: Now` / transfer カウンタ増加 |
| 出口IP | ノードが同一ホストのコンテナのため **host IP と同じ**(=VPS/別マシンに置けばその回線のIP) |
| safe egress | `tunnel peers isolated from private space iface=wg0 lan=10.99.0.0/24 rules=10` |
| 従量制限 | `peerRateMbps=500` でHTBクラス生成 |
| DNSフォワーダー | `tunnel dns forwarder listening addr=10.7.0.1:53` |
| Windows/Linux ビルド | 両OS `go build` PASS |

## 注意: テールネットの既存サービスと衝突しやすい

- 家庭のTailscaleは個人ハブ化していることが多い(`/v1`→MuseAI, `/llama`, `/line` …)。
  **free-vpn のコントロールは専用ポートを取る**。Funnelのroot(443)や `/v1` を触らない
- Funnel(公開)は不要。テールネット内だけで十分(Funnelにするとコントロールがインターネット公開になる)

## インシデント報告(この作業中に発生・一部復旧)

`tailscale funnel/serve` の設定を誤操作し、以下を変更してしまいました:

1. **root(443) の `/` ハンドラが `127.0.0.1:18799` を向くようになった**(元の値は不明。
   変更前は `tailscale funnel status` に root エントリは無く、443 は serve のパス群のみだった)
2. ポート **18799 の funnel が一度消えた** → `tailscale funnel --bg --https=18799 http://127.0.0.1:18799`
   で**復久済み**(`https://<magicdns>:18799/ → proxy http://127.0.0.1:18799` を確認)

**未復旧**: root(443) の `/` ハンドラ。元の値を私が知らないため、ご確認の上:

```bash
tailscale serve status --json     # 現在の全ハンドラ
# 元の "/" があれば、それを設定し直す(例:旧ハブのトップ):
# tailscale serve --bg https://<元のターゲット>
```

必要なら `tailscale serve status --json` の完全な出力を保存してから復旧すると安全です。