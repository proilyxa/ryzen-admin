# Ryzen Admin

Русская версия: [README.ru.md](README.ru.md) (more detailed: every feature, API and edge case).

A web UI for AMD Ryzen power and temperature limits on Linux, built on
[RyzenAdj](https://github.com/FlyGoat/RyzenAdj). It is a single Go binary (standard
library only) with an embedded React frontend. Open `http://<host>:3007` to see what
the CPU actually runs with right now (STAPM / Fast / Slow PPT, Tctl limit) and live
readings, and change it from the browser.

Built for and tested on a Ryzen 7 PRO 8845HS mini PC (AOOSTAR MACO) running Proxmox
VE; it should work on any Linux host with a CPU that RyzenAdj supports (see
[Requirements](#requirements)). Linux only for now, Windows is not supported.

## Features

- **Power limits.** Built-in presets eco / balance / performance (editable), your own
  presets, and manual input of the main limits plus all other RyzenAdj options under
  "Advanced". The selected mode is re-applied on service start.
- **Reconcile.** Firmware (amd-pmf) can silently roll limits back, e.g. after sleep.
  The service reads `ryzenadj -i` every 60 s (configurable) and re-applies the selected
  mode if it drifted. Values the firmware keeps refusing are shown in a banner; values
  the firmware caps lower than requested are learned as "firmware caps".
- **Factory values.** On the first start after a host boot, before applying anything,
  the service reads the firmware limits and remembers them as factory values. Power,
  current and temperature values above factory need confirmation; "Restore factory" applies them without a reboot.
- **Benchmark.** Built-in load or `stress-ng`, all threads or one, fixed or custom
  duration. Charts power, Tctl, average core frequency and fan speed once a second,
  stops automatically at a temperature threshold (100 °C by default) and keeps the
  last 20 results for comparing presets.
- **Undervolt (Curve Optimizer).** All-core (`--set-coall`) and iGPU (`--set-cogfx`)
  offsets, -30…0 by default (hard limit -50…0). "Test" applies the offset and runs a
  benchmark; only a passed test or an explicit "Apply and save" makes it the saved
  offset. Crash-loop protection: a marker is written to disk (with `fsync`) before
  every offset is sent; if the host goes down during a test or within 10 minutes after
  a saved offset is sent, the next start does not send that offset again and shows a
  banner instead.
- **CPU frequency.** Max frequency, boost on/off and profile (governor + EPP) through
  Linux cpufreq (`/sys/devices/system/cpu/cpufreq/policyN`), no ryzenadj involved.
- **Fan control.** Through hwmon (`fanN_input` + `pwmN` + `pwmN_enable`), every
  channel separately: "as in BIOS" (the chip's own curve, snapshotted on first
  detection), chip curve, your own curve (temperature to speed, run by the service
  every 2 s, sensor Tctl or chip `temp1`…`temp3`) or fixed speed. Designed for the
  ITE IT8613E with the out-of-tree it87 driver, see [Fan control](#fan-control).
- UI in Russian and English (Russian by default; switch in Settings), works without
  internet access (no CDNs, fonts are bundled).

## Warning

- **This changes CPU power, current, temperature and voltage parameters. Use at your
  own risk.** Values above what your platform is designed for can overheat or damage
  hardware.
- **An unstable undervolt freezes or reboots the whole host** (with every VM on it),
  not only under load but also when idle. Crash-loop protection only covers crashes
  within 10 minutes after the offset is sent; see the "Андервольт" section of
  [README.ru.md](README.ru.md) for recovery steps.
- **There is no authentication.** Anyone who can open the page can change CPU
  limits. Use it only in a trusted LAN; do not expose port 3007 to the internet or
  forward it on your router.

## Requirements

- Linux on x86_64 (linux/amd64 only).
- An AMD Ryzen mobile CPU that RyzenAdj v0.19.0 supports: Raven Ridge, Picasso, Dali,
  Renoir, Lucienne, Cezanne, Van Gogh (Steam Deck), Rembrandt, Mendocino, Phoenix,
  Hawk Point, Dragon Range, Krackan Point, Strix Point, Strix Halo, Fire Range (see the
  [RyzenAdj wiki](https://github.com/FlyGoat/RyzenAdj/wiki/Supported-Models)). Desktop
  Ryzen (AM4/AM5) is not supported by RyzenAdj. Ryzen Admin itself has only been tested
  on Hawk Point (Ryzen 7 PRO 8845HS); on other families some options may be refused by
  the firmware, which the UI reports per parameter.
- The built-in presets (eco 15 W, balance 35 W, performance 54 W) are sized for 35–54 W
  HS-class chips. On U-series or handheld chips edit them first; values above the
  factory limits read at boot ask for confirmation.
- Root: ryzenadj talks to the CPU's SMU either through `/dev/mem` (needs the kernel
  parameter `iomem=relaxed`, and no Secure Boot lockdown) or through the
  [ryzen_smu](https://github.com/amkillam/ryzen_smu) kernel module, which ryzenadj uses
  automatically when it is loaded.
- `libpci3` for the `ryzenadj` binary (usually already present; `apt install libpci3`).
- Optional: `stress-ng` for the second benchmark load (included in the Docker image).

## Installation

Two ways, both run as root on the host with the Ryzen CPU. First make sure ryzenadj can
reach the SMU (kernel parameter `iomem=relaxed` or the `ryzen_smu` module, see
[Requirements](#requirements) and [Troubleshooting](#troubleshooting-ryzenadj-cannot-access-devmem)).
Then open `http://<host>:3007`.

### Option 1: Docker Compose

The image `ghcr.io/proilyxa/ryzen-admin` is published by GitHub Actions: `latest` and
`vX.Y.Z` for releases, `main` for the current main branch. It already contains
`ryzenadj` and `stress-ng`.

Save this as `docker-compose.yml` in an empty directory (for example
`/opt/ryzen-admin`):

```yaml
services:
  ryzen-admin:
    # Prebuilt image from GitHub Packages. Update: `docker compose pull && docker compose up -d`.
    # A locally built image: RYZEN_ADMIN_IMAGE=ryzen-admin:local (in the environment or .env).
    image: ${RYZEN_ADMIN_IMAGE:-ghcr.io/proilyxa/ryzen-admin:latest}
    platform: linux/amd64
    container_name: ryzen-admin
    restart: unless-stopped
    # ryzenadj reaches the CPU's SMU through /dev/mem (or the ryzen_smu module), and fan
    # control writes to /sys/class/hwmon: both need full access to host devices.
    privileged: true
    ports:
      - "3007:3007"            # no password: never expose this port to the internet
    environment:
      ADDR: ":3007"
      DATA_DIR: "/data"        # state.json: presets, settings, selected mode
      # RYZENADJ_FAKE: "1"     # demo mode without hardware
    volumes:
      - ./data:/data
```

Then start it from that directory:

```bash
docker compose up -d
```

The container runs `privileged` (ryzenadj writes to the SMU through `/dev/mem`, fan
control writes to `/sys/class/hwmon`), publishes port 3007 and keeps `state.json` in
`./data` next to the compose file.

| Task | Command |
|---|---|
| Update | `docker compose pull && docker compose up -d` |
| Log | `docker compose logs -f` |
| Stop | `docker compose down` (applied limits stay until the host reboots) |
| Pin a version | `RYZEN_ADMIN_IMAGE=ghcr.io/proilyxa/ryzen-admin:v0.1.0` in `.env` next to the compose file |

If you control fans, prefer the native install: Docker has no `ExecStopPost`, so after a
container crash or `docker stop` a fan in a manual mode can stay at the last written
speed until the service starts again or the host reboots.

### Option 2: Native install with systemd

Every [GitHub Release](https://github.com/proilyxa/ryzen-admin/releases) has a tarball
`ryzen-admin-<version>-linux-amd64.tar.gz` with a `ryzen-admin` directory: the
`ryzen-admin` binary, a matching `ryzenadj` (v0.19.0, built in Debian trixie), the
scripts from `deploy/` and `.env.example`. The same binaries are also attached
separately, together with `SHA256SUMS`.

```bash
VER=v0.1.0   # the release you want
curl -fLO "https://github.com/proilyxa/ryzen-admin/releases/download/$VER/ryzen-admin-$VER-linux-amd64.tar.gz"
mkdir -p /root/applications
tar -xzf "ryzen-admin-$VER-linux-amd64.tar.gz" -C /root/applications   # creates /root/applications/ryzen-admin
/root/applications/ryzen-admin/install.sh
```

Any directory works. `install.sh` installs the systemd unit `ryzen-admin` (runs as
root from that directory), creates `.env` from `.env.example` on the first install and
(re)starts the service. The unit has `ExecStopPost=… ryzen-admin fan-restore`, which
hands fans back to the chip's BIOS curve after any stop or crash.

To update, extract the new tarball over the same directory and run `install.sh` again;
`.env` and `state.json` are not in the tarball and are kept.

In the install directory: `./stop.sh` stops the service and disables autostart,
`./start.sh` enables and starts it, `./uninstall.sh` removes the unit (binaries, `.env`
and `state.json` stay). Log: `journalctl -u ryzen-admin -f`.

Applied limits stay until the host reboots; after a reboot the firmware defaults are
back until the service applies the selected mode again.

To build the binaries yourself and deploy over ssh/rsync, see [deploy.md](deploy.md).

### Demo without hardware

`RYZENADJ_FAKE=1` simulates ryzenadj, cpufreq and two fans; nothing on the machine is
touched. With Docker:

```bash
docker run --rm -p 3007:3007 -e RYZENADJ_FAKE=1 ghcr.io/proilyxa/ryzen-admin:latest
```

From source (Go 1.26+ and Node.js 22+):

```bash
npm --prefix web ci && npm --prefix web run build   # frontend → internal/web/dist/app
RYZENADJ_FAKE=1 DATA_DIR=$(mktemp -d) go run .
# → http://localhost:3007, /healthz answers "ok"
```

Without the frontend build the service still starts, but serves a "frontend not built"
stub page (`internal/web/dist/index.html`); the API works.

## Configuration

Environment variables. With the native install they can go into `.env` next to the
binary (template: [deploy/.env.example](deploy/.env.example)); variables already set in
the environment take precedence over the file. Everything else (presets, bounds,
reconcile interval, language) is configured in the web UI and stored in `state.json`.

| Variable | Default | Description |
|---|---|---|
| `ADDR` | `:3007` | HTTP listen address |
| `DATA_DIR` | directory of the binary (`/data` in the image) | where `state.json` is stored |
| `RYZENADJ_PATH` | next to the binary, then `PATH` | path to `ryzenadj` |
| `RYZENADJ_FAKE` | unset | `1` enables demo mode |
| `RYZENADJ_FAKE_REJECT` | unset | demo only: comma-separated option keys the simulated ryzenadj refuses |
| `STRESS_NG_PATH` | `PATH` | path to `stress-ng` for the benchmark |

## Fan control

The service finds every hwmon channel that has `fanN_input`, `pwmN` and `pwmN_enable`
(it8613 first, then any it87 chip, then the rest). On the AOOSTAR MACO the fan is on an
ITE IT8613E Super I/O, which the mainline kernel driver does not support; it needs the
[frankcrawford/it87](https://github.com/frankcrawford/it87) fork built with DKMS. Clone
it into a directory named exactly `it87` (DKMS names the module after the directory).
On Proxmox VE (use the `linux-headers-…` package of your distribution elsewhere):

```bash
apt install dkms git proxmox-headers-$(uname -r)
git clone https://github.com/frankcrawford/it87 ~/it87
cd ~/it87 && ./dkms-install.sh
modprobe it87 ignore_resource_conflict=1
# load on boot
echo it87 > /etc/modules-load.d/it87.conf
echo 'options it87 ignore_resource_conflict=1' > /etc/modprobe.d/it87.conf
grep -l it8613 /sys/class/hwmon/*/name   # hwmonN with name = it8613
```

The service discovers fan channels only on start (`systemctl restart ryzen-admin`). If
the module fails to rebuild after a kernel update, the UI shows a "fan driver not
loaded" banner and the BIOS keeps controlling the fan. Rebuild steps, the IT8613E
register quirk and the safety rules are in the "Вентиляторы" section of
[README.ru.md](README.ru.md).

## Troubleshooting: ryzenadj cannot access /dev/mem

The UI shows a "ryzenadj unavailable" banner. Check by hand as root from the install
directory: `./ryzenadj -i` must print a `| Name | Value | Parameter |` table. If it does
not:

- add `iomem=relaxed` to the kernel command line (`GRUB_CMDLINE_LINUX_DEFAULT` in
  `/etc/default/grub` and `update-grub`, or on systemd-boot `/etc/kernel/cmdline` and
  `proxmox-boot-tool refresh`), reboot, check `cat /proc/cmdline`;
- or build and load the [ryzen_smu](https://github.com/amkillam/ryzen_smu) module;
- with Secure Boot the kernel is in lockdown mode and blocks `/dev/mem` even for root
  (`cat /sys/kernel/security/lockdown`, `mokutil --sb-state`): disable Secure Boot or
  sign the module with your MOK key.

Then `systemctl restart ryzen-admin`.

## Development

| What | Command |
|---|---|
| Frontend: install and build | `npm --prefix web ci && npm --prefix web run build` (writes to `internal/web/dist/app`) |
| Frontend: lint | `npm --prefix web run lint` |
| Frontend: dev server | `npm --prefix web run dev` (proxies `/api` to `$BACKEND`, default `http://localhost:3023`) |
| Go: checks | `go vet ./... && go test ./...` (work without the built frontend, using the stub) |
| Single test | `go test ./internal/core -run TestUndervolt` |
| Demo backend for the dev server | `RYZENADJ_FAKE=1 ADDR=:3023 DATA_DIR=$(mktemp -d) go run .` |
| Image (tests and frontend build run inside) | `docker build --platform linux/amd64 -t ryzen-admin:local .`, run it with `RYZEN_ADMIN_IMAGE=ryzen-admin:local docker compose up -d` |
| Native binaries | `docker build --platform linux/amd64 --target artifacts .` → `/dist`: `ryzen-admin-linux-amd64`, `ryzenadj` |

The frontend (`web/`) is Vite + React 19 + TypeScript + Tailwind CSS v4 +
[shadcn/ui](https://ui.shadcn.com). `npm --prefix web run build` output is embedded into
the Go binary (`embed`), so rebuild the binary after frontend changes. UI strings (ru / en)
are in `web/src/lib/dict.ts`.

The `Dockerfile` is multi-stage: `ryzenadj` v0.19.0 from source in Debian trixie →
frontend (`node:22`) → Go vet, tests and build with the embedded frontend → `artifacts`
(`/dist`) → runtime on `debian:trixie-slim` with `libpci3` and `stress-ng`.

CI: [.github/workflows/ci.yml](.github/workflows/ci.yml) runs Go and frontend checks on
every push and pull request; [.github/workflows/release.yml](.github/workflows/release.yml)
pushes the image `ghcr.io/proilyxa/ryzen-admin:main` on every push to `main`, and on a
`v*` tag pushes `:<tag>` and `:latest` and creates a GitHub Release with the binaries. `.forgejo/workflows/build.yml`
does the same for a Forgejo mirror (registry address from the repository variable
`REGISTRY`, token from the secret `REGISTRY_TOKEN`).

## Limitations

- Windows is not supported yet. It would need another implementation of the
  `Adjuster` interface from `internal/ryzenadj` (calling `ryzenadj.exe` or libryzenadj).
- RyzenAdj cannot restore factory limits by itself; "Do not manage" stops managing
  and leaves the current limits until reboot, "Restore factory" applies the factory
  values read at boot.
- Curve Optimizer on Hawk Point (8845HS) is not officially documented in RyzenAdj. On
  the author's Ryzen 7 PRO 8845HS the SMU rejects `--set-coall` / `--set-cogfx` even
  with 0 (AMD locks Curve Optimizer on this segment), so the Undervolt tab only shows
  the refusal there; the CPU frequency tab (max frequency, boost, profile) is the
  practical alternative. Per-core offsets (`--set-coper`) are not implemented.
- Clock options (`*-clk`, `vcn`, `lclk`) often do not work on newer generations.

## License

[MIT](LICENSE).

[RyzenAdj](https://github.com/FlyGoat/RyzenAdj) is licensed under LGPL-3.0. The
`ryzenadj` binary is built separately from its unmodified upstream source (stage
`ryzenadj` in the `Dockerfile`) and run as an external program; Ryzen Admin does not
link against it.
