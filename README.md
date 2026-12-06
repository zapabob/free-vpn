# free-vpn

WireGuard ベースの無料VPN **一式**(制御サーバー / ノードエージェント / Windows クライアント)です。
Go 標準ライブラリのみ・外部依存ゼロで、3バイナリを `go build ./...` で作れます。

```
利用者PC (Windows)                     VPS (WireGuard ノード)        制御サーバー
┌──────────────────────┐   WireGuard   ┌──────────────────────┐      ┌──────────────────────┐
│ freevpn-client       │◄─────────────►│ freevpn-node  (wg0)  │◄────►│ freevpn-control      │
│  - 鍵はローカル生成   │              │  - ピア同期           │ TLS  │  - アカウント/鍵発行  │
│  - conf 生成/インストール              │  - 使用量レポート      │      │  -  quota/失効/監査   │
└──────────────────────┘              └──────────────────────┘      └──────────────────────┘
```

## 3つのコンポーネント

| バイナリ | 役割 | 主な操作 |
|---|---|---|
| `cmd/control` | アカウント・鍵発行・失効・quota・監査の制御プレーン(TLS 必須) | `freevpn-control -config control.json` |
| `cmd/node` | VPS 上の WireGuard エンドポイント。制御プレーンのピア集合を `wg syncconf` で反映し、転送量を報告 | `freevpn-node -config node.json` / `-keygen` / `-dry-run` |
| `cmd/client` | Windows クライアント。ローカルで鍵生成→制御プレーンに公開鍵登録→conf 生成→トンネル設置 | `freevpn-client -config client.json connect` |

## セキュリテモデル(重要な設計原則)

1. **クライアントの秘密鍵はローカル生成され、制御プレーンには公開鍵しか送らない**
   → 運営者は利用者のトンネルIDになりすませない
2. **ベアラートークンは salted SHA-256 で保存**。DBが漏れてもAPIをリプレイできない
3. **IPアドレスは再発行しない**(失効後も再利用せず、 quota リセット逃れを防ぐ)
4. **使用量はノードのカウンタの最大値を保持**(ノード再起動で巻き戻さない)
5. **平文DNSは利用者のPCから出ない**(WireGuardのDNSはトンネル内)
6. **待ち受けはTLS強制**、トークン/鍵はログにもエラー本文にも出さない
7. **`/fetch` 的な転送ヘッダーの持ち回しはしない**(本製品はプロキシではなくトンネル)

## 注意: 運営者は観測者である

VPNは「ISPから隠す」もので、「運営者から隠す」ものではありません。
運営者には 出口IP時点の接続先・通信量・Timing が見えます。無料で提供する場合:

- ログ方針をREADME/利用規約に明示し、**流量ログは取らない・メタデータは最小限**(アカウント↔ピア、累積バイト数のみ)
- サーバー代は自己負担(=無料の対価は運用コスト)
- 第三者悪用(abuse)に対する連絡先と対処フロー(失踏→ `accounts/<id>/disable`)を用意する

## クイックスタート(ローカル検証)

詳細は [docs/QUICKSTART.md](docs/QUICKSTART.md)。一番小さい構成:

```powershell
# 1. 制御サーバーの自己署名TLS証明書
scripts\gen-cert.ps1 -Out cert

# 2. 制御サーバー( examples/control.json を編集 )
go build -o freevpn-control ./cmd/control
.\freevpn-control -config examples\control.json

# 3. ノード( examples/node.json )。-keygen で公開鍵と登録ペイロードを表示
go build -o freevpn-node ./cmd/node
.\freevpn-node -config examples\node.json -keygen
# 表示された publicKey で制御サーバーにノード登録( admin API )
.\freevpn-node -config examples\node.json -dry-run   # 設定レンダリングのみ

# 4. クライアント( examples/client.json )。WireGuard for Windows が必要
go build -o freevpn-client ./cmd/client
.\freevpn-client -config examples\client.json connect
.\freevpn-client -config examples\client.json status
.\freevpn-client -config examples\client.json usage
.\freevpn-client -config examples\client.json disconnect
```

## テスト

```powershell
go test ./...        # 全パッケージ
```

カバレッジ: X25519鍵生成・DH合意・store(発行/失踏/再利用防止/quota/永続化/監査)・
制御API(全ライフサイクル・quota402・認証失敗・監査)・ノード(conf生成/鍵永続/ピア同期/転送量パース)・
クライアント(登録・conf生成・権限・usage)。

## 既知の制限(MVP)

- **JSONファイルストア**。全変更で全書換えのため O(n²)。次の一手は `modernc.org/sqlite`(cgoなし)への移行
- **ノードはLinux + wg-tools前提**(`wg syncconf` / `wg show transfer`)。Windows ノードは未対応
- **Windows クライアントのトンネル操作は WireGuard for Windows(wireguard.exe)へのラッパ**。同梱はしない
- **キルスイッチは netsh ルール方式**(PoC)。切断時のリーク防止はWireGuard側のファイアウォール機能で将来置き換え
- **無料quotaの適用は発行時/手動失踏**(時間窓の自動リセットは未実装)
- **クライアントGUIなし**(CLI)。タスクトレイは次のマイルストーン

## 次のマイルストーン

1. SQLiteストア移行(現代の `modernc.org/sqlite`)
2. Linux VMを使ったend-to-end統合テスト(制御+ノード+実トンネル)
3. クライアントGUI(タスクトレイ)+ 自動更新確認
4. 無料quotaの期間リセット(月次)と告知
5. abuse 対応ランブックとログ方針の公開文書

## 開発

- 規約: PC-wide MILSPECLLMOps(`_docs/` に実装ログ)
- 言語: Go 1.27、標準ライブラリのみ
- 設計判断: [docs/ADR-0001-wireguard.md](docs/ADR-0001-wireguard.md)
- 脅威モデル: [docs/THREAT-MODEL.md](docs/THREAT-MODEL.md)