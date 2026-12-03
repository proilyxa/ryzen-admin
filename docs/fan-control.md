# Fan control

The Fan tab controls fans through Linux hwmon, without entering the BIOS. Every channel
has its own mode, curve, sensor, BIOS snapshot, name and presets. Speed (rpm and %) and
sensor temperature are shown on the Control and Fan tabs and in benchmark charts.

## How channels are found

The service looks for every hwmon channel that has `fanN_input`, `pwmN` and
`pwmN_enable` (it8613 first, then any it87 chip, then the rest). A `pwmN` without
`fanN_input` is not treated as a fan. A channel whose rpm has never been above zero is
shown as "not connected".

- **Discovery happens only on service start** (`systemctl restart ryzen-admin`).
- **Fan IDs** are built from the chip `name` and the channel number, e.g. `it8613:2`,
  because the `hwmonN` number changes between boots. With two identical chips the second
  is `it8613-2:2`; which one is second is decided by the device path
  (`realpath /sys/class/hwmon/hwmonN/device`), and channel settings in `state.json`
  follow that path.
- On the AOOSTAR MACO this gives `it8613:2` (the CPU fan) and `it8613:3` (an empty
  header, "not connected").
- A channel whose mode was never chosen (by you or a limit preset) is left alone and
  stays "As in BIOS".
- In Docker, access to `/sys/class/hwmon` comes from `privileged: true`.

## it87 driver (ITE IT8613E)

On the AOOSTAR MACO the fan is on an ITE IT8613E Super I/O, which the mainline kernel
driver does not support. It needs the
[frankcrawford/it87](https://github.com/frankcrawford/it87) fork built with DKMS
(kernel headers required). Clone it into a directory named exactly `it87`: DKMS names
the module after the directory, and with another name (e.g. `it87-git`) the build fails.

On Proxmox VE (elsewhere use your distribution's `linux-headers-…` package):

```bash
apt install dkms git proxmox-headers-$(uname -r)
git clone https://github.com/frankcrawford/it87 ~/it87   # directory must be named it87
cd ~/it87 && ./dkms-install.sh                          # build and install via DKMS
modprobe it87 ignore_resource_conflict=1
# load on boot
echo it87 > /etc/modules-load.d/it87.conf
echo 'options it87 ignore_resource_conflict=1' > /etc/modprobe.d/it87.conf
grep -l it8613 /sys/class/hwmon/*/name                  # hwmonN with name = it8613
```

### Fan gone after a kernel update

DKMS rebuilds it87 for a new kernel by itself, but the build can fail (no headers for the
new kernel, or the fork does not build against it). Then the module is not loaded, the
fans disappear from hwmon, and the UI shows a "Fan driver is not loaded" banner. The BIOS
keeps controlling the fan with its own curve. To rebuild:

```bash
apt install proxmox-headers-$(uname -r)          # headers for the new kernel
dkms status it87                                 # which kernel the module is built for
cd ~/it87 && git pull && ./dkms-install.sh       # rebuild and reinstall
modprobe it87 ignore_resource_conflict=1
grep -l it8613 /sys/class/hwmon/*/name           # the fan is visible again
systemctl restart ryzen-admin                    # channels are found only on start
```

## Modes

Each fan has its own mode.

- **As in BIOS** — the chip's original automatic curve. On first detection of a channel
  the service saves a snapshot of it in `state.json` (start, slope, three points,
  hysteresis, temperature channel) and never overwrites it. The snapshot is taken only
  while the chip drives the channel itself (`pwmN_enable=2`) and the service has not
  written to it in this host boot; otherwise after the next reboot.
- **Chip curve** — your own start (PWM 0–255), slope (0–127) and three points
  (0–100 °C, ascending). The chip runs it on its own sensor; the service only writes
  the registers.
- **Custom curve** — 2–16 "temperature → speed" points, speed not decreasing with
  temperature. The service runs it every 2 s: smoothing (EMA, ~5 s), 2 °C hysteresis
  (speed goes down only after the temperature drops by more than 2 °C), linear between
  points, flat outside them. The sensor is part of the curve: CPU Tctl (default) or the
  chip's `temp1`…`temp3`.
- **Fixed** — a set percentage.

The curve editor supports dragging points with mouse or finger, adding a point by
clicking the line, deleting with a button or Delete, and arrow keys (1 step, 5 with
Shift); the table next to it is for exact input.

**Presets.** Named modes for one fan or shared. A limit preset can also set each fan
(a fan preset or "As in BIOS"); applying it switches the fans too. The selected mode of
every fan survives a service restart.

**IT8613E quirk.** The manual speed `pwmN` and the auto curve start `pwmN_auto_start`
share one register: writing a manual speed corrupts the BIOS curve start. That is why
"As in BIOS" always writes the whole snapshot of the channel back before setting
`pwmN_enable=2`.

## Safety

There is no minimum speed and no emergency threshold: "Custom curve" and "Fixed" run
exactly as set. What protects the hardware:

- If the mode's sensor cannot be read 3 times in a row, the fan is handed to the chip
  ("As in BIOS") with a banner; when the sensor recovers, the selected mode returns.
- Stopping the service hands the BIOS curve back to every channel it touched. On a
  crash systemd does the same: `install.sh` writes `ExecStopPost=… ryzen-admin
  fan-restore` into the unit (if `state.json` cannot be read, every channel in manual
  mode is handed to the chip).
- If hwmon rejects a mode or the chip does not take the fan, the fan runs at full speed
  and the write is retried every pass.
- The CPU throttles itself at its Tctl limit; after a host reboot the BIOS sets its own
  curve.

### Docker and fans

Docker has no `ExecStopPost`. After a container crash or `docker stop`, a fan in a
manual mode ("Custom curve", "Fixed") can stay at the last written speed until the
service starts again or the host reboots. If you control fans, prefer the
[native install](../README.md#native-systemd).

## Demo

With `RYZENADJ_FAKE=1` there are two simulated fans: `it8613:2` (rpm ≈ speed × 30,
rising with temperature in auto mode) and `it8613:3`, "not connected".
