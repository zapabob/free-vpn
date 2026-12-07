#!/usr/bin/env bash
# museai-connect — systemd wrapper for the MuseAI tunnel.
# Called by freevpn-museai.service (ExecStart/ExecStop) and by cron directly.
set -euo pipefail
DIR=/opt/freevpn
CLIENT=$DIR/bin/freevpn-client
CFG=$DIR/museai.json

# The client writes its conf and installs the tunnel on Linux via wg-quick.
# The kill switch is installed separately (needs root, and the endpoint IP is
# only known after registration), so we re-derive it here.
endpoint_from_conf() {
  grep -h '^Endpoint' "$DIR/conf/freevpn-wg0.conf" 2>/dev/null | head -1 | awk '{print $3}' | cut -d: -f1
}

case "${1:-}" in
  up)
    "$CLIENT" -config "$CFG" connect
    echo "endpoint=$(endpoint_from_conf)"
    ;;
  down)
    "$CLIENT" -config "$CFG" disconnect || true
    "$CLIENT" -config "$CFG" kill-switch off || true
    ;;
  status)
    "$CLIENT" -config "$CFG" doctor || true
    ;;
  *)
    echo "usage: museai-connect up|down|status" >&2; exit 2;;
esac