# Troubleshooting

- [ryzenadj cannot access /dev/mem](#ryzenadj-cannot-access-devmem)
- [The firmware refuses or caps a value](#the-firmware-refuses-or-caps-a-value)

## ryzenadj cannot access /dev/mem

The UI shows a "ryzenadj is unavailable" banner, and the error text mentions `Unable to
init ryzenadj`, memory or `/dev/mem` access, or `no limits in output` (ryzenadj exited
without an error but did not print the limits table).

Check by hand as root from the install directory:

```bash
cd /root/applications/ryzen-admin && ./ryzenadj -i
```

It must print a `| Name | Value | Parameter |` table with numbers in `STAPM LIMIT`,
`PPT LIMIT FAST` and so on. If it does not:

- **`iomem=relaxed`.** By default the kernel does not allow reading physical memory
  through `/dev/mem`, and without the ryzen_smu module that is how ryzenadj reads the
  table. Add `iomem=relaxed` to the kernel command line: to `GRUB_CMDLINE_LINUX_DEFAULT`
  in `/etc/default/grub` and run `update-grub`, or (systemd-boot, e.g. Proxmox on ZFS) to
  `/etc/kernel/cmdline` and run `proxmox-boot-tool refresh`. Reboot and check
  `cat /proc/cmdline`.
- **ryzen_smu module** — an alternative to `/dev/mem`: ryzenadj uses it automatically
  when it is loaded (`lsmod | grep ryzen_smu`, directory `/sys/kernel/ryzen_smu_drv/`).
  Build it with DKMS from [ryzen_smu](https://github.com/amkillam/ryzen_smu) for the
  current kernel; kernel headers are required (`proxmox-headers-$(uname -r)` on
  Proxmox).
- **Secure Boot / lockdown.** With Secure Boot the kernel runs in lockdown mode and
  blocks `/dev/mem` even for root, and an unsigned ryzen_smu module will not load. Check
  `cat /sys/kernel/security/lockdown` (`[none]` means no lockdown) and
  `mokutil --sb-state`. Either disable Secure Boot in the BIOS or sign the module with
  your MOK key.

Then restart the service (`systemctl restart ryzen-admin`, or `docker compose restart`);
the banner disappears on the next page refresh.

`ryzenadj` also needs `libpci3` (usually already installed; `apt install libpci3`). The
Docker image includes it.

## The firmware refuses or caps a value

Not every option works on every CPU family. What you may see:

- **A refusal next to a field.** ryzenadj reported that the SMU rejected the option. The
  UI shows this per parameter; other options are still applied. Clock options
  (`*-clk`, `vcn`, `lclk`) often do not work on newer generations.
- **"The firmware does not accept" banner.** A value did not stick for 3 reconcile passes
  in a row. Reconcile keeps retrying it; the banner disappears on the first pass where
  the value sticks. If the value never sticks, lower it or set a manual ceiling.
- **"limited by firmware".** ryzenadj accepted the value, but the CPU holds less (on the
  8845HS `--tctl-temp=95` gives 89 °C). The service learns this ceiling and does not
  fight it. Learned and manual ceilings are in Settings → "Firmware ceilings".
- **Curve Optimizer refused.** On some chips the SMU rejects `--set-coall` /
  `--set-cogfx` even with 0 (e.g. the Ryzen 7 PRO 8845HS). The Undervolt tab then only
  shows the refusal; use the Clock tab (ceiling, boost, profile) instead.

More on reconcile and ceilings: [features.md](features.md#reconcile).
