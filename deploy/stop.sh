#!/bin/sh
# Disables Ryzen Admin: stops it and keeps it from starting after reboot (start.sh re-enables).
# Limits already applied stay until the host reboots, then the factory values return.
# On stop the fans are handed back to the chip at once (BIOS curve).
set -eu
systemctl disable --now ryzen-admin
systemctl --no-pager status ryzen-admin | head -3 || true
