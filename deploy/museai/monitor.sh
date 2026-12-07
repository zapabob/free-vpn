#!/usr/bin/env bash
# monitor.sh — MuseAI tunnel health + usage watchdog.
# Intended for cron: */5 * * * * /usr/local/bin/monitor.sh
set -uo pipefail

CFG=/etc/freevpn/museai.json
STATE=/var/tmp/museai-monitor.state
TUN=freevpn-$(grep -o '"node"[^,}]*' "$CFG" | head -1 | cut -d'"' -f4)
NOW=$(date +%s)

handshake() { wg show "$TUN" 2>/dev/null | grep -c 'latest handshake' || true; }
transfer()  { wg show "$TUN" transfer 2>/dev/null | awk '{print $2+$3}' | paste -sd+ | bc 2>/dev/null || echo 0; }

if [ "$(handshake)" = "0" ]; then
  echo "$(date -Is) museai: NO HANDSHAKE - restarting tunnel" >&2
  systemctl restart freevpn-museai 2>/dev/null || /usr/local/bin/museai-connect up
  exit 1
fi

bytes=$(transfer)
if [ -f "$STATE" ]; then
  prev=$(cut -d' ' -f2 "$STATE")
  delta=$((bytes - prev))
  interval=$((NOW - $(cut -d' ' -f1 "$STATE")))
  rate=$(( delta / (interval > 0 ? interval : 1) ))
  echo "$(date -Is) museai: ok bytes=$bytes rate=${rate}B/s"
else
  echo "$(date -Is) museai: ok bytes=$bytes (first sample)"
fi
echo "$NOW $bytes" > "$STATE"