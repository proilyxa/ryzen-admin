# Deploy

Copy-paste blocks to build and deploy from a clone of this repository. Run them from
the repository root. In each block set `TARGET` (directory on the host) and `HOSTS`
(ssh host names from your `~/.ssh/config`, comma-separated). Everything is built
locally in Docker; nothing is compiled on the host.

If you do not need to build yourself, use the prebuilt binaries from GitHub Releases
(see [Native (systemd)](../README.md#native-systemd) in the README).

## Native install (systemd, no Docker, recommended)

Builds the Docker stage `artifacts` (Go binary `ryzen-admin-linux-amd64` and
`ryzenadj` v0.19.0 built in Debian trixie against glibc and libpci3 of Proxmox VE 9 /
Debian 13), copies them together with the scripts and `.env.example` to `TARGET` and
runs `install.sh`: it installs the systemd service `ryzen-admin` (runs as root, paths
point to this directory) and (re)starts it. `.env` is created from the example only on
the first install (port `ADDR=:3007`); `state.json` with presets and settings lives next
to the binary. Running the block again updates the binaries; the selected mode is
applied again on service start.

```bash
REPO="$(pwd)"                          # repository root
TARGET="/root/applications/ryzen-admin"
HOSTS="my-host"

cd "$REPO" && rm -rf bin/deploy && mkdir -p bin/deploy && \
docker build --platform linux/amd64 --target artifacts -t ryzen-admin-artifacts . && \
cid=$(docker create --platform linux/amd64 ryzen-admin-artifacts) && \
docker cp "$cid:/dist/." bin/deploy/ && docker rm "$cid" >/dev/null && \
mv bin/deploy/ryzen-admin-linux-amd64 bin/deploy/ryzen-admin && \
cp deploy/install.sh deploy/start.sh deploy/stop.sh deploy/uninstall.sh deploy/.env.example bin/deploy/ && \
for h in ${HOSTS//,/ }; do
  echo "==> $h:$TARGET"
  ssh "$h" "mkdir -p '$TARGET'" && \
  rsync -rlpt --info=progress2 bin/deploy/ "$h:$TARGET/" && \
  ssh "$h" "'$TARGET/install.sh'"
done
```

> On an ARM Mac the build runs under amd64 emulation; the first builds take several
> minutes. The same two binaries are attached to every GitHub Release
> (`ryzen-admin-linux-amd64`, `ryzenadj`): you can download them, rename
> `ryzen-admin-linux-amd64` to `ryzen-admin` and put them into `bin/deploy/` instead of
> building.
>
> On the host, from `TARGET`:
> `./stop.sh` stops the service and disables autostart, `./start.sh` enables and starts
> it, `./uninstall.sh` removes the service (binaries, `.env` and `state.json` stay).
> Applied limits stay until the host reboots.
> Port: `ADDR` in `.env`, then `systemctl restart ryzen-admin`.
> Log: `journalctl -u ryzen-admin -f`.

## docker compose on a host with Docker

Copies `docker-compose.yml` to `TARGET`, writes `.env` there with the image to pull and
starts the stack. Docker is not installed on Proxmox VE by default; on Proxmox the native
block above is recommended.

```bash
REPO="$(pwd)"                          # repository root
IMAGE="ghcr.io/proilyxa/ryzen-admin:latest"
TARGET="/opt/ryzen-admin"
HOSTS="my-host"

for h in ${HOSTS//,/ }; do
  echo "==> $h:$TARGET"
  ssh "$h" "mkdir -p '$TARGET'" && \
  rsync -a --info=progress2 "$REPO/docker-compose.yml" "$h:$TARGET/" && \
  ssh "$h" "cd '$TARGET' && echo 'RYZEN_ADMIN_IMAGE=$IMAGE' > .env && docker compose pull && docker compose up -d --force-recreate"
done
```

> `RYZEN_ADMIN_IMAGE` in `.env` next to `docker-compose.yml` selects the image; without it
> compose pulls `ghcr.io/proilyxa/ryzen-admin:latest`. A locally built image:
> `docker build --platform linux/amd64 -t ryzen-admin:local .` and
> `RYZEN_ADMIN_IMAGE=ryzen-admin:local`.
> Update later: `cd /opt/ryzen-admin && docker compose pull && docker compose up -d`.
> Do not run the native service and the container at the same time: both take port 3007
> and fight over the limits.
