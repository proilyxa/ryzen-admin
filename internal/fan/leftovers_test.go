package fan_test

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"ryzen-admin/internal/fan"
)

// readFails: reads always fail (EIO) while writes succeed.
type readFails struct {
	fan.Device
	fail   atomic.Bool
	writes atomic.Int32
}

var errRead = errors.New("fan2_input: input/output error")

func (d *readFails) Read() (fan.Reading, error) {
	if d.fail.Load() {
		return fan.Reading{}, errRead
	}
	return d.Device.Read()
}

func (d *readFails) WriteAuto(a fan.AutoCurve) error {
	d.writes.Add(1)
	return d.Device.WriteAuto(a)
}

// Otherwise a persistent read failure would alternate chip / 100 % every pass.
func TestReadFailureAfterGoodWriteIsNotRefusal(t *testing.T) {
	root := hwmonFixture(t)
	var dev *readFails
	c := wrapController(t, root, func(d fan.Device) fan.Device { dev = &readFails{Device: d}; return dev }, &tctlSource{v: 50})
	ctx := context.Background()
	if err := c.Apply(ctx, fan.Config{Mode: fan.ModeFixed, FixedPct: pct(62.75)}); err != nil {
		t.Fatal(err)
	}
	chipSharesRegister(t, root)

	dev.fail.Store(true)
	for _, cfg := range []fan.Config{
		{Mode: fan.ModeBIOS},
		{Mode: fan.ModeChip, Chip: &fan.ChipCurve{Start: 50, Slope: 16, Points: [3]float64{35, 50, 80}}},
	} {
		if err := c.Apply(ctx, cfg); err != nil {
			t.Fatalf("%s: write ok, read failed: Apply err = %v", cfg.Mode, err)
		}
		if got := readAttr(t, root, "pwm2_enable"); got != "2" {
			t.Fatalf("%s: pwm2_enable = %s, want 2 (not full speed)", cfg.Mode, got)
		}
		settled := dev.writes.Load()
		for range 3 {
			c.Tick(ctx)
		}
		if got := readAttr(t, root, "pwm2_enable"); got != "2" {
			t.Fatalf("%s after passes: pwm2_enable = %s, want 2", cfg.Mode, got)
		}
		if n := dev.writes.Load(); n != settled {
			t.Fatalf("%s: passes rewrote the chip curve %d times while reads fail", cfg.Mode, n-settled)
		}
	}
}

func TestChipSourceCurveIgnoresTctlFailure(t *testing.T) {
	root := hwmonFixture(t)
	tctl := &tctlSource{v: 50}
	clk := &clock{t: time.Unix(0, 0)}
	c, _ := newController(t, root, tctl, clk)
	ctx := context.Background()
	curve := []fan.Point{{TempC: 30, Pct: 20}, {TempC: 60, Pct: 80}}
	if err := c.Apply(ctx, fan.Config{Mode: fan.ModeCurve, Curve: curve, Source: fan.SourceChip3}); err != nil {
		t.Fatal(err)
	}
	tctl.set(0, errors.New("ryzenadj: no table"))
	for range fan.FailLimit + 2 {
		clk.add(2 * time.Second)
		c.Tick(ctx)
	}
	if fb := c.Status().Fallback; fb != nil {
		t.Fatalf("Tctl failed, chip3 fine: fallback = %+v, want none", fb)
	}
	if got := readAttr(t, root, "pwm2_enable"); got != "1" {
		t.Fatalf("Tctl failed, chip3 fine: pwm2_enable = %s, want 1 (curve keeps the fan)", got)
	}

	// Its own sensor is gone: back to BIOS.
	writeAttr(t, root, "temp3_input", "garbage")
	for range fan.FailLimit {
		clk.add(2 * time.Second)
		c.Tick(ctx)
	}
	if fb := c.Status().Fallback; fb == nil || fb.Reason != fan.ReasonTempUnavailable {
		t.Fatalf("chip3 lost: fallback = %+v, want temp_unavailable", fb)
	}
}

type panicOnRead struct {
	fan.Device
	panics atomic.Bool
}

func (d *panicOnRead) Read() (fan.Reading, error) {
	if d.panics.Load() {
		panic("hwmon driver bug")
	}
	return d.Device.Read()
}

func TestPanicInChipModeRetriesChipCurve(t *testing.T) {
	root := hwmonFixture(t)
	var dev *panicOnRead
	c := wrapController(t, root, func(d fan.Device) fan.Device { dev = &panicOnRead{Device: d}; return dev }, &tctlSource{v: 50})
	ctx := context.Background()
	chip := &fan.ChipCurve{Start: 50, Slope: 16, Points: [3]float64{35, 50, 80}}
	if err := c.Apply(ctx, fan.Config{Mode: fan.ModeChip, Chip: chip}); err != nil {
		t.Fatal(err)
	}
	if got := readAttr(t, root, "pwm2_auto_start"); got != "50" {
		t.Fatalf("chip curve: pwm2_auto_start = %s, want 50", got)
	}

	dev.panics.Store(true)
	c.Tick(ctx)
	if got := readAttr(t, root, "pwm2_auto_start"); got != "30" {
		t.Fatalf("after panic: pwm2_auto_start = %s, want 30 (BIOS snapshot)", got)
	}
	dev.panics.Store(false)
	if c.Status().Fallback == nil {
		t.Fatal("after panic: fallback = nil")
	}

	c.Tick(ctx)
	if got := readAttr(t, root, "pwm2_auto_start"); got != "50" {
		t.Fatalf("retry: pwm2_auto_start = %s, want 50 (chip curve again)", got)
	}
	if got := readAttr(t, root, "pwm2_enable"); got != "2" {
		t.Fatalf("retry: pwm2_enable = %s, want 2", got)
	}
	if fb := c.Status().Fallback; fb != nil {
		t.Fatalf("retry: fallback = %+v, want nil", fb)
	}
}

// twinChips creates two it8613 hwmons, each with a device link to its own platform device.
func twinChips(t *testing.T, hwA, hwB string) string {
	t.Helper()
	root := t.TempDir()
	devices := t.TempDir()
	for hw, dev := range map[string]string{hwA: "it87.2592", hwB: "it87.2608"} {
		dir := filepath.Join(root, hw)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(devices, dev), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(devices, dev), filepath.Join(dir, "device")); err != nil {
			t.Fatal(err)
		}
		for name, v := range map[string]string{"name": "it8613", "fan2_input": "900", "pwm2": "80", "pwm2_enable": "2", "mark": dev} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(v+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return root
}

func TestTwinChipIDsFollowDevicePath(t *testing.T) {
	ids := func(root string) map[string]string {
		devs, err := fan.DiscoverAll(root)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, d := range devs {
			out[d.ID()] = filepath.Base(d.Path())
		}
		return out
	}
	boot1 := ids(twinChips(t, "hwmon3", "hwmon5")) // it87.2592 is hwmon3
	boot2 := ids(twinChips(t, "hwmon7", "hwmon1")) // the other way round after a kernel update
	want := map[string]string{"it8613:2": "it87.2592", "it8613-2:2": "it87.2608"}
	if !maps.Equal(boot1, want) || !maps.Equal(boot2, want) {
		t.Fatalf("ids: boot1 %v, boot2 %v, want %v in both", boot1, boot2, want)
	}
}

func TestRestoreBIOSIgnoresSnapshotOfOtherDevice(t *testing.T) {
	root := twinChips(t, "hwmon3", "hwmon5")
	devs, err := fan.DiscoverAll(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(devs) != 2 {
		t.Fatalf("devices = %d, want 2", len(devs))
	}
	other := fan.Snapshot{AutoCurve: fan.AutoCurve{Start: 99}, Chip: "it8613", Channel: 2, Device: devs[1].Path()}
	// The fixture has no pwm2_auto_*: writing a foreign curve would fail with ErrNoChipCurve.
	if err := fan.RestoreBIOS(devs[0], &other); err != nil {
		t.Fatalf("foreign snapshot must be skipped (only pwm2_enable=2): %v", err)
	}
	own := other
	own.Device = devs[0].Path()
	if err := fan.RestoreBIOS(devs[0], &own); !errors.Is(err, fan.ErrNoChipCurve) {
		t.Fatalf("own snapshot: err = %v, want ErrNoChipCurve (written)", err)
	}
}

func TestUnverifiedHandoffCheckedOnNextRead(t *testing.T) {
	root := hwmonFixture(t)
	var dev *readFails
	c := wrapController(t, root, func(d fan.Device) fan.Device { dev = &readFails{Device: d}; return dev }, &tctlSource{v: 50})
	ctx := context.Background()
	if err := c.Apply(ctx, fan.Config{Mode: fan.ModeFixed, FixedPct: pct(62.75)}); err != nil {
		t.Fatal(err)
	}
	chipSharesRegister(t, root)

	dev.fail.Store(true)
	if err := c.Apply(ctx, fan.Config{Mode: fan.ModeBIOS}); err != nil {
		t.Fatal(err)
	}
	// In fact the chip did not take the fan, and there was no way to read that.
	writeAttr(t, root, "pwm2_enable", "1")
	writeAttr(t, root, "pwm2", "30")
	c.Tick(ctx) // reads still fail: nothing to verify with
	settled := dev.writes.Load()

	dev.fail.Store(false)
	c.Tick(ctx)
	enable, pwm := readAttr(t, root, "pwm2_enable"), readAttr(t, root, "pwm2")
	if dev.writes.Load() == settled && !(enable == "1" && pwm == "255") {
		t.Fatalf("first good read showed pwm2_enable=1: no new hand-off and no full speed (enable %s, pwm %s)", enable, pwm)
	}
	if enable != "2" && pwm != "255" {
		t.Fatalf("after re-check: pwm2_enable = %s, pwm2 = %s, want the chip (2) or full speed", enable, pwm)
	}
}
