# Cloudflare デプロイ(制御プレーン)

**役割分担**: Cloudflare がホストできるのは **制御プレーン(HTTPS のみ)** です。
**VPNノード(WireGuard UDP 51820 + NAT + root) は Cloudflare では動かせません**(後述)。
ノードは VPS にデプロイしてください(`scripts/deploy-vps.sh`)。

## なぜノードは Cloudflare に載せられないか(公式根拠)

- Cloudflare Containers は Docker イメージ・フルLinux・Docker-in-Docker・iptables をサポート(GA: 2026年4月)
- ただし **一般利用者のContainerへは HTTP(Worker経由) しか届かない**
  (公式FAQ: "end users cannot make non-HTTP TCP or UDP requests to a Container")
- Workers の inbound TCP はパブリックベータで、到達にも **Spectrum**(エンタープライズ)が必要
- Workers に **inbound UDP のAPIは無い**
- WireGuard は「公開UDPポートへの到達」が前提なので、エッジ経由では成立しない

## 前提

- Cloudflare アカウント(Workers 有料プラン ~$5/月、Containers は追加課金)
- `npx wrangler` と Docker(ローカル)
- ドメインを Cloudflare に委譲(DNS/TLSはエッジが担う)

## 手順

### 1. オリジンCA証明書(エッジ→コンテナの区間もTLSにする)

Cloudflare Dashboard → SSL/TLS → Origin Server:
`free-vpn origin CA` 証明書を発行し、`ca.crt`(=CloudflareのCA)と
`origin.pem`/`origin.key` をコンテナにマウントします。
`/etc/freevpn/control.json`:

```json
{
  "listen": "0.0.0.0:8443",
  "certFile": "/etc/freevpn/tls/origin.pem",
  "keyFile": "/etc/freevpn/tls/origin.key",
  "dataFile": "/data/store/control.json",
  "adminTokens": ["<long random admin token>"]
}
```

SSL/TLS モードは **Full (strict)** にします。

### 2. 永続化(重要)

Cloudflare Containers の**ディスクは全て ephemeral**(公式FAQ)。インスタンスが
sleep/移動するとストアが消えます。選択肢:

| 方式 | 説明 | 推奨 |
|---|---|---|
| **R2 FUSE マウント** | 公式にR2 FUSEマウント例あり。`/data` をR2バケットにマウント。JSONストアはそのまま動く(単一writer前提) | 現状のMVPではこれ |
| スナップショット | `durable_object` のスナップショットで復元 | 補助 |
| Durable Object SQLite | コンテナからDOのSQLiteを使うにはストア層の書き換えが必要 | 次のマイルストーン |

単一インスタンス固定(`schedulingPolicy: durable_object` + 固定名)で、
複数writerによるJSON競合は回避します。

### 3. デプロイ

```bash
cd deploy/cloudflare
npx wrangler deploy
# Worker のルート: https://<your-domain>/v1/...
npx wrangler tail            # ログ
```

### 4. 検証

```bash
curl https://<your-domain>/healthz
curl -X POST https://<your-domain>/v1/account
```

## ノード(VPS)

`scripts/deploy-vps.sh <CONTROL_URL=https://<your-domain>> <name> <token> 51820 10.7.0.0/24 eth0`
をそのまま使います(`controlUrl` に Cloudflare のドメインを指定)。

## コストの目安(2026-12時点・公式料金ページ要確認)

- Workers 有料: $5/月〜
- Containers: 追加(vCPU/メモリ/実行時間)
- R2: 保存量+読み書き
- ドメイン: 年額(Cloudflare Registar なら原価)

## 次のマイルストーン

1. Durable Object SQLite へのストア移行(Cloudflareネイティブ永続化)
2. Worker側でのレート制限/WAF(アカウント作成の濫用対策)
3. ノードの自動プロビジョニング(VPSのAPI連携)