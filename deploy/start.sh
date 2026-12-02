#!/bin/sh
# Enables Ryzen Admin: starts it now and on every boot (the selected mode is applied automatically).
set -eu
systemctl enable --now ryzen-admin
systemctl --no-pager status ryzen-admin | head -3
