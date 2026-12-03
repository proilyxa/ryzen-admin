# Features

Detailed description of what Ryzen Admin does. Fan control has its own page:
[fan-control.md](fan-control.md). The Russian guide ([ru/guide.md](ru/guide.md)) covers
the same features plus the HTTP API.

- [Power limits](#power-limits)
- [Reconcile](#reconcile)
- [Factory values](#factory-values)
- [Benchmark](#benchmark)
- [Undervolt (Curve Optimizer)](#undervolt-curve-optimizer)
- [CPU frequency](#cpu-frequency)
- [Limitations](#limitations)

## Power limits

The Control tab shows what the CPU actually runs with right now (STAPM / Fast / Slow PPT,
Tctl limit) and live readings. You can apply a preset or enter values by hand:

- built-in presets eco / balance / performance (15 / 35 / 54 W, editable) and your own
  presets;
- manual input of the main limits, plus every other RyzenAdj option under "Advanced".

The selected mode is remembered and applied again on service start. Bounds for every
field, the warning threshold, the reconcile interval and the UI language are set in
Settings. The built-in presets are sized for 35–54 W HS-class chips; on U-series or
handheld chips edit them first.

## Reconcile

Firmware (amd-pmf) can silently roll limits back, e.g. after sleep or a power source
change. Every interval (60 s by default, minimum 1 s, no upper bound) the service reads
`ryzenadj -i`, and if a value differs from the selected mode by more than 0.5, sends the
whole mode again. One read takes under 10 ms. With reconcile turned off, the mode is
still applied on service start.

- **Refused values.** A value the firmware does not accept is retried on every pass.
  After 3 failures in a row the page shows a "The firmware does not accept" banner
  with the requested and actual value (e.g. SoC TDC requested 20 A, actual 18 A); it disappears on the first pass where the value
  sticks.
- **Firmware caps.** Sometimes ryzenadj accepts a value without an error but the CPU
  holds less (on the 8845HS `--tctl-temp=95` gives 89 °C). The service learns such caps
  per option and marks them "limited by firmware" instead of "not applied"; reconcile
  does not fight them. A learned cap is forgotten if the firmware later accepts more.
  In Settings → "Firmware ceilings" you can also set a cap by hand: it becomes the upper
  bound of that field and is never overwritten by learning.

To see the refusal banner in demo mode, start with
`RYZENADJ_FAKE=1 RYZENADJ_FAKE_REJECT=vrmsoc-current` (comma-separated option keys).

## Factory values

On the first start after a host boot, before applying anything, the service reads the
firmware limits with `ryzenadj --info` and stores them as this machine's factory values.
It tells a new boot from a service restart by comparing
`/proc/sys/kernel/random/boot_id` with the boot in which it last sent anything to
ryzenadj.

- Power, current and temperature values above factory are highlighted and need
  confirmation before they are applied. Presets apply without confirmation; the warning
  is shown while editing them.
- "Restore factory" applies the stored values without a reboot (STAPM, Fast, Slow,
  APU Slow, Tctl and VRM currents; zeros and out-of-bounds values are skipped). The mode
  then stays "Factory" and is held by reconcile like any preset.
- If you install over a running older version that did not track boots, factory values
  are read on the next host reboot; until then the warning uses the threshold from
  Settings (54 W by default).

## Benchmark

The Benchmark tab loads the CPU and shows whether it holds the selected limits and how
hot it gets. Choose the load, threads (all or one) and duration (1 / 5 / 15 minutes or a
custom one from 10 seconds).

- **Loads.** Built-in (always available, score in operations per second) or `stress-ng`
  (`stress-ng --cpu N --metrics-brief`, score in bogo ops/s). The Docker image includes
  `stress-ng`; for the native install run `apt install stress-ng` or set
  `STRESS_NG_PATH`.
- **Charts**, once a second: STAPM / Fast / Slow PPT power, Tctl, average core frequency
  (from `scaling_cur_freq`) and fan speed; current limits are drawn as dashed lines.
- **Result:** duration, average and peak power, max temperature, average frequency,
  score, stop reason, and the mode, limits and undervolt at start. The last 20 results
  are kept in `state.json` for comparing presets. Scores are comparable only between runs
  with the same load and threads.
- **Auto stop** when Tctl reaches a threshold (100 °C by default, 60–105 °C in Settings).
  Only one run at a time; stopping the service removes the load; closing the browser tab
  does not stop the run.

In demo mode the CPU is not loaded: power, temperature and frequency are simulated.

## Undervolt (Curve Optimizer)

The Undervolt tab sets Curve Optimizer offsets: all cores (`ryzenadj --set-coall`) and
iGPU (`--set-cogfx`), in steps, -30…0 by default (bounds in Settings, hard limit
-50…0). A negative offset lowers the voltage at the same frequency.

**An unstable offset freezes or reboots the whole host**, with every VM on it, and not
only under load but also when idle.

- **Test.** A marker is written to disk (`state.json`, `fsync` of the file and the
  directory), then the offset is sent and a benchmark on all threads starts (1 / 5 / 15
  minutes or custom, from 60 seconds). A finished run marks the offset "verified" and
  enables "Save". Stopped, overheated or failed runs leave it unsaved; the offset stays
  until reboot.
- **Apply and save** sends the values immediately and makes them the saved offset
  without a test (after a warning dialog). The saved offset shows whether it was verified.
- **How to tune.** Start with -5: Test, wait for the run to finish, Save. Then go 5 steps
  at a time. After the first crash go back 5 steps towards zero and watch the host for a
  day or two. Save your work in VMs before every test.
- **Saved offset** is sent on service start and again on every reconcile pass. The
  offset cannot be read back from the CPU, so the panel shows "sent to ryzenadj" and the
  time instead of a current value. "Reset undervolt" sends 0 / 0 and forgets the saved
  offset.
- **Presets.** "Save as preset" stores the field values under a name; a preset whose
  values passed Test is marked "verified". Presets export to and import from JSON;
  imported presets are always marked "not verified".
- **Encoding.** A negative offset is sent as `0x100000 + n` (e.g. -20 → `1048556`), as in
  Universal x86 Tuning Utility; see `EncodeCurveOffset` in
  `internal/ryzenadj/ryzenadj.go`. Per-core offsets (`--set-coper`) are not
  implemented.

### Crash-loop protection

Every offset is sent only after a marker is written to disk with `fsync`.

- **Failed test.** If the service starts and finds a test marker, the host went down
  during the test. That offset is not applied again; a dismissible banner says the
  attempt took the host down. Only the saved offset is ever applied on start.
- **Saved offset.** Before the saved offset is sent (on start, by "Save", "Apply and
  save", "Apply again" or applying a preset) a boot marker is written. It is removed
  after 10 minutes of uptime or a clean stop. If the next start still finds it, the
  saved offset is suspended: it is not sent on start or by reconcile, and a banner offers
  "Reset undervolt" and "Apply again" (if the host went down for another reason). The
  fields are pre-filled 5 steps closer to zero.

### Recovery after a late crash

A crash later than 10 minutes after the offset is sent is not caught: the marker is
already gone, and after a reboot the service sends the same offset again, so the host
can crash repeatedly. To recover (native install in `/root/applications/ryzen-admin`):

1. Get to the host console (monitor and keyboard, IPMI, or ssh in the first minutes
   after boot).
2. Stop the service and disable autostart: `cd /root/applications/ryzen-admin && ./stop.sh`.
   After the next reboot no offset is sent and the CPU runs on the factory curve.
3. Forget the saved offset: with the service stopped, set `"saved"` inside
   `"undervolt"` to `null` in `state.json` (next to the binary or in `DATA_DIR`). Or run
   `./start.sh` and immediately press "Reset undervolt".
4. Run `./start.sh` and tune again, starting 5 steps closer to zero.

## CPU frequency

The Clock tab controls core frequency through Linux cpufreq
(`/sys/devices/system/cpu/cpufreq/policyN`), without ryzenadj, writing to all policies
at once.

| Setting | What it does | Files |
|---|---|---|
| Clock ceiling | Cores do not go above it. From `amd_pstate_lowest_nonlinear_freq` (or `cpuinfo_min_freq`) to the highest boost frequency. | `scaling_max_freq` |
| Boost | Clocks above base while power and temperature allow. | `policyN/boost` and/or global `cpufreq/boost` |
| Profile | Performance (governor `performance`); Balanced, Saving, Max saving (`powersave` + EPP `balance_performance` / `balance_power` / `power`). Only options present on the machine are shown. | `scaling_governor`, `energy_performance_preference` |

- Frequency and power limits act independently; the stricter one wins under load.
- The selected values are applied on service start and restored by reconcile.
- On the first start in a host boot the service snapshots all policies; "Restore
  defaults" writes the snapshot back and stops managing frequency.
- Limit presets can carry `freq: {maxMHz?, boost?, profile?}`, applied on top of the
  Clock tab.
- Without cpufreq (a VM, another driver) the tab says it is unavailable.

## Limitations

- Linux x86_64 only. Windows is not supported yet: it would need another implementation
  of the `Adjuster` interface from `internal/ryzenadj` (calling `ryzenadj.exe` or
  libryzenadj).
- RyzenAdj cannot restore factory limits by itself. "Stop managing" stops managing and
  leaves the current limits until reboot; "Restore factory" applies the factory values
  read at boot.
- Curve Optimizer on Hawk Point (8845HS) is not officially documented in RyzenAdj. On
  the author's Ryzen 7 PRO 8845HS the SMU rejects `--set-coall` / `--set-cogfx` even with
  0 (AMD locks Curve Optimizer on this segment), so the Undervolt tab only shows the
  refusal there; the Clock tab (ceiling, boost, profile) is the practical alternative.
- Clock options (`*-clk`, `vcn`, `lclk`) often do not work on newer generations.
- If ryzenadj refuses an option on your CPU family, the UI shows the refusal for that
  parameter.
