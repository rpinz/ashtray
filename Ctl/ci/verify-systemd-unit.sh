#!/usr/bin/env bash
set -euo pipefail

unit="packaging/systemd/ashtray.service"
[[ -f "$unit" ]] || { echo "missing $unit" >&2; exit 1; }

for directive in \
  'StateDirectory=ashtray' \
  'ExecStart=/usr/local/bin/ashtray --home /var/lib/ashtray start --no-fork' \
  'ExecStartPost=/usr/bin/curl' \
  '/healthz' \
  'Restart=on-failure' \
  'KillSignal=SIGTERM' \
  'TimeoutStopSec=15s'; do
  grep -Fq -- "$directive" "$unit" || {
    echo "missing systemd directive: $directive" >&2
    exit 1
  }
done

if command -v systemd-analyze >/dev/null 2>&1; then
  if [[ -x /usr/local/bin/ashtray ]]; then
    systemd-analyze verify "$unit"
  else
    syntax_unit="$(mktemp --suffix=.service)"
    trap 'rm -f -- "$syntax_unit"' EXIT
    sed \
      -e 's|^ExecStart=.*|ExecStart=/bin/true|' \
      -e 's|^ExecStartPost=.*|ExecStartPost=/bin/true|' \
      "$unit" >"$syntax_unit"
    systemd-analyze verify "$syntax_unit"
  fi
fi

echo "Systemd unit contract passed: $unit"
