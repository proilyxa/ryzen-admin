# Ryzen Admin

A web UI for AMD Ryzen power limits on Linux, built on
[RyzenAdj](https://github.com/FlyGoat/RyzenAdj). One Go binary with an embedded React
frontend: open `http://<host>:3007`, see what the CPU runs with right now and change it.

Русская версия: [README.ru.md](README.ru.md)

![Control tab: presets and current limits](docs/screenshots/control.webp)

## Features

- **Power limits:** presets eco / balance / performance, your own presets, and manual input of every RyzenAdj option.
- **Reconcile:** re-applies the selected mode when the firmware rolls limits back, e.g. after sleep.
- **Factory values:** reads the firmware limits at boot, warns above them, restores them without a reboot.
- **Benchmark:** built-in load or `stress-ng`, live charts, auto stop on temperature, history for comparing presets.
- **Undervolt (Curve Optimizer):** all-core and iGPU offsets with crash-loop protection.
- **CPU frequency:** clock ceiling, boost and profile (governor + EPP) through cpufreq.
- **Fan curves** through hwmon, per channel; **UI in English and Russian**, works offline.

Details: [docs/features.md](docs/features.md).

<table>
  <tr>
    <td width="50%"><img src="docs/screenshots/benchmark.webp" alt="Benchmark"><br><sub>Benchmark</sub></td>
    <td width="50%"><img src="docs/screenshots/fan.webp" alt="Fan, custom curve"><br><sub>Fan: custom curve</sub></td>
  </tr>
  <tr>
    <td width="50%"><img src="docs/screenshots/frequency.webp" alt="CPU frequency"><br><sub>CPU frequency</sub></td>
    <td width="50%"><img src="docs/screenshots/undervolt.webp" alt="Undervolt"><br><sub>Undervolt</sub></td>
  </tr>
</table>

<img src="docs/screenshots/mobile.webp" alt="Mobile view" width="240">

## Supported hardware

- Mobile Ryzen CPUs that RyzenAdj v0.19.0 supports: Raven Ridge, Picasso, Dali, Renoir, Lucienne, Cezanne, Van Gogh (Steam Deck), Rembrandt, Mendocino, Phoenix, Hawk Point, Dragon Range, Krackan Point, Strix Point, Strix Halo, Fire Range ([list](https://github.com/FlyGoat/RyzenAdj/wiki/Supported-Models)).
- Desktop Ryzen (AM4/AM5) is not supported by RyzenAdj.
- Tested only on a Ryzen 7 PRO 8845HS (Hawk Point); on other families the UI reports options the firmware refuses.
- Linux x86_64 only. Windows is not supported yet.

## Warning

- **Use at your own risk.** This changes CPU power, current, temperature and voltage parameters.
- **An unstable undervolt freezes or reboots the whole host**, with every VM on it, even when idle.
- **There is no authentication.** Use it only in a trusted LAN; never expose port 3007 to the internet.

## Install

Both ways run as root on the host with the Ryzen CPU. ryzenadj needs `/dev/mem` (kernel
parameter `iomem=relaxed`) or the `ryzen_smu` module, see
[docs/troubleshooting.md](docs/troubleshooting.md).

### Docker Compose

Save as `docker-compose.yml` in an empty directory (e.g. `/opt/ryzen-admin`):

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

```bash
docker compose up -d
```

Update: `docker compose pull && docker compose up -d`. If you control fans, prefer the
native install ([why](docs/fan-control.md#docker-and-fans)).

### Native (systemd)

Download the tarball from [GitHub Releases](https://github.com/proilyxa/ryzen-admin/releases)
(it includes a matching `ryzenadj`) and run `install.sh`:

```bash
VER=v0.1.0   # the release you want
curl -fLO "https://github.com/proilyxa/ryzen-admin/releases/download/$VER/ryzen-admin-$VER-linux-amd64.tar.gz"
mkdir -p /root/applications
tar -xzf "ryzen-admin-$VER-linux-amd64.tar.gz" -C /root/applications
/root/applications/ryzen-admin/install.sh
```

Update: extract the new tarball over the same directory and run `install.sh` again
(`.env` and `state.json` are kept). Uninstall: `./uninstall.sh` in that directory.
Building and deploying yourself: [docs/deploy.md](docs/deploy.md).

Then open `http://<host>:3007`.

## Demo

Simulated hardware, nothing on the machine is touched:

```bash
docker run --rm -p 3007:3007 -e RYZENADJ_FAKE=1 ghcr.io/proilyxa/ryzen-admin:latest
```

## Configuration

Environment variables, or `.env` next to the binary ([template](deploy/.env.example)).
Everything else is set in the web UI and stored in `state.json`.

| Variable | Default | Description |
|---|---|---|
| `ADDR` | `:3007` | HTTP listen address |
| `DATA_DIR` | directory of the binary (`/data` in the image) | where `state.json` is stored |
| `RYZENADJ_PATH` | next to the binary, then `PATH` | path to `ryzenadj` |
| `RYZENADJ_FAKE` | unset | `1` enables demo mode |
| `RYZENADJ_FAKE_REJECT` | unset | demo only: comma-separated option keys the simulated ryzenadj refuses |
| `STRESS_NG_PATH` | `PATH` | path to `stress-ng` for the benchmark |

## Documentation

- [Features](docs/features.md) — reconcile, factory values, benchmark, undervolt and recovery, frequency, limitations
- [Fan control](docs/fan-control.md) — it87 driver, channels, modes, safety
- [Troubleshooting](docs/troubleshooting.md) — `/dev/mem` access, firmware refusals and caps
- [Deploy](docs/deploy.md) — build and deploy over ssh/rsync
- [Development](docs/development.md) — commands, Dockerfile, CI and releases, updating ryzenadj
- [Подробное руководство на русском](docs/ru/guide.md) — all features and the HTTP API

## License

[MIT](LICENSE). [RyzenAdj](https://github.com/FlyGoat/RyzenAdj) is LGPL-3.0; the `ryzenadj`
binary is built separately from unmodified upstream source and run as an external program, not linked.
