# トラブルシュート: 「トンネルを起動するとインターネットが使えなくなる」

この症状は **3つの原因** に分かれます。上から順に確認してください。

## 0. 30秒での復旧

トンネルを切れば元に戻ります(ネットは物理NICに戻ります):

```powershell
C:\Users\downl\Desktop\free-vpn\freevpn-client.exe -config <client.json> disconnect
# または WireGuard アプリでトンネルを Deactivate
```

## 1. DNS(最多): トンネルのDNSサーバーが応答しない

**兆候**: トンネルは有効(ハンドシェイク成功)、IP直打ちのサイトは開くが
**名前解決が全滅**する。`nslookup` だけ失敗する。

**原因**: クライアントconfの `DNS = 10.7.0.1`(ノードのトンネルgw)を指すが、
**ノード側にDNSサーバーが無い**。v0.1.2 で node エージェントに
**トンネルDNSフォワーダー**(`/etc/resolv.conf` の上位へ中継)を実装したため、
これを得有していれば発生しません。

**確認**:

```powershell
freevpn-client.exe -config <client.json> doctor
#   tunnel=freevpn-wg0 active=true
#   dns=10.7.0.1 OK  ← これが FAIL なら原因于此
```

**対策**:
- ノードを v0.1.2 以降に更新(ログに `tunnel dns forwarder listening addr=10.7.0.1:53`)
- どうしても中継が欲しくない/動かない場合、クライアント設定に
  `"allowedIps"` を狭くするか、`DNS` 行を無くしたconfを使う(スプリット)
- 手動確認: `nslookup example.com 10.7.0.1`

## 2. ノードが死んでいる / 到達できない

**兆候**: ハンドシェイクが確立しない。`doctor` の `active=true` でも
`transfer: 0 B`。

**原因**: AllowedIPs=0.0.0.0/0 のトンネルは**有効化した時点で既定経路を奪う**。
ハンドシェイクが確立するまで=中継できるまで、出力はブラックホール。

**対策**(v0.1.0 以降): `connect` は既定20秒ハンドシェイクを待ち、
**確立できなければ自動でトンネルを外す**(exit 2)。つまり放置しても
復旧は不要です。待ち時間は `handshakeTimeout` で調整可。

## 3. ノードは生きているが NAT/経路が不完全

**兆候**: ハンドシェイク成功、DNSも引けるが、ウェブが開かない。
または開くが極端に遅い。

**原因**: ノードの `ip_forward` / MASQUERADE が未設定、ファイアウォールが
戻りパケットを落とす、FROG の「出方向ポート制限」(80/443/53/51820 のみ許可)
に抵触。

**確認(VPS上)**:

```bash
sysctl net.ipv4.ip_forward                                        # 1 であること
iptables -t nat -L POSTROUTING -n | grep MASQUERADE               # 10.7.0.0/24 の行
iptables -L FORWARD -n -v | head                                  # wg0 の許可
```

**対策**: `scripts/deploy-vps.sh` を再実行(NAT/forward を設定します)。
FROG なら出方向は 80/443/53/**51820** だけ許可されている点に注意。

## 4. 診断の読み方(doctor)

| 出力 | 意味 |
|---|---|
| `active=false` | トンネルサービスが入っていない/停止中。→ 2 |
| `active=true` + handshake 無し | サービスは動いているがピア未確立。→ 2 |
| `dns=... FAIL` | トンネルDNSが応答しない。→ **1** |
| `dns=... OK` + handshake 有り | トンネルは健全。それでも駄目なら → 3 |

## 5. それでも治らない場合の情報収集

```powershell
freevpn-client.exe -config <client.json> doctor
Get-NetRoute -DestinationPrefix 0.0.0.0/0 | ft ifIndex,ifAlias,NextHop,RouteMetric
Get-DnsClientServerAddress -AddressFamily IPv4 | ft InterfaceAlias,ServerAddresses
```

を取得してissueに貼ると切り分けが早くなります。