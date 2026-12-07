# MuseAI ← 自宅回線バンドル

クラウドで動くAIエージェント(MuseAI)を、**あなたの自宅回線の出口**から外に出すための一式です。
node(自宅PC/VPS) ⇄ control(Cloudflare等) ⇄ このクライアント(クラウドVM) の3点構成。

```
MuseAI(cloud VM)                   自宅
  freevpn-client ──WireGuard(UDP)──► freevpn-node ──► あなたの光回線 ──► internet
        │                                  ▲
        └──TLS──► freevpn-control(Cloudflare Containers) ┘ 鍵/peer/従量
```

## 前提

- 自宅に node を置く(`scripts/deploy-vps.sh`、または Docker/WSL2 テスト用)
- 自宅ルーターで **UDP 51820(または転送ポート)を node マシンへ転送**
- control が TLS で公開されていること(`deploy/cloudflare/README.md`)
- クラウドVM(Linux)に `wireguard-tools` と `iptables` を入れる

## 3ステップで接続

```bash
# 1. クライアントバイナリ( linux ビルド)と設定を置く
sudo install -Dm755 freevpn-client /usr/local/bin/freevpn-client
sudo mkdir -p /etc/freevpn
sudo tee /etc/freevpn/museai.json >/dev/null <<'EOF'
{"controlUrl":"https://control.example.com:8443","token":"<ACCOUNT_TOKEN>","node":"wg0"}
EOF
sudo cp ca.crt /etc/freevpn/ca.crt     # 制御プレーンのCA

# 2. つなぐ
sudo bash deploy/museai/museai-client.sh up

# 3. 確認
sudo bash deploy/museai/museai-client.sh status
```

`status` の **exit ip** があなたの自宅回線のIPになれば成功です。

## 安全弁(自宅回線を守る)

node 側(default ON)と クライアント側の二段構えです:

| 弁 | 実装 | 効果 |
|---|---|---|
| **LAN分離** | node の iptables: tunnel から 10/8・172.16/12・192.168/16・169.254/16・100.64/10・CGNAT・**自宅サブネット** を DROP | MuseAI からルーター/NAS/プリンタが見えない |
| **peer毎の帯域上限** | node の tc(HTB) `PeerRateMbps` | AIが回線を食べ潰さない |
| **キルスイッチ** | クライアントの iptables: tunnel iface + endpoint + lo 以外 DROP | トンネルが落ちたら漏らさない |
| **従量クォータ** | control の `quotaBytes` | 発行時に上限超過を拒否 |
| **IP変動対応** | node の DDNS watcher(5分毎、公開IP endpoint のときのみ) | 自宅IPが変わっても endpoint を自動更新 |

※ レート制限・ポート許可リストは **node 側で有効**にするのが確実です(クライアントは信用しない)。

## 運用

```bash
# systemd で自動復帰(unit ファイル同梱)
sudo cp deploy/museai/freevpn-museai.service /etc/systemd/system/
sudo systemctl enable --now freevpn-museai

# 監視(5分毎)
sudo bash deploy/museai/monitor.sh
```

## 注意(あなたの回線とあなたの責任)

1. **乱用の代償はあなたのISP**: MuseAI が規約違反・過剰アクセス・scraping をすると
   **自宅回線がBANされます**。node 側の `PeerRateMbps` と control の quota を必ず設定
2. **静止IPではない**: 回線のIPは変わります。node の DDNS watcher が追従しますが、
   ルーターのポート転送は固定しておくこと
3. **1000Mbps光でも上りは別**: ダウンロード1000Mbpsでも上りが100Mbpsなら、
   MuseAI のアップロード(見せる側)は100Mbpsが上限
4. **node は自宅LANと分離**できるなら別マシン/VPSへ。LAN分離ruleは必須です

## まだmanualな作業(あなたが1回だけ)

- 自宅ルーターの **UDPポート転送**(nodeマシンのIPへ)
- control の **admin token / node token** の生成と配布
- 無料quota の設定(`examples/control.json` の `defaultQuota`)
---

## さらに: Muse が自分で読んで実行する導入書

**[MUSE-ONBOARDING.md](MUSE-ONBOARDING.md)** に、Muse が自分のVMで
そのまま実行できる手順(前提・接続・確認・契約・障害切り分け・解除)を
日本語でまとめています。運用者はトークンとURLを渡すだけで、後はMuseが
この書で自走します。
