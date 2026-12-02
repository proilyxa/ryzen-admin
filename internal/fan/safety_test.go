package fan_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ryzen-admin/internal/fan"
)

// enableRefused: hwmon rejects pwm2_enable=2. As on a real IT8613E, writing the auto-curve
// in manual mode has already set the speed to the curve start (≈12 %).
type enableRefused struct {
	fan.Device
	refuse atomic.Bool
	writes atomic.Int32
}

var errEnable = errors.New("pwm2_enable: input/output error")

func (d *enableRefused) WriteAuto(a fan.AutoCurve) error {
	d.writes.Add(1)
	if d.refuse.Load() {
		_ = d.Device.SetManual(a.Start) // _auto_start written while enable=1
		return errEnable
	}
	return d.Device.WriteAuto(a)
}

func (d *enableRefused) SetAuto() error {
	d.writes.Add(1)
	if d.refuse.Load() {
		return errEnable
	}
	return d.Device.SetAuto()
}

func wrapController(t *testing.T, root string, wrap func(fan.Device) fan.Device, tctl *tctlSource) *fan.Controller {
	t.Helper()
	dev, err := fan.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := dev.ReadAuto()
	if err != nil {
		t.Fatal(err)
	}
	w := wrap(dev)
	c := fan.NewController(w, fan.Options{Tctl: tctl.read, Now: (&clock{t: time.Unix(0, 0)}).now, Log: quiet, Interval: 5 * time.Millisecond})
	c.SetBIOS(&fan.Snapshot{AutoCurve: snap, Chip: dev.Chip(), Channel: dev.Channel()})
	return c
}

// The fan must not stay at the curve start (≈12 %).
func TestRestoreFailureRetriedUntilChipHasFan(t *testing.T) {
	root := hwmonFixture(t)
	var dev *enableRefused
	c := wrapController(t, root, func(d fan.Device) fan.Device { dev = &enableRefused{Device: d}; return dev }, &tctlSource{v: 50})
	ctx := context.Background()
	if err := c.Apply(ctx, fan.Config{Mode: fan.ModeFixed, FixedPct: pct(62.75)}); err != nil {
		t.Fatal(err)
	}
	chipSharesRegister(t, root)

	dev.refuse.Store(true)
	if err := c.Apply(ctx, fan.Config{Mode: fan.ModeBIOS}); err == nil {
		t.Fatal("BIOS with enable refused: want an error")
	}
	if got := readAttr(t, root, "pwm2"); got != "255" {
		t.Fatalf("enable refused: pwm2 = %s, want 255 (not the curve start 30)", got)
	}
	before := dev.writes.Load()
	c.Tick(ctx)
	if dev.writes.Load() == before {
		t.Fatal("next pass did not retry handing the fan to the chip")
	}
	if got := readAttr(t, root, "pwm2"); got != "255" {
		t.Fatalf("retry refused: pwm2 = %s, want 255", got)
	}

	dev.refuse.Store(false)
	c.Tick(ctx)
	if got := readAttr(t, root, "pwm2_enable"); got != "2" {
		t.Fatalf("enable accepted: pwm2_enable = %s, want 2", got)
	}
	if got := readAttr(t, root, "pwm2_auto_start"); got != "30" {
		t.Errorf("enable accepted: pwm2_auto_start = %s, want 30", got)
	}
	settled := dev.writes.Load()
	c.Tick(ctx)
	if dev.writes.Load() != settled {
		t.Error("chip has the fan (enable=2), but the pass keeps rewriting the curve")
	}
}

type panicky struct {
	fan.Device
	panics atomic.Bool
}

func (d *panicky) SetManual(pwm int) error {
	if d.panics.Load() {
		panic("hwmon driver bug")
	}
	return d.Device.SetManual(pwm)
}

// The mutex must not stay locked and no manual speed may remain.
func TestPanicInLoopRestoresBIOS(t *testing.T) {
	root := hwmonFixture(t)
	var dev *panicky
	c := wrapController(t, root, func(d fan.Device) fan.Device { dev = &panicky{Device: d}; return dev }, &tctlSource{v: 50})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := c.Apply(ctx, fan.Config{Mode: fan.ModeFixed, FixedPct: pct(62.75)}); err != nil {
		t.Fatal(err)
	}
	chipSharesRegister(t, root)

	dev.panics.Store(true)
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	deadline := time.Now().Add(15 * time.Second)
	for readAttr(t, root, "pwm2_enable") != "2" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := readAttr(t, root, "pwm2_enable"); got != "2" {
		t.Fatalf("after panic: pwm2_enable = %s, want 2", got)
	}
	if got := readAttr(t, root, "pwm2_auto_start"); got != "30" {
		t.Errorf("after panic: pwm2_auto_start = %s, want 30", got)
	}
	if c.Status().Fallback == nil {
		t.Error("after panic: status.fallback = nil")
	}

	dev.panics.Store(false)
	applied := make(chan error, 1)
	go func() { applied <- c.Apply(ctx, fan.Config{Mode: fan.ModeFixed, FixedPct: pct(62.75)}) }()
	select {
	case err := <-applied:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Apply blocked after a panic: mutex left locked")
	}
	cancel()
	<-done
}

// E.g. a PUT /api/fan/mode that missed the shutdown.
func TestApplyAfterStopDoesNotWrite(t *testing.T) {
	root := hwmonFixture(t)
	c, _ := newController(t, root, &tctlSource{v: 50}, &clock{t: time.Unix(0, 0)})
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { c.Run(ctx) })
	cancel()
	wg.Wait()

	if err := c.Apply(context.Background(), fan.Config{Mode: fan.ModeFixed, FixedPct: pct(62.75)}); err == nil {
		t.Error("Apply after stop: want an error")
	}
	c.Tick(context.Background())
	if got := readAttr(t, root, "pwm2_enable"); got != "2" {
		t.Errorf("Apply after stop: pwm2_enable = %s, want 2", got)
	}
}

// No pwmN_auto_* and no BIOS snapshot: Apply fails, but the fan must not stay at the
// previous manual speed.
func TestChipCurveFailureHandsFanToChip(t *testing.T) {
	root := hwmonFixture(t)
	for _, name := range []string{"start", "slope", "point1_temp", "point1_temp_hyst", "point2_temp", "point3_temp", "channels_temp"} {
		if err := os.Remove(filepath.Join(root, "hwmon6", "pwm2_auto_"+name)); err != nil {
			t.Fatal(err)
		}
	}
	dev, err := fan.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	c := fan.NewController(dev, fan.Options{Tctl: (&tctlSource{v: 50}).read, Log: quiet, Interval: 5 * time.Millisecond})
	ctx := context.Background()
	if err := c.Apply(ctx, fan.Config{Mode: fan.ModeFixed, FixedPct: pct(40)}); err != nil {
		t.Fatal(err)
	}
	if got := readAttr(t, root, "pwm2_enable"); got != "1" {
		t.Fatalf("fixed: pwm2_enable = %s, want 1", got)
	}

	err = c.Apply(ctx, fan.Config{Mode: fan.ModeChip, Chip: &fan.ChipCurve{Start: 50, Slope: 16, Points: [3]float64{35, 50, 80}}})

	if err == nil {
		t.Error("chip curve without pwm2_auto_*: want an error")
	}
	if got := readAttr(t, root, "pwm2_enable"); got != "2" {
		t.Errorf("failed chip curve: pwm2_enable = %s, want 2 (fan handed to the chip)", got)
	}
}
