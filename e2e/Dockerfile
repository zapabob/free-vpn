FROM ubuntu:24.04
RUN apt-get update \
    && apt-get install -y --no-install-recommends wireguard-tools iptables iproute2 curl ca-certificates kmod \
    && rm -rf /var/lib/apt/lists/*
COPY freevpn-control-linux /usr/local/bin/freevpn-control
COPY freevpn-node-linux     /usr/local/bin/freevpn-node
COPY freevpn-client-linux   /usr/local/bin/freevpn-client