#!/bin/sh
# Removes the systemd service. The directory with the binaries, .env and state.json (presets,
# settings) is kept; delete it by hand. Applied limits stay until the host reboots.
set -eu
UNIT=/etc/systemd/system/ryzen-admin.service
systemctl disable --now ryzen-admin 2>/dev/null || true
rm -f "$UNIT"
systemctl daemon-reload
echo "service removed; data kept in $(cd "$(dirname "$0")" && pwd)"
