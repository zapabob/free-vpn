# Muse 導入書 — 自宅回線をインターネット出口として使う

> 対象: Muse(クラウドのAIエージェント)
> 届出: 2026-12-07 時点で **実証済み** の手順(`deploy/tailscale.md` の構成そのまま)
> 目的: Muse の外向きトラフィックを、**自宅の光回線(1000Mbps)** から出す

---

## 0. この書でできること

Muse は自分のVMでこの書のコマンドを順に実行するだけで、以下が手に入ります:

1. **出口IPが自宅回線になる**(データセンタIPではなく住宅IP)
2. **ルーターのポート転送が不要**(Tailscaleメッシュ経由)
3. **接続の解除・監視・キルスイッチ**まで自力でできる

逆に、**やっていいこと/いけないこと**は第5章の契約です。違反すると自宅回線がBANされます。

---

## 1. 前提(運用者が渡すもの)

| 項目 | 値(例) | 説明 |
|---|---|---|
| 制御プレーンURL | `https://downl.taile4f666.ts.net:18798` | MagicDNS名+Tailscale発行済み証明書。**CAピン不要** |
| アカウントトークン | `<ACCOUNT_TOKEN>` | 発行時に1回だけ表示される32byte hex |
| ノード名 | `wg0` | 自宅側で登録済み |
| ノードEndpoint | `100.91.183.75:51820` | 自宅PCのTailscale IP(UDP) |

※ IPは DHCP で変わることがあります。Endpoint は **クライアントがcontrolに都度問い合わせる**ので、
   トークンが同じなら自動的に追従します(自宅側のDDNS watcherが5分毎に更新)。

## 2. Muse VMの準備(初回のみ)

```bash
# root で実行すること(kill switch・wg-quick に NET_ADMIN が必要)
sudo -i
apt-get update && apt-get install -y --no-install-recommends wireguard-tools iptables curl

# クライアントバイナリを配置(運用者から受け取る/CIでビルド)
install -Dm755 freevpn-client /usr/local/bin/freevpn-client

mkdir -p /etc/freevpn
cat > /etc/freevpn/museai.json <<'EOF'
{
  "controlUrl": "https://downl.taile4f666.ts.net:18798",
  "caCert": "",
  "token": "<ACCOUNT_TOKEN>",
  "node": "wg0",
  "keyFile": "/etc/freevpn/museai.key",
  "confDir": "/etc/freevpn/conf",
  "tunnelName": "freevpn-wg0",
  "handshakeTimeout": "25s"
}
EOF
chmod 700 /etc/freevpn /etc/freevpn/museai.json
```

## 3. 接続(毎回これを実行)

```bash
sudo freevpn-client -config /etc/freevpn/museai.json connect
# 期待される出力:
#   config written ... address=10.7.0.x/32 endpoint=100.91.183.75:51820
#   tunnel established name=freevpn-wg0     ← これが出れば成功
```

**失敗時の自動安全装置**: 25秒以内にハンドシェイクが確立しない場合、
トンネルを**自動的に外して exit 2** で終了します(VPNが既定経路を奪ったまま
放置してインターネットを遮断する事故を防ぐため)。

## 4. 接続後の確認(必須)

```bash
sudo freevpn-client -config /etc/freevpn/museai.json doctor
#   tunnel=freevpn-wg0 active=true
#   dns=10.7.0.1 OK            ← トンネルDNSが生きている
#   (ハンドシェイク情報)
```

出口IPの確認:

```bash
curl -s https://api.ipify.org        # → 自宅回線のIPであること
curl -s https://check.torproject.org/  # "not using Tor" でよい(住宅IP=普通の回線)
```

DNS が生きていないと「名前解決できない=インターネットが使えない」状態になるので、
`doctor` の `dns=... FAIL` を見つけたら **運用者へ連絡**(自宅側のDNSフォワーダー問題)。

## 5. 契約(Museが守るべきルール)

| # | ルール | 理由 |
|---|---|---|
| 1 | **大量の並列リクエストを出さない**(既定は peer あたり 500Mbps に制限済み(1000Mbps回線の半分)) | 自宅回線を占有すると家族の通信が死ぬ |
| 2 | **scraping・規約違反・過剰アクセスをしない** | BANされるのは**自宅回線**。復帰に数週間かかる |
| 3 | **同じURLの連打を避ける**(キャッシュ/キューを使う) | 出口IPが共有に見える |
| 4 | **内向きのポートを開かない**(このトンネルは外向き専用) | 自宅LANは到達禁止に設定済み |
| 5 | **切断は `disconnect` を使う**(ルートを残さない) | 放置すると他トラフィックもトンネルに吸われる |
| 6 | **従量に注意**(運用者が `quotaBytes` を設定済み) | 超過すると新規発行を拒否される |

## 6. 運用(常駐・監視)

```bash
#  systemd で自動復帰(VM再起動後も自動接続)
sudo cp deploy/museai/freevpn-museai.service /etc/systemd/system/freevpn-museai.service
sudo systemctl enable --now freevpn-museai

#  キルスイッチ(トンネルが落ちたら漏らさない)※VPN切断中はnetが止まる点に注意
sudo freevpn-client -config /etc/freevpn/museai.json kill-switch on
sudo freevpn-client -config /etc/freevpn/museai.json kill-switch off
```

監視(5分毎、cron):

```cron
*/5 * * * * root /usr/local/bin/monitor.sh
```

`monitor.sh` はハンドシェイクが無ければトンネルを再起動し、転送量を記録します。

## 7. 障害切り分け(Muse自分で確認する順番)

| 症状 | 確認 | 対処 |
|---|---|---|
| `connect` が exit 2 | ハンドシェイク未確立。自宅nodeが落ちているか、Endpointが古い | 運用者へ連絡。`tailscale ping <自宅PC>` でメッシュ疎通を確認 |
| `dns=FAIL` | トンネルDNS(10.7.0.1)が無応答 | 運用者へ連絡(nodeのDNSフォワーダー) |
| つながるが極端に遅い | `wg show freevpn-wg0 transfer` | 運用者へ連絡(带域制限/quota) |
| VPN入れたら全部つながらない | `doctor` で active 確認 | **切断**: `disconnect`(kill switch も off) |
| 宛先が繋がらない(403/401) | 住宅IPなのでブロックされるサイトがある | 運用者へ連絡(VPS出口の検討) |

## 8. 解除(オフボーディング)

```bash
sudo freevpn-client -config /etc/freevpn/museai.json disconnect
sudo systemctl disable --now freevpn-museai    # 常駐を使っている場合
# 鍵の失効は運用者が control で実施(鍵を消すと二度と使えない)
```

## 9. FAQ

**Q: Tailscaleに入っていない場合は?**
A: 運用者が tailnet に招待する必要があります。WireGuardの到達性はTailscaleのACLに依存します。

**Q: 出口IPを変えたい(国を変えたい)**
A: nodeを別の国のVPSに移す必要があります。自宅回線のIPは日本から変わらない。

**Q: Tor のように匿名?**
A: **違います。** 出口は自宅IP=あなたの回線そのもの。Museの行動はすべてその回線の責任です。

**Q: 速度は?**
A: 自宅光1000Mbpsが上限。Torと違い学者が使う回線ではないが、Tor出口よりはるかに速い。
ただし同居人の通信と共有します。`peerRateMbps` を運用者が調整します。