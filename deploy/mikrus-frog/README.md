# Node VPS = Mikr.us FROG(無料枠・2026-12時点の公式情報)

**選定理由**(公式ページ検証済み): 0 PLN/年・root あり・Alpine・**出方向ポートに 51820(WireGuard) が
明示許可**・共有IPv4に **UDP/TCP ポート3本を自由に転送可能**・LXC(非特権)なのでカーネルモジュールは
使えず **wireguard-go(ユーザスペース)フォールバック**を使用します。

| 項目 | 公式情報(wiki.mikr.us/frog ほか) |
|---|---|
| 料金 | 0 zł/年。**初回激活のために最小5złの一度きりの本人確認振込** |
| 資源 | 256MB RAM / 3GB ディスク |
| OS | Alpine Linux のみ(変更不可) |
| ネット | 専有IPv6 + **共有IPv4(SSH用1本 + 自由に使えるUDP/TCP 3本)** |
| 場所 | フィンランド(ヘルシンキ・Hetzner)・1Gbps共有 |
| 禁止/制限 | ゲーム/音声サーバー禁止、**ポートスキャンで即BAN**、P2P禁止、LXC非特権(カーネル/モジュール/swap不可) |
| その他 | **3か月ログインがないとサーバー削除**。NodeはMikrus有料プラン(2.1=1GB, 75zł/年)に後で upgrade 可 |

> ⚠️ 私(エージェント)はアカウント作成と5złの振込を実行できません。**激活はあなたが行う必要があります**。
> 以降の手順は、激活・SSH ができた状態を前提とした「つなぎ」の手順です。

## 0. 激活(あなたの作業)

1. https://frog.mikr.us/ で激活(最小5złの一度きりの振込)
2. ウェルカムメールの **SSH ログイン情報** を確認
3. SSP ポータル(https://ssp.mikr.us/)でrootパスワード再設定が可能

## 1. ポート転送(UDP 51820 → コンテナ)

FROG は共有IPv4のポート3本を自由に割り当てられます(例: 201xx/301xx/401xx)。
**UDP の1本を 51820 に転送**するよう SSP/サポートに設定してください。

- クライアントが接続する endpoint = `frog01.mikr.us:<割当UDPポート>`
- 出方向は 80/443/53/**51820**/… のみ許可。名前解決に **UDP 53 を使うDNS**は許可 ✔

## 2. ノードデプロイ(Alpine)

```bash
# ---- VPS 上(SSH) ----
apk add --no-cache wireguard-tools wireguard-go iptables iproute2 curl ca-certificates

# ソースを持っていく(rsync でも可)
scp -r <このPC>:/Users/downl/Desktop/free-vpn /root/free-vpn   # または git clone

cd /root/free-vpn
# CA 証明書を置く(制御プレーンの ca.crt)
mkdir -p /etc/freevpn && cp <制御のca.crt> /etc/freevpn/ca.crt

# デプロイ(Alpine なので systemd は無い → OpenRC サービスを別途作成)
SRC_DIR=/root/free-vpn ./scripts/deploy-vps.sh \
  https://<your-cloudflare-domain> tokyo-1 '<NODE_TOKEN>' 51820 10.7.0.0/24 eth0

# OpenRC サービス(systemd が無い環境)
cat > /etc/init.d/freevpn-node <<'EOF'
#!/sbin/openrc-run
command="/usr/local/bin/freevpn-node"
command_args="-config /etc/freevpn/node.json"
command_background=true
pidfile="/run/freevpn-node.pid"
depend() { need net; after firewall; }
EOF
chmod +x /etc/init.d/freevpn-node
rc-update add freevpn-node default
rc-service freevpn-node start
```

## 3. ノード登録と鍵互換性チェック(VPS 上)

```bash
/usr/local/bin/freevpn-node -config /etc/freevpn/node.json -keygen
# → publicKey を制御プレーンに登録(admin API)

# 互換性(ユーザスペースでも同じ鍵):
tail -1 /etc/freevpn/node.key | tr -d '\n' | wg pubkey
```

エージェントは `ip link add type wireguard` が失敗すると自動で `wireguard-go <iface>` を
起動します(LXC 非特権環境でのフォールバック)。

## 4. 出口IP検証(クライアント)

```powershell
# Windows クライアント( WireGuard for Windows が必要 )
.\freevpn-client.exe -config examples\client.json connect
.\verify-anon.ps1 -Samples 2 -TorCheck   # dualnic-bond 用。free-vpn では下記で判定:
curl.exe https://api.ipify.org             # VPN前
curl.exe -x <トンネル内> https://api.ipify.org   # VPN後(変化すれば成功)
```

**成功の判定**: VPN前のIP(日本)とVPN後のIP(**フィンランド・Hetzner のIP**)が異なれば、
出口IPの差し替わりが実証できます。DNS 漏れは `https://dnsleaktest.com` をトンネル経由で開いて確認。

## 5. 運用

| 項目 | 対応 |
|---|---|
| 3か月ログイン義務 | cron で月1回 `ssh` するか、SSHキー+自動ログインを設定 |
| 256MB 制約 | WireGuard + 軽量エージェントのみ。n8n 等は載せない |
| スキャン禁止 | 自分のノンネススキャンはしない(即BAN) |
| 停止/削除 | 不要になれば SSP から再インストールで初期化 |
| upgrade | 1GB 欲しければ Mikrus 2.1(75zł/年)へ移行(ポート転送も同じ仕組み) |

## 6. コスト(2026-12時点)

- FROG: 0 zł/年 + 一度きりの激活振込(最小5zł・本人確認目的)
- 制御プレーン: Cloudflare(Workers 有料 $5/月〜 + Containers + R2)

## 次の一手

- 激活後、SSH できる状態になったら `scripts/deploy-vps.sh` を実行 → 出口IP検証まで进めます
- それでもカーネル/iptables に制約が出る場合は、**Mikrus 2.1(有料1GB、WireGuard公式対応)** に
  移行すると同じ手順で確実に动きます