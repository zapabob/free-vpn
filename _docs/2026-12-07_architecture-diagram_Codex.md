# 2026-12-07 アーキテクチャ図(画像化)_Codex

## 概要

`free-vpn` と `dualnic-bond` の2リポジトリを、実装から読み取った構成を反映した
**アーキテクチャ図(HTML + PNG)**として画像化した。

成果物:

| リポジトリ | HTML(インタラクティブ) | PNG(静的画像) |
|---|---|---|
| free-vpn | `docs/architecture.html` (23,708 B) | `docs/architecture.png` (295,005 B) |
| dualnic-bond | `docs/architecture.html` (22,055 B) | `docs/architecture.png` (268,507 B) |

各 README 冒頭に図の掲載(PNG埋込 + HTML へのリンク)を追加。

## 背景・要求

ユーザー要求: 「二つのリポジトリの画像化」

- 対象: `C:\Users\downl\Desktop\free-vpn` / `C:\Users\downl\dualnic-bond`
- 前提: 図は記憶やREADMEのASCIIアートではなく、**コードから読み取った実構成**を反映すること
- 出力: ブラウザでそのまま開ける単体HTML(外部依存はGoogle Fontsのみ)+ リポジトリに同梱できるPNG

## 前提・判断

### 適用SOP / Skill

- `SOP-Common-MILSPECLLMOps-Engineering-Standard.md`
- `SOP-Implementation-Start-Gate.md`
- `SOP-Skill-Selection.md`
- `SOP-Application-Development.md`(HTML成果物の最小安全変更)
- Skill: `architecture-diagram`(暗色テーマ・単一HTML・外部JSなし)
- Skill: `browser`(描画検証とPNG書き出し)

### ブロッカー(記録)

`C:\Users\downl\_docs\prompts\CLAUDE-FABLE-5.md` は **存在しない**(`Test-Path` = False)。
`C:\Users\downl\Downloads\CLAUDE-FABLE-5.md` も存在しない。
→ AGENTS.md の要求どおり実装を一時停止し、PC ベースライン + SOP + skill のみ(より厳格側)で続行した。

### 判断

- 既存 README / docs / ADR / THREAT-MODEL / 操作ガイドは**変更していない**(追記のみ)。
  図は既存ドキュメントの代替ではなく補完。
- コード変更・依存追加・スキーマ変更は**なし**(docs 追加のみ)。
- 両 README は **UTF-16LE** なので、編集ツールでアクセスしても BOM(FF FE)が保持されていることを
  バイト列で確認した(`README.md` 先頭4バイト = `FF FE 23 00`)。
- 図の主張のうち**未検証のもの**(出口IP差し替え、5〜10環境bench等)は
  図のカード部分と「未検証 / 既知の限界」欄に明示した。

## 変更対象ファイル

```
free-vpn/README.md          (+8行)   図の掲載
free-vpn/docs/architecture.html     新規
free-vpn/docs/architecture.png      新規
dualnic-bond/README.md      (+7行)   図の掲載
dualnic-bond/docs/architecture.html 新規
dualnic-bond/docs/architecture.png  新規
free-vpn/_docs/2026-12-07_architecture-diagram_Codex.md  本ログ(新規)
dualnic-bond/_docs/2026-12-07_architecture-diagram_Codex.md 本ログ(新規)
```

## 実装詳細

### free-vpn の図 (3ロール + Tailscale 境界)

コードから抽出した要素:

- **Client host**: `cmd/client/main.go` のサブコマンド
  (connect / status / doctor / usage / disconnect / kill-switch on|off)、
  `internal/client/client.go`(ローカル鍵生成・登録・conf 出力・ハンドシェイク待ち)、
  `client_linux.go`(wg-quick。resolvconf 不在時は DNS 行を警告付きで除去)、
  `client_windows.go`(wireguard.exe /installtunnelservice、netsh キルスイッチ)、
  `killswitch_linux.go`(iptables `FREEVPN_KS` チェーン)
- **Control plane**: `cmd/control` + `internal/control/server.go` の実ハンドラ一覧
  (`/v1/account`, `/v1/account/key`, `/v1/account/key/`(失効), `/v1/account/usage`,
  `/v1/node/usage`, `/v1/node/endpoint`, `/v1/node/`(ピア取得), `/v1/admin/`, `/healthz`)、
  `internal/store/store.go`(JSON フル書き換え、accounts/nodes/bindings/usage/audit)、
  `internal/wgkeys` + `internal/tlsutil`
- **Node host**: `cmd/node`(-keygen / -dry-run)、`internal/node/node.go`
  (wg syncconf / 自動 iface 作成 / gateway 割り当て / 使用量レポート)、
  `safeegress.go`(LAN 分離 + peer 毎 tc HTB)、`ddns.go`(5分毎の公開IP監視と再登録)、
  `dnsfwd.go`(10.7.0.1:53 の DNS フォワーダー)
- **Tailscale 境界**: ノードの UDP 51820 が Tailscale IP にバインドされ、
  control は MagicDNS + `tailscale cert` でテールネット内だけを宛先とする構成
- **Deploy 行**: `deploy/cloudflare`, `deploy/mikrus-frog`, `deploy/museai`, `e2e/run-e2e.sh`

### dualnic-bond の図 (speed モード + anonymity モード)

コードから抽出した要素:

- `proxy.ServeHTTP`(main.go): CONNECT トンネル / absolute-form plain HTTP / `GET /fetch?url=`
- `pick()` 戦略3種: balanced(最小 inflight)、round-robin、latency(EWMA RTT + sticky)
- `iface`(NIC 毎 `http.Transport` + `LocalAddr` バインド)、`countingConn` のバイト計測
- `chain.go`: knapsack DP によるチェーン规划(maxHops / maxCostMs / value=privacy tier)、
  `orderChain` の exit=最密ホップ、**チェーン失敗時もISP直結へフォールバックしない**
- `upstream.go`: socks5 / socks5h / http(s) CONNECT、`socks5h` は名前解決をプロキシ側で行う
- `probe.go`: NIC 毎 TCP connect プローブ、EWMA RTT/loss、degraded 判定
- `/fetch` の Range 分割: minBytes ゲート、segments 数、ヘッダー許可リスト(Authorization 非転送)
- 運用系: `verify-anon.ps1`, `bench.ps1`, `docs/tor-vpn-operations.md`, CLI 表面

### レイアウト規則(architecture-diagram skill準拠)

- 背景 `#020617` + 40px グリッドパターン
- 语义色: cyan=クライアント/入口、emerald=制御/サービス、amber=インフラ、
  violet=ストア/DNS/暗号、rose=安全弁、slate=外部
- 矢印はグリッド直後(ボックスより背)へ描画し、marker で矢頭を表示
- 境界線: ホスト境界=rose 破線 `4,4`、テイルネット/領域=amber 破線 `8,4`
- 凡例は**全境界の外**に配置(最下段 y=986 以降)
- JS なし、CSS インラインのみ(アニメーションは pulse _dot の CSS のみ)

## 実行コマンド

```powershell
# 構成の読み取り(コードから実体を抽出)
rg "mux.HandleFunc" internal/control/server.go
rg "^func |^type " internal/node/node.go internal/client/client.go
rg "^func |^type " chain.go upstream.go probe.go main.go
rg "^#|^##" docs/THREAT-MODEL.md docs/tor-vpn-operations.md

# 描画検証(ブラウザ)
browser.tabs.open(path=.../docs/architecture.html)
browser.screenshot(fullPage: true, format: png, maxWidth: 1600)

# 幾何検証(全テキストが viewBox 内に収まるか)
browser.evaluate:  各 <text> の getBBox() が viewBox を超えないことを確認 → outOfBounds = 0
```

## テスト・検証結果

| 検証 | 結果 |
|---|---|
| free-vpn HTML 描画 | ブラウザで実際に描画確認(スクリーンショット取得済) |
| free-vpn テキスト境界 | `outOfBounds: []` / `count: 0`(97 text / 31 rect / 2 path) |
| dualnic-bond HTML 描画 | ブラウザで実際に描画確認(スクリーンショット取得済) |
| dualnic-bond テキスト境界 | `outOfBounds: []` / `count: 0` |
| 重なり修正 | 初回生成で2件検出 → 修正済み(下述) |
| PNG 書き出し | free-vpn 295,005 B / dualnic-bond 268,507 B(実ファイルとして docs/ に配置) |
| README エンコーディング | 両ファイルとも先頭4バイト `FF FE 23 00` = UTF-16LE BOM 保持を確認 |
| コード変更 | なし(docs と README のみ) → ビルド/テストへの影響なし |

### 検出した重なりと修正内容

1. **free-vpn**: WireGuard データプレーンの曲線 (制御点 y=690) がラベル
   (baseline y=678) と交差 → 曲線を y=660 に持ち上げ、ラベルを y=670 に移動。
2. **dualnic-bond**: direct-fallback の破線が `/fetch Range split` ボックス
   (x 590-790, y 410-594) を貫通 → 経路を x=558 の縦廊下 → y=614 の水平廊 →
   Internet ボックス上端へ迂回させ、exit-hop 線は probe ボックスの右外周
   (x=1182) 経由に変更。

再検証は両図とも `outOfBounds = 0`、スクリーンショットで目視確認済み。

## 残留リスク

- **FABLE プロンプト欠落**: 正本 `C:\Users\downl\_docs\prompts\CLAUDE-FABLE-5.md` が存在しないため、
  同ファイルの再取得または復旧が完了するまで、本作業の SOP 準拠は「PC ベースライン+SOP+skill のみ」による。
  (より厳格側の制御は適用済みだが、正文の確認はできていない)
- 図は**静的スナップショット**であり、将来の実装変更に追従しない(手動更新が必要)。
- 図中の「実証済み」項目は 2026-12-07 の Docker/Tailscale 実測に基づく。
  出口IP の差し替え(別VPS)だけは**未検証**であり、図内でもそう明記している。
- dualnic-bond の Tailscale NIC (100.91.183.75) を 2枚目 NIC として使う実測は未実施。
- PNG は Chromium のフォントレンダリング依存。JetBrains Mono が無い環境では
  等幅フォントにフォールバックする(HTML 側は Google Fonts から取得)。

## 次の推奨アクション

1. `C:\Users\downl\_docs\prompts\CLAUDE-FABLE-5.md` を正本から再配置し、欠落を解消する。
2. dualnic-bond の Tailscale NIC 実測(2枚目 NIC としての束ね効果)を実施して
   図の注記を更新する。
3. free-vpn の出口IP差し替えを別VPSノードで検証し、図の「未検証」欄を解消する。
4. 実装が動いた時点で図を更新する(差分のたびに手動再生成が必要)。
