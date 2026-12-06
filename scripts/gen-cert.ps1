#Requires -Version 5.1
<#
.SYNOPSIS
    free-vpn 制御プレーン用の自己署名TLS証明書を発行します.

.DESCRIPTION
    運用時は Let's Encrypt 等の正式証明書を使ってください。これはローカル検証用です。
    CA証明書(ca.crt)はノード/クライアントの caCert に設定します。

.PARAMETER Out
    出力ディレクトリ(既定 cert).

.PARAMETER CN
    証明書のCN/DNS(既定 localhost).
#>
param(
    [string]$Out = "cert",
    [string]$CN = "localhost"
)

$ErrorActionPreference = "Stop"
New-Item -ItemType Directory -Force -Path $Out | Out-Null

# CA
$caParams = @{
    Type = "Custom"
    Subject = "CN=free-vpn-local-ca"
    KeyExportPolicy = "Exportable"
    KeyUsage = "CertSign"
    TextExtension = @("2.5.29.19={text}CA=TRUE")
    NotAfter = (Get-Date).AddYears(5)
    CertStoreLocation = "Cert:\CurrentUser\My"
}
$ca = New-SelfSignedCertificate @caParams
$caPem = @(
    "-----BEGIN CERTIFICATE-----"
    [Convert]::ToBase64String($ca.RawData, "InsertLineBreaks")
    "-----END CERTIFICATE-----"
) -join "`n"
Set-Content -Path (Join-Path $Out "ca.crt") -Value $caPem -NoNewline -Encoding ascii

# サーバー証明書(CAで署名)
# 注意: -DnsName に "127.0.0.1" を入れると DNS SAN として埋め込まれ、
# IP SAN としては使えない(Go は "doesn't contain any IP SANs" で失敗する)。
# なので SAN は TextExtension で DNS と IPAddress を明示的に埋め込む。
$san = "2.5.29.17={text}DNS=$CN&DNS=localhost&IPAddress=127.0.0.1"
$leafParams = @{
    Type = "SSLServerAuthentication"
    # DnsName は SAN を自動設定するため TextExtension と併用できない(SAN重複エラー)。
    # Subject の CN に名前を残し、SAN は TextExtension で明示指定する。
    TextExtension = @($san)
    Subject = "CN=$CN"
    KeyExportPolicy = "Exportable"
    NotAfter = (Get-Date).AddYears(2)
    Signer = $ca
    CertStoreLocation = "Cert:\CurrentUser\My"
}
$leaf = New-SelfSignedCertificate @leafParams

function Export-Pem([string]$name, [byte[]]$der, [string]$label) {
    $b64 = [Convert]::ToBase64String($der, "InsertLineBreaks")
    @("-----BEGIN $label-----", $b64, "-----END $label-----") -join "`n"
}
Set-Content -Path (Join-Path $Out "server.crt") -Value (Export-Pem "crt" $leaf.RawData "CERTIFICATE") -NoNewline -Encoding ascii

# 秘密鍵は PFX から抽出(Windows)
$pfxBytes = $leaf.Export([System.Security.Cryptography.X509Certificates.X509ContentType]::Pfx)
$pfx = [System.Security.Cryptography.X509Certificates.X509Certificate2]::new($pfxBytes, $null, [System.Security.Cryptography.X509Certificates.X509KeyStorageFlags]::Exportable)
$pkcs8 = [System.Security.Cryptography.X509Certificates.RSACertificateExtensions]::GetRSAPrivateKey($pfx).ExportPkcs8PrivateKey()
Set-Content -Path (Join-Path $Out "server.key") -Value (Export-Pem "key" $pkcs8 "PRIVATE KEY") -NoNewline -Encoding ascii

Write-Host "generated:"
Write-Host "  $(Join-Path $Out 'ca.crt')       (distribute as caCert)"
Write-Host "  $(Join-Path $Out 'server.crt')"
Write-Host "  $(Join-Path $Out 'server.key')"
Write-Host "CN/DNS: $CN + localhost + 127.0.0.1"
