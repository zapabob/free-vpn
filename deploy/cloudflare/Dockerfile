# deploy/cloudflare/Dockerfile
# 制御プレーン(freevpn-control)のコンテナイメージ。
# Cloudflare Containers は Docker イメージを Worker から HTTP で呼ぶため、
# このイメージは HTTPS リッスン(Cloudflare のオリジンCA証明書を想定)する。
FROM golang:1.27 AS build
WORKDIR /src
COPY . .
RUN go build -o /out/freevpn-control ./cmd/control

FROM ubuntu:24.04
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates fuse-overlayfs fuse3 && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/freevpn-control /usr/local/bin/freevpn-control
# データ(JSONストア/鍵)は ephemeral ディスク。Cloudflare では R2 FUSE マウントを
# 推奨(deploy/cloudflare/README.md の「永続化」参照)。マウント位置を環境変数で示す。
ENV FREEVPN_DATA_DIR=/data
EXPOSE 8443
ENTRYPOINT ["/usr/local/bin/freevpn-control"]
CMD ["-config", "/etc/freevpn/control.json"]