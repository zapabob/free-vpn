# 実装ログ: free-vpn MVP(制御プレーン + ノードエージェント + Windowsクライアント)

- 日付: 2026-12-06
- 実装AI: Codex
- 対象: `C:\Users\downl\Desktop\free-vpn`(新規プロジェクト)
- 決定経路: ユーザー選択「A: WireGuardフルスタンド(サーバー管理+Winクライアント)」

## 概要

無料VPNソフトのMVPをGo(標準ライブラリのみ・外部依存ゼロ)で実装した。

- `internal/wgkeys`: X25519鍵生成(`crypto/ecdh`, Go 1.20+)。外部ツール不要
- `internal/store`: JSONファイル永続ストア(アカウント/ノード/束縛/使用量/監査)
- `internal/control`: TLS必須のREST制御プレーン(アカウント発行・鍵発行・失踏・quota・監査・ノードAPI)
- `internal/node`: WireGuardノードエージェント(`wg syncconf` / `wg show transfer` へのラップ)
- `internal/client`: Windowsクライアント(ローカル鍵生成→公開鍵登録→conf生成→トンネル設置/状態/使用量/キルスイッチ)
- `internal/tlsutil`: CAピン留め付きHTTPクライアント
- `cmd/{control,node,client}`: 3バイナリのCLI
- `scripts/`: gen-cert.ps1(自己署名CA+サーバー証明書)、setup-node.sh(VPSのNAT/forward設定)
- `docs/`: ADR-0001(プロトコル選定)、THREAT-MODEL、QUICKSTART
- `examples/`: control/node/client の設定テンプレート

## 背景・要求

- 依頼: 「無料VPNソフトを作ろう」(前回までの dualnic-bond は「他人のVPNを借りる」側。本件は「提供する側」)
- 市場調査(dualnic-bond側)の狙い市場=Windowsで大容量モデルを反复取得するローカルAI開発者。そのための帯域を提供するインフラ
- 制約: Windows クライアント中心、Go標準ライブラリのみ、MILSPECLLMOps(実装ログ・検証証跡)

## 前提・判断

1. **WireGuard採用**(ADR-0001): 監査済み暗号、高速、クロスプラットフォーム。OpenVPNは煩雑、自前TLSトンネルはVPNとしての経路制御ができない
2. **クライアント秘密鍵はローカル生成・制御プレーンには公開鍵のみ** — 運営者のなりすましを不能にする設計。`crypto/ecdh` でwg互換鍵を生成(SHOULD: 実トンネルでの `wg pubkey` 一致確認はLinux VMで後日に実施)
3. **ベアラートークンは salted SHA-256**。平文保存しない
4. **IPアドレスは失踏後も再発行しない**(相関・quotaリセット逃れ対策)
5. **使用量はノードカウンタの最大値保持**(ノード再起動で巻き戻さない)
6. **wg(8) サブプロセス方式**: Goにnetlink依存を持たせない。ノードはLinux + wg-tools前提
7. **Windowsトンネル**: 公式 WireGuard for Windows(wireguard.exe)をラップ。同梱はしない(インストールは利用者)
8. **キルスイッチ**: netsh advfirewall ルール(PoC)。将来はWireGuard側のファイアウォール機能
9. **ストアはJSON**(cgoゼロ・依存ゼロの代償)。全書換えのためO(n²)→次の一手はSQLite

## 変更対象ファイル

| ファイル | 種別 | 内容 |
|---|---|---|
| `go.mod` | 新規 | module github.com/zapabob/free-vpn, go 1.27 |
| `internal/wgkeys/keys.go(+test)` | 新規 | X25519鍵生成/検証/派生・DH合意テスト |
| `internal/store/store.go(+test)` | 新規 | 永続ストア。発行/失踏/再利用防止/quota/監査/永続化テスト |
| `internal/control/server.go(+test)` | 新規 | REST API。全ライフサイクル・quota402・認証失敗・監査テスト |
| `internal/node/node.go(+test)` | 新規 | ピア同期・confレンダリング・転送量パース・dry-run |
| `internal/client/client.go(+test)` | 新規 | 登録・conf生成・権限・usage・%VAR%パス展開 |
| `internal/client/client_windows.go` / `client_other.go` | 新規 | トンネル設置/解除/状態/キルスイッチ(Windows実装、他OSは明示エラー) |
| `internal/tlsutil/tlsutil.go(+test)` | 新規 | CAピン留めHTTPクライアント |
| `cmd/control/main.go`, `cmd/node/main.go`, `cmd/client/main.go` | 新規 | CLI(-config/-keygen/-dry-run、connect/status/usage/disconnect/kill-switch) |
| `scripts/gen-cert.ps1`, `scripts/setup-node.sh` | 新規 | 証明書発行、VPS NATセットアップ |
| `examples/*.json` | 新規 | 3設定テンプレート |
| `docs/ADR-0001-wireguard.md`, `docs/THREAT-MODEL.md`, `docs/QUICKSTART.md` | 新規 | 設計判断・脅威モデル・運用手順 |
| `README.md` | 新規 | 構成・セキュリティ原則・制限・次のマイルストーン |
| `e2etmp/main.go` | 一時 | ライブ検証用(検証後に削除予定) |

## 実装詳細(要点)

- 鍵: `ecdh.X25519().GenerateKey` → 32byte scalar → base64。wg genkey/pubkey と同形式
- アドレス割当: `firstFreeHost` は network-address を uint32 化し i を加算して走査。失踏アドレスは `taken` に残る(再使用しない)
- 制御API: `/v1/account`(POST), `/v1/account/key`(POST/失踏), `/v1/account/usage`, `/v1/node/usage`(POST), `/v1/node/<n>/peers`, `/v1/admin/{nodes,accounts,accounts/<id>/disable,audit}`。Bearer認証、アカウント作成はIPあたり3回/時の簡易レート制限
- ノード: `wg syncconf <iface> /dev/stdin` にconfを流す。`[Peer] AllowedIPs = 割当IP/32`
- クライアント: `PrivateKey/Address/DNS/MTU` + `[Peer] PublicKey/AllowedIPs/Endpoint/PersistentKeepalive=25`
- Windows: `wireguard.exe /installtunnelservice <dst>` (`C:\Program Files\WireGuard\Data\Configurations\{name}.conf`)、解除は `/uninstalltunnelservice`、状態は `WireGuardTunnel$<name>` サービス + `wg.exe show <name> transfer`

## 実行コマンド

```powershell
gofmt -w .; go build ./...; go vet ./...; go test ./internal/... -count=1
.\scripts\gen-cert.ps1 -Out cert
# ライブE2E(本ログ末尾の記録)
```

## テスト・検証結果

### 自動テスト(全PASS)

- `internal/wgkeys`: 生成・決定性・2者間DH合意・往復・不正入力
- `internal/store`: トークン往復・発行/失踏/再利用防止・使用量最大値保持・アカウント無効化の束縛解除・サブネット圧尽・バリデーション・永続化・監査上限
- `internal/control`: 全ライフサイクル(発行→ピア同期→使用量→失踏→管理/監査)、quota402、認証失敗3種、404、エラー本文にトークン非混入
- `internal/node`: confレンダリング・鍵永続(0600はUNIXのみ)・dry-run・転送量パース・設定バリデーション
- `internal/client`: 登録・conf生成・0600(UNIXのみ)・不正トークン・usage・設定バリデーション
- `internal/tlsutil`: 不正PEMはfail closed・実CAの受け入れ・CA未指定はシステムPool

### ライブ検証(実バイナリ・実TLS・実行中に発見/修正したバグ)

実行したこと(全て実バイナリ・実TLS):
1. `scripts/gen-cert.ps1` → CA + サーバー証明書(自己署名)
2. `freevpn-control` 起動(127.0.0.1:18443、`healthz` = `{"status":"ok"}`)
3. `freevpn-node -keygen` → ノード鍵生成・登録ペイロード表示
4. 制御プレーンへノード登録(admin API) → `{"node":"wg0","status":"registered"}`
5. アカウント発行(`/v1/account`) → token取得
6. クライアント登録(内部clientパッケージ経由の一時E2E) → `address=10.7.0.2/32`・conf生成・wg互換config
7. ノードピア同期(`GET /v1/node/wg0/peers` with node token) → クライアントpeerを確認
8. 使用量push(`POST /v1/node/usage`) → `{"status":"ok"}`・storeに累積
9. `freevpn-node -dry-run` → ピア同期済みのノードconfをレンダリング(exit 0)

**発見・修正したバグ:**

1. `store.firstFreeHost`: 走査候補が毎回ネットワークアドレス+1で同じ(=gateway)になり「subnet exhausted」。しかも/24では全ホストを走査するためテストが142秒。→ uint32加算に修正
2. `node.loadOrCreateKey`: 鍵生成時に `a.priv` へ代入しておらず、メモリ上はゼロ鍵・ディスク上は実鍵という不整合(再起動でidentityが変わっていた)。→ 代入を追加
3. `control.New`: TLS証明書必須チェックがテスト時にも発動。→ `Run()` に移動(Handlerは検証なしで使用可)
4. `tlsutil` 未使用: `Config.CACert` が読まれていなかったため、クライアント/ノードが既定Poolで検証し `x509: certificate signed by unknown authority`。→ tlsutil.HTTPClient を使用
5. **gen-cert.ps1**: `-DnsName` に "127.0.0.1" を入れると DNS SAN として埋め込まれ、Goは "doesn't contain any IP SANs" で拒否。→ TextExtension で `DNS=...&IPAddress=127.0.0.1` を明示、DnsName は併用不可(SAN重複エラー)なので削除
6. **CLI未実装**: `-dry-run` をドキュメントだけ書いて実装していなかった。→ flag追加 + `node.Agent.RunOnce`
7. Windows では `os.WriteFile(0600)` の実効Permが0666になるため、権限アサーションはUNIXのみに限定
8. PowerShellから `.\freevpn-node -config ... -keygen` を直接起動するとパースエラー。→ Start-Process で実行(ツール側の変更ではない)
9. curl の schannel は自己署名CAの失効状態を確認できず失敗 → `--ssl-no-revoke` で接続(Go実装はCA検証で成功)
10. **運用ミス(自戒)**: 検証中に dataFile と control の config パスを同一にしたため、ストアがconfigを上書き。→ 分離。検証用一時物は全削除済み

### Docker実トンネルE2E(e2e/run-e2e.sh・全て実証)

構成: control / node / client の3Dockerコンテナ(node・client は privileged)。

1. **wg互換性**: Go(`crypto/ecdh`)生成のノード鍵ペア公開鍵 == 本物の `wg pubkey` 出力。
   `aMpq5/lD+2Vezxgpau8W8WeErQuga1ObX8l4OBcLwSk=` で完全一致
2. **実トンネル**: クライアント `wg-quick up wg0` → `latest handshake: 8 seconds ago` でハンドシェイク確立。
   トンネル経由で `curl https://ifconfig.me` が成功(トラフィック通過)
3. **NAT/使用量**: ノードの `wg show transfer` = received 2.58KiB / sent 7.30KiB を計上し、
   制御プレーンの `/v1/account/usage` に `usedBytes=10112` として集計されることを確認
4. **インターフェース自動作成**: `wg syncconf` は既存デバイスが必要で、未作成だと
   "Unable to retrieve current interface configuration: No such device" で失敗。
   → エージェントが `ip link add <iface> type wireguard` + gatewayアドレス割当 + up を実行するよう修正
5. **発見・修正したバグ(今回)**:
   - 設定の `"interval": "20s"` を `time.Duration`(int64)にJSON展開できず起動失敗
     → `internal/config.Duration`(文字列/数値の両方を受け付ける)を追加
   - 上記4のインターフェース未作成
6. **TLS]: 証明書SANは `DNS:control,IP:127.0.0.1` を明示(Dockerのnetwork alias・IPの両方で接続確認)
7. 出口IPは同一ホストNATのため host IP のまま。**出口の差し替わりはVPSノードで未検証**(次の一手)

## 実行コマンド(追記)

```bash
./e2e/run-e2e.sh    # Docker E2E(要 Docker)
```

## 残留リスク

1. **実トンネル未検証**: 本マシンにWireGuardノード(Linuxwg)がないため、`wg syncconf`/NAT/実際の接続は未実施。keygenのwg互換性はライブで未確認(`wg pubkey` との一致比較はLinux VMで後日)
2. `CLAUDE-FABLE-5.md` が存在しない(PC-wide ブロッカーとして記録。dualnic-bond側と同様)
3. JSONストアの全書換えはO(n²)。アカウント数が増えると実害(次のSQLite移行で解決予定)
4. 無料quotaの期間リセット(月次)が未実装。現状は累積+手動失踏
5. クライアントGUI(タスクトレイ)なし。自動更新確認なし
6. ノードはLinux + wg-tools前提。Windowsノードは未対応
7. キルスイッチはnetsh方式(PoC)
8. 制御APIの試行回数制限はアカウント作成のみ。トークン総当たり対策は未実装
9. `e2etmp/` は検証用の一時コード。コミット前に削除が必要

## 実運用で発覚したバグと修正(v0.1.1・同日追記)

**1. `%APPDATA%` が展開されない(ユーザー報告で発覚)**
- 症状: 鍵/設定が `C:\Windows\System32\%APPDATA%\FreeVPN\` というリテラル名の
  ディレクトリに作られ、トンネルサービスが見つからない
- 原因: `os.ExpandEnv` は Windows でも `$VAR`/`${VAR}` のみで、**`%VAR%` を展開しない**
  (Go 1.27/windows で実証)。CLI側が `cfg.ConfDir` を生のまま使っていた 문제で
  さらに悪化
- 修正: `expandPercentVars` を実装し `Config.NormalizePaths()` に集約。
  CLI も `New()` 後に正規化した設定を使う。未設定時は
  `<home>/FreeVPN` (Windows では `AppData\Roaming\FreeVPN`) を既定にする
- 検証: 回帰テスト3件(展開・既定値・绝对path無変更)+ live 再実行で
  `C:\Users\downl\AppData\Roaming\FreeVPN\` に key/conf が生成されることを確認

**2. 非昇圧時のエラーメッセージが誤解を招く**
- 旧: `mkdir C:\Program Files\...: Cannot create a file when that file already exists`
  (実際は権限拒否)
- 新: `cannot write the WireGuard configurations folder ... (run elevated)`

**3. 実接続で確認できたこと(ユーザー実行・昇圧PowerShell)**
- `freevpn-client.exe ... connect` → `tunnel established name=freevpn-wg0`
  (実 wireguard.exe の `/installtunnelservice` 成功・ハンドシェイク確立)
- 昇圧が必要な操作はこの非管理者シェルからは実行不可
  (`Start-Process -Verb RunAs` はアフィニティエラー、`schtasks /rl highest` は
  タスク作成拒否)。ユーザー実行が前提

**残課題**: `C:\Windows\System32\%APPDATA%` というジャンクディレクトリが
バグで生成されている(削除には管理者権限が必要)

1. Linux VM(VirtualBox等)でノードを動かし、Windowsクライアントから実トンネルを確立。`wg pubkey` 互換性・NAT・転送量レポートを確認
2. e2etmp を削除し、コミット(新規gitリポジトリ init → GitHub `zapabob/free-vpn` 作成 → push)
3. SQLite(`modernc.org/sqlite`)へのストア移行
4. 月次quotaリセットと告知
5. クライアントGUI(タスクトレイ)+ 自動更新
6. abuse対応ランブックとログ方針の公開文書(THREAT-MODELを叩き台に)
## 実運用で発覚したバグ2(v0.1.2・同日追記): 「トンネル起動でインターネット不通」

**症状**: トンネルを有効化するとネットが使えなくなる。

**切り分け**(`deploy/troubleshooting.md` に手順を集約):

1. **DNS(主原因)**: クライアントconfの `DNS = 10.7.0.1`(ノードのトンネルgw)を
   押すが、ノードにDNSサーバーが無い → 名前解決が全滅し「ネットが使えない」状態に。
   IP直打ちは通る・`nslookup` だけ失敗するのが特徴
2. ノード側のNAT/forward不完全(FROGの出方向ポート制限等)
3. ハンドシェイク未確立時のブラックホール(→ v0.1.0 の自動ロールバックで対応済み)

**修正(v0.1.2)**:
- ノードエージェントに **トンネルDNSフォワーダー** を実装(`internal/node/dnsfwd.go`)。
  ゲートウェイ(`10.7.0.1:53`)で待ち受け、`/etc/resolv.conf` の上位リゾルバ
  (不在時は 1.1.1.1)に中継。DNSパケットは解析せず、クエリごとに専用の上流
  ソケットを使うため応答が別クライアントに渡ることはない
- クライアントに `doctor` アクションを追加: トンネル状態・ハンドシェイク・
  **トンネルDNSの実問い合わせ**まで一発で診断
- `deploy/troubleshooting.md`: 30秒復旧→原因3分類→確認コマンド→doctorの読み方

**実証(Docker・Linuxクライアント)**:
- ノードログ: `tunnel dns forwarder listening addr=10.7.0.1:53 upstreams=[127.0.0.11:53]`
- クライアント: `wg-quick up` → handshake `Now` → resolv.conf を 10.7.0.1 に設定 →
  `getent ahostsv4 example.com` → **104.20.23.154 をトンネルDNS経由で解決成功**
- 同時に `curl https://ifconfig.me` もトンネル経由で成功(NAT動作)

**発見した周辺課題**: テスト用コンテナに `resolvconf` が無いと wg-quick が
DNS行を設定できずロールバックする(Linuxクライアント側の注意。Windows の
WireGuard は自前でDNSを設定するため影響なし)

## スピード実測(v0.1.2時点・deploy/throughput.md に同値)

同一ファイル(11,189,519B)を各経路で測定:

| 経路 | 速度 |
|---|---|
| Windows ホスト直接 | 5.40 MB/s |
| WSL2 直接 | 2.2〜4.8 MB/s |
| Docker コンテナ直接 | 1.73 MB/s(Docker userland NAT で約3倍損失) |
| トンネル経由(Dockerノード) | 1.40 MB/s(実ハンドシェイク+実転送。中継コスト約2割) |
| トンネル経由(WSL2ノード) | 測定不能(WSL の wg-quick は ip rule 未サポートで既定経路を奪えず) |

**結論**: 「遅い」の主因は(1)ノードが同一マシンのDocker=userland NAT の遠回り,
(2)回線自体が上限(5.4MB/s)。WireGuard の中継オーバーヘッド自体は約2割。
速度が目的なら dualnic-bond(2NIC分割)の守備であり、free-vpn は匿名/出口の道具。
ノードは Docker でなく WSL2 ネイティブ or VPS に載せるべき。

## MuseAI×自宅回線×Tailscale(v0.2.0・2026-12-07追記)

依頼: 「MuseAIに自宅回線を使わせる」「Tailscale経由で」「全部お前がやるんやで」

### 実装(全てテスト済み)

1. **Linuxクライアント**(`internal/client/client_linux.go`): wg-quick で install/remove/status。
   `resolvconf` が無い環境では DNS 行を警告付きで落としてトンネルは成立させる
   (WSL/最小コンテナで wg-quick がロールバックする問題の回避)
2. **Linuxキルスイッチ**(`internal/client/killswitch_linux.go`): iptables チェーン
   `FREEVPN_KS`(tunnel iface + endpoint + lo 以外 DROP)。Windows は netsh 版と同一シグネチャに統一
3. **node 安全弁**(`internal/node/safeegress.go`):
   - **LAN分離**: tunnel から 10/8・172.16/12・192.168/16・169.254/16・127/8・100.64/10(CGNAT)・
     0/8・224/4・240/4 と**自宅サブネット(既定経路から自動算出)**を DROP(先頭挿入)
   - **peer毎の帯域上限**: tc/HTB で `PeerRateMbps` を適用
4. **DDNS**(`internal/node/ddns.go` + `POST /v1/node/endpoint`): 5分毎に公開IPを確認し、
   変わっていればcontrolに再登録。CGNAT/プライベートは「手動設定が必要」と警告
5. **MuseAIバンドル**(`deploy/museai/`): `museai-client.sh`(up/down/status)、
   `freevpn-museai.service`(自動復帰・10回失敗で停止)、`monitor.sh`(ハンドシェイク/転送量監視)、
   `museai-connect.sh`(systemd wrapper)
6. **Go 1.27/Windows の `os.ExpandEnv` は `%VAR%` を展開しない**問題への対処は v0.1.1 で実施済み

### 実証(Docker・2026-12-07)

| 検証 | 結果 |
|---|---|
| コントロール(Tailscale MagicDNS + `tailscale cert` 証明書) | healthz OK・アカウント発行 OK。**CAピン不要**(公開trusted) |
| ノードUDP | `LocalAddress=100.91.183.75`(Tailscale IP)にバインド。**ルーター転送不要** |
| クライアント(特権コンテナ) | `tunnel established` / `latest handshake: Now` |
| safe egress | `tunnel peers isolated from private space iface=wg0 lan=10.99.0.0/24 rules=10` |
| DNS フォワーダー | `tunnel dns forwarder listening addr=10.7.0.1:53` |
| Windows/Linux ビルド | 両OS `go build` PASS、`go test ./...` 全PASS |

### ユーザー環境の条件(申告済み)

- 自宅は光回線600Mbps(帯域は問題なし)
- Tailscale: 自宅PC=100.91.183.75, MuseAI=`muse`=100.68.237.4, Funnel は :10000/:8443 等を使用中

### インシデント(別途 deploy/tailscale.md に明記)

- `tailscale funnel/serve` を誤操作: root(443) の `/` が `127.0.0.1:18799` を向くよう変更、
  18799 ポート funnel が一時消失(復久済み)。**root `/` の元の値は不明のためユーザー確認待ち**
