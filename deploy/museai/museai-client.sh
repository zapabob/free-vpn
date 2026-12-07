#!/usr/bin/env bash
# museai-client.sh — bring a cloud agent (MuseAI) onto your home line.
#
#   museai-client.sh up      # register, install the tunnel, kill switch on
#   museai-client.sh down    # disconnect, kill switch off
#   museai-client.sh status  # handshake, transfer, exit IP
#
# Reads config from /etc/freevpn/museai.json (controlUrl, token, node).
set -euo pipefail

CFG=/etc/freevpn/museai.json
CONF_DIR=/etc/freevpn
CLIENT_BIN=${FREEVPN_CLIENT_BIN:-freevpn-client}

need() { command -v "$1" >/dev/null 2>&1 || { echo "missing dependency: $1" >&2; exit 1; }; }

get() { # get <json-key>
  grep -o "\"$1\"[[:space:]]*:[[:space:]]*\"[^\"]*" "$CFG" | head -1 | cut -d'"' -f4
}

case "${1:-}" in
  up)
    need wg-quick; need "$CLIENT_BIN"
    CONTROL=$(get controlUrl); TOKEN=$(get token); NODE=$(get node)
    [ -n "$CONTROL" ] && [ -n "$TOKEN" ] && [ -n "$NODE" ] || {
      echo "config $CFG needs controlUrl, token, node" >&2; exit 1; }

    # resolvconf is required for wg-quick to set DNS; without it the tunnel
    # still comes up but DNS stays on the system resolver (documented).
    if ! command -v resolvconf >/dev/null 2>&1; then
      echo "note: resolvconf not installed; DNS line will be dropped" >&2
    fi
    command -v resolvconf >/dev/null 2>&1 || true

    # The client writes a ready conf; the Linux installer path installs it.
    "$CLIENT_BIN" -config <(cat <<EOF
{"controlUrl":"$CONTROL","token":"$TOKEN","node":"$NODE",
 "keyFile":"$CONF_DIR/museai.key","confDir":"$CONF_DIR/conf","tunnelName":"freevpn-$NODE"}
EOF
) connect

    # Kill switch: only the tunnel and the VPN endpoint may leave.
    if command -v iptables >/dev/null 2>&1; then
      "$CLIENT_BIN" -config <(cat <<EOF
{"controlUrl":"$CONTROL","token":"$TOKEN","node":"$NODE",
 "keyFile":"$CONF_DIR/museai.key","confDir":"$CONF_DIR/conf","tunnelName":"freevpn-$NODE"}
EOF
) kill-switch on || echo "kill switch failed (are you root?)" >&2
    fi
    echo "museai tunnel up"
    ;;
  down)
    "$CLIENT_BIN" kill-switch off 2>/dev/null || true
    wg-quick down "freevpn-$(get node)" 2>/dev/null || true
    echo "museai tunnel down"
    ;;
  status)
    TUN="freevpn-$(get node)"
    echo "--- tunnel:"; wg show "$TUN" 2>/dev/null | sed -n '1,12p' || echo "not up"
    echo "--- exit ip:"; curl -s --max-time 10 https://api.ipify.org || echo "(no answer)"
    echo "--- usage (control plane):"
    curl -s --cacert /etc/freevpn/ca.crt -H "Authorization: Bearer $(get token)" \
      "$(get controlUrl)/v1/account/usage" || true
    echo
    ;;
  *)
    echo "usage: museai-client.sh up|down|status" >&2; exit 2;;
esac