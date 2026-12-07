# DDNS overlay guard + safe-egress 実効化 + disconnect 名解決

- 日付: 2026-12-07
- 実装AI: Codex (SubQ Savant 1.4)
- 対象: `C:\Users\downl\Desktop\free-vpn`
- 適用SOP: Common MILSPECLLMOps / Implementation Start Gate / Security / Go
- 適用Skill: milspec-codex-standard, deepresearch-defense-standard(一次資料確認)

## 概要

MuseAI から Tailscale 経由で自宅回線を使う検証中に「20 秒タイムアウト」が再現した。
原因は Tailscale IP の endpoint を DDNS watcher が公開 IP で上書きしていたこと。
併せて、安全弁(safe egress)のルールが一度も実行されていなかった実バグと、
`disconnect` が空のトンネル名を `wg-quick down` に渡していたバグを修正した。

## 背景・要求

- ユーザー報告: 「Taile4f666 は今回も 20 秒タイムアウトで未接続でした。」
- 要求(継続 goal): MuseAI が自宅回線の出口を使える。自宅回線の安全弁(LAN分離・peer毎レート制限)を必ず入れる。
- 既存の Tailscale Funnel/serve 設定を壊さない。

## 前提・判断

- endpoint の所有者ルールを明示化した: endpoint が overlay アドレス(Tailscale/CGNAT 100.64/10、private、loopback)なら設定者が所有者であり DDNS は上書きしない。公開 IP または DNS 名なら DDNS の追従対象。
- ポート転送のない経路にクライアントを向けると到達不能になる。overlay は転送不要で到達できるので、公開 IP での上書きは常に誤り。
- tc は `replace` を使う(`add` は 2 周期目以降 Exclusivity エラーになる)。

## 変更対象ファイル

- `internal/node/ddns.go`: `endpointIsOverlay` を追加し、overlay endpoint では watcher を起動しない
- `internal/node/ddns_test.go`: overlay 判定のテスト
- `internal/node/safeegress.go`: ルールに `iptables`/`tc` の実行名を付与、root qdisc 分離、peer 毎 class、失敗時の正直なログ
- `internal/node/safeegress_test.go`: 実行名回帰テスト、`replace`、peer 毎 class
- `internal/client/client.go`: `TunnelNameOrDefault` を追加
- `internal/client/client_test.go`: connect と disconnect の名前一致テスト
- `cmd/client/main.go`: disconnect が `TunnelNameOrDefault` を使う
- `deploy/tailscale.md`, `deploy/museai/README.md`: DDNS の適用条件を追記

## 実装詳細

1. **DDNS**: `endpointIsOverlay(endpoint)` は host が IP の場合のみ overlay 判定し(`isRoutablePublic` の否定)、DNS 名は追従対象のまま。`watchEndpoint` は overlay なら `DDNS watcher disabled` を 1 行ログして即 return。
2. **safe egress**: ルール文字列は `apply()` が先頭フィールドを実行ファイルとして起動する設計だったため、`iptables -I ...` / `tc qdisc ...` のように完全なコマンドへ変更。root qdisc+default class は `rootRateRules` に分離し、peer 毎に `1:<10+i>` の専用 class と filter を `replace` で適用。成功時のみ「isolated」を Info、失敗時は Error で件数を出す。
3. **disconnect**: `connect` は既定名 `freevpn-<node>` を New() 内で補完していたが、`disconnect` は生の `cfg.TunnelName`(空)を使っていた。`TunnelNameOrDefault()` を両者で共有。

## 実行コマンド

```
go test ./internal/... -count=1
go vet ./...
gofmt -l .
GOOS=linux GOARCH=amd64 go build -o freevpn-node-linux ./cmd/node
GOOS=linux GOARCH=amd64 go build -o freevpn-client-linux ./cmd/client
freevpn-control.exe -config ts-control4.json
freevpn-client -config /data/museai-client.json disconnect
freevpn-client -config /data/museai-client.json connect
wg show ; curl https://api.ipify.org
```

## テスト・検証結果

- `go test ./internal/... -count=1`: client/config/control/node/store/tlsutil/wgkeys すべて ok
- `go vet ./...`: クリーン
- `gofmt -l .`: クリーン
- 実行時(ts-node コンテナ、修正入りバイナリ):
  - node ログ: `endpoint is an overlay address; DDNS watcher disabled endpoint=100.91.183.75:51820`
  - `iptables -S FORWARD`: wg0 からの 10 DROP ルールが実在
  - `tc class show dev wg0`: `1:99` 10Gbit / `1:10` 200Mbit
  - client: `tunnel established` → `latest handshake: Now` (endpoint 100.91.183.75:51820)
  - 出口 IP: `153.243.212.135`(自宅回線)
  - `disconnect` → `tunnel removed` → 再 `connect` → 再度 handshake Now
- control: `healthz={"status":"ok"}`、上書きされていた store の endpoint を `100.91.183.75:51820` に復元

## 残留リスク

- フルトンネルが上がったまま再 `connect` すると control への経路がトンネルに吸われ register が timeout する(先に disconnect が必要)。AllowedIPs から control を除外する改善は未実装。
- 既に切断済みで conf が無い状態の `disconnect` は wg-quick のエラーを表示する(状態は壊れない)。
- overlay endpoint では DDNS が無効なので、Tailscale IP が変わった場合は手動更新が必要(通常は固定)。
- safe egress の tc は single-peer 検証。5〜10 環境の bench 実測は未実施。

## 次の推奨アクション

1. フルトンネル時の control 到達性(AllowedIPs 除外)を設計する。
2. `disconnect` の「未接続時は no-op」化。
3. 5〜10 環境での bench 実測。
