#!/bin/sh
# Installs Ryzen Admin as a systemd service from this script's directory and starts it.
# The ryzen-admin and ryzenadj binaries and .env must sit next to it (without .env,
# .env.example is copied). Re-running updates the unit and restarts the service, which is
# how a new binary is deployed.
set -eu
SERVICE=ryzen-admin
DIR=$(cd "$(dirname "$0")" && pwd)
UNIT=/etc/systemd/system/$SERVICE.service

[ "$(id -u)" = 0 ] || { echo "root required (ryzenadj writes to the SMU via /dev/mem)" >&2; exit 1; }
[ -f "$DIR/ryzen-admin" ] || { echo "binary not found: $DIR/ryzen-admin" >&2; exit 1; }
[ -f "$DIR/ryzenadj" ] || { echo "binary not found: $DIR/ryzenadj" >&2; exit 1; }
chmod +x "$DIR/ryzen-admin" "$DIR/ryzenadj"

# ryzenadj links against libpci3; Proxmox 9 usually has it already.
if ldd "$DIR/ryzenadj" 2>/dev/null | grep -q 'not found'; then
	echo "ryzenadj cannot find libraries:" >&2
	ldd "$DIR/ryzenadj" | grep 'not found' >&2
	echo "install them (usually: apt install libpci3) and run install.sh again" >&2
	exit 1
fi

if [ ! -f "$DIR/.env" ]; then
	[ -f "$DIR/.env.example" ] || { echo "neither $DIR/.env nor $DIR/.env.example exists" >&2; exit 1; }
	cp "$DIR/.env.example" "$DIR/.env"
	echo "created $DIR/.env from .env.example"
fi

cat > "$UNIT" <<UNIT
[Unit]
Description=Ryzen Admin (RyzenAdj power limits web panel)
After=network-online.target
Wants=network-online.target

[Service]
User=root
WorkingDirectory=$DIR
ExecStart=$DIR/ryzen-admin
# After any stop, including a crash, hand the fans back to the chip (BIOS curve from state.json).
ExecStopPost=$DIR/ryzen-admin fan-restore
Restart=on-failure
RestartSec=5

[Install]
WantedBy=multi-user.target
UNIT

systemctl daemon-reload
systemctl enable "$SERVICE"
systemctl restart "$SERVICE"
sleep 1
systemctl --no-pager status "$SERVICE" | head -5
grep '^ADDR=' "$DIR/.env" || true
