# スループット: 「トンネルが遅い」の測定と切り分け

2026-12-06、このホスト(Windows)で同一ファイル(11,189,519B)を各経路で測定。

## 実測値

| 経路 | 速度 | メモ |
|---|---|---|
| Windows ホスト 直接 | **5.40 MB/s** | 回線そのものの速度 |
| WSL2 直接 | 2.2〜4.8 MB/s | WSL2 の NAT 経由(変動大) |
| Docker コンテナ 直接 | 1.73 MB/s | **Docker Desktop の userland NAT で約3倍の損失** |
| **トンネル経由(Dockerノード)** | **1.40 MB/s** | 実ハンドシェイク+実転送あり。Docker-direct比 ≈ -20% |
| トンネル経由(WSL2ノード) | 測定不能 | WSL の wg-quick は `ip rule` 未サポートで既定経路を奪えず |

## 結論(なぜ遅いか)

1. **ノードが同一マシンにある**: 経路が `PC → (Docker/WSL2 のユーザ空間NAT) → ノード →
   MASQUERADE → 同じPCのNIC → インターネット` という遠回り。Docker 版では**2.5〜4倍の敗因**
2. **回線が上限**: direct で 5.4 MB/s。VPN はこれを超えられない( exit のpeering次階で
   僅かに有利/不利になるだけ)
3. **WireGuard 自体のオーバーヘッドは小さい**: Docker-direct 1.73 → トンネル 1.40 MB/s と
   中継コストは約2割。残りは Docker の NAT

## 速度が出ないときの確認順

1. **トンネルが既定経路を奪っているか**(Linux/WSL クライアント)
   `ip route show default` に `dev wg0/wg1` があるか。WSL2 の wg-quick は環境により
   `ip rule` 未サポートで失敗する → Windows クライアントを推奨
2. **ノードが Docker で動いていないか**。Docker Desktop の userland NAT は大きなペナルティ。
   テスト用途でも **WSL2 ネイティブ**、本番は **VPS**
3. **ハンドシェイクは成立しているか**: `wg show <tunnel>` に `latest handshake` があるか
   (無ければ `connect` の自動ロールバックが動く。動いていなければ doctor で確認)
4. **DNS が生きているか**: `deploy/troubleshooting.md` の区分1

## 速度を出すための現実的な選択

| 目的 | 手段 |
|---|---|
| このPCで「速く」 | **dualnic-bond**(2NIC分割)。free-vpn は匿名/出口の道具で速度道具ではない |
| VPN のオーバーヘッドを減らす | ノードを Docker から **WSL2 ネイティブ**か **VPS**へ |
|  exit を変える目的 | VPS(FROG 等)。出口のpeering次階で direct より有利になる場合もある |
| 両方 | dualnic-bond の上流にこのVPNを束ねる(収束は遅い方が上限) |

## VPS  node での期待値

FROG/Mikrus 2.1(1Gbps共有)に載せた場合、経路は
`PC → WireGuard(UDP 1 hop, kernel) → VPS → internet`。
Docker の userland NAT が消えるため、上限は
`min(自宅 uplink, VPS uplink)`。 WireGuard の中継オーバーヘッドは
上記実測のとおり約2割以下。