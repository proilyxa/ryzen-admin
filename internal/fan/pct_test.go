package fan_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"ryzen-admin/internal/fan"
)

// In chip auto IT8613E returns the curve start (30) in pwm2, not the duty — real host:
// temp3 75 °C, 2064 RPM, pwm2=30. So BIOS mode and chip curve report RPM but no percentage.
func TestPctNullWhileChipDrivesFan(t *testing.T) {
	root := hwmonFixture(t)
	writeAttr(t, root, "pwm2", "30")
	writeAttr(t, root, "fan2_input", "2064")
	writeAttr(t, root, "temp3_input", "75000")
	tctl := &tctlSource{v: 60}
	c, _ := newController(t, root, tctl, &clock{t: time.Unix(0, 0)})
	ctx := context.Background()

	chip := fan.Config{Mode: fan.ModeChip, Chip: &fan.ChipCurve{Start: 30, Slope: 24, Points: [3]float64{30, 40, 85}}}
	for _, cfg := range []fan.Config{{Mode: fan.ModeBIOS}, chip} {
		if err := c.Apply(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		c.Tick(ctx)
		st := c.Status()
		if st.Pct != nil {
			t.Errorf("%s: status.pct = %v, want null (chip does not report its duty)", cfg.Mode, *st.Pct)
		}
		if st.RPM == nil || *st.RPM != 2064 {
			t.Errorf("%s: status.rpm = %v, want 2064", cfg.Mode, st.RPM)
		}
		if rpm, p := c.Sample(); rpm == nil || *rpm != 2064 || p != nil {
			t.Errorf("%s: Sample = %v, %v; want 2064, null", cfg.Mode, rpm, p)
		}
	}

	if err := c.Apply(ctx, fan.Config{Mode: fan.ModeFixed, FixedPct: pct(40)}); err != nil {
		t.Fatal(err)
	}
	if st := c.Status(); st.Pct == nil || *st.Pct != 40 {
		t.Errorf("fixed 40 %%: status.pct = %v, want 40", st.Pct)
	}
	curve := []fan.Point{{TempC: 40, Pct: 20}, {TempC: 80, Pct: 60}}
	if err := c.Apply(ctx, fan.Config{Mode: fan.ModeCurve, Curve: curve}); err != nil {
		t.Fatal(err)
	}
	if _, p := c.Sample(); p == nil || *p != 40 { // 60 °C → 40 %
		t.Errorf("curve at 60 °C: Sample pct = %v, want 40", p)
	}
}

func TestFakeReportsStartInAuto(t *testing.T) {
	temp := 75.0
	dev := fan.NewFake(func() (float64, bool) { return temp, true })
	r, err := dev.Read()
	if err != nil {
		t.Fatal(err)
	}
	if r.Enable != 2 || r.PWM != 30 {
		t.Errorf("fake auto: enable %d pwm %d, want 2 / 30 (auto_start)", r.Enable, r.PWM)
	}
	if r.RPM < 1000 {
		t.Errorf("fake auto at 75 °C: rpm %v, want the fan spinning by its curve", r.RPM)
	}
}

type maxRec struct {
	mu  sync.Mutex
	got []float64
}

func (m *maxRec) add(v float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.got = append(m.got, v)
}

func (m *maxRec) list() []float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]float64(nil), m.got...)
}

func maxController(t *testing.T, root string, wrap func(fan.Device) fan.Device, tctl *tctlSource, rec *maxRec) *fan.Controller {
	t.Helper()
	dev, err := fan.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := dev.ReadAuto()
	if err != nil {
		t.Fatal(err)
	}
	if wrap != nil {
		dev = wrap(dev)
	}
	c := fan.NewController(dev, fan.Options{Tctl: tctl.read, Now: (&clock{t: time.Unix(0, 0)}).now, Log: quiet, OnMaxRPM: rec.add})
	c.SetBIOS(&fan.Snapshot{AutoCurve: snap, Chip: dev.Chip(), Channel: dev.Channel()})
	return c
}

func TestMaxRPMObservedOnlyAtFullDuty(t *testing.T) {
	root := hwmonFixture(t)
	tctl := &tctlSource{v: 50}
	rec := &maxRec{}
	c := maxController(t, root, nil, tctl, rec)
	ctx := context.Background()

	if st := c.Status(); st.MaxRPM != nil {
		t.Fatalf("unknown max: status.maxRpm = %v, want null", *st.MaxRPM)
	}
	writeAttr(t, root, "fan2_input", "3400") // chip auto: not 100 %
	c.Tick(ctx)
	if err := c.Apply(ctx, fan.Config{Mode: fan.ModeFixed, FixedPct: pct(60)}); err != nil {
		t.Fatal(err)
	}
	c.Tick(ctx)
	if st := c.Status(); st.MaxRPM != nil || len(rec.list()) != 0 {
		t.Fatalf("below 100 %%: maxRpm = %v, reported %v; want nothing", st.MaxRPM, rec.list())
	}

	if err := c.Apply(ctx, fan.Config{Mode: fan.ModeFixed, FixedPct: pct(100)}); err != nil {
		t.Fatal(err)
	}
	writeAttr(t, root, "fan2_input", "2900")
	c.Tick(ctx)
	writeAttr(t, root, "fan2_input", "2800")
	c.Tick(ctx)
	if st := c.Status(); st.MaxRPM == nil || *st.MaxRPM != 2900 {
		t.Errorf("fixed 100 %%: maxRpm = %v, want 2900", st.MaxRPM)
	}

	if err := c.Apply(ctx, fan.Config{Mode: fan.ModeFixed, FixedPct: pct(30)}); err != nil {
		t.Fatal(err)
	}
	writeAttr(t, root, "fan2_input", "3100") // 30 %: not counted
	c.Tick(ctx)
	if err := c.Apply(ctx, fan.Config{Mode: fan.ModeFixed, FixedPct: pct(100)}); err != nil {
		t.Fatal(err)
	}
	writeAttr(t, root, "fan2_input", "3050")
	c.Tick(ctx)
	if st := c.Status(); st.MaxRPM == nil || *st.MaxRPM != 3050 {
		t.Errorf("fixed 100 %% again: maxRpm = %v, want 3050", st.MaxRPM)
	}
	if got := rec.list(); len(got) == 0 || got[len(got)-1] != 3050 {
		t.Errorf("OnMaxRPM = %v, want last 3050", got)
	}
	for _, v := range rec.list() {
		if v != 2900 && v != 3050 {
			t.Errorf("OnMaxRPM reported %v: not a full-duty observation", v)
		}
	}
}

func TestMaxRPMKeepsKnownAndCountsFallbackFullSpeed(t *testing.T) {
	root := hwmonFixture(t)
	rec := &maxRec{}
	var dev *enableRefused
	c := maxController(t, root, func(d fan.Device) fan.Device { dev = &enableRefused{Device: d}; return dev }, &tctlSource{v: 50}, rec)
	c.SetMaxRPM(3000)
	ctx := context.Background()
	if st := c.Status(); st.MaxRPM == nil || *st.MaxRPM != 3000 {
		t.Fatalf("known max: maxRpm = %v, want 3000", st.MaxRPM)
	}

	dev.refuse.Store(true)
	_ = c.Apply(ctx, fan.Config{Mode: fan.ModeBIOS}) // enable=2 refused: 255
	if got := readAttr(t, root, "pwm2"); got != "255" {
		t.Fatalf("fallback: pwm2 = %s, want 255", got)
	}
	writeAttr(t, root, "fan2_input", "2950")
	c.Tick(ctx)
	if st := c.Status(); *st.MaxRPM != 3000 || len(rec.list()) != 0 {
		t.Errorf("2950 below known 3000: maxRpm = %v, reported %v", *st.MaxRPM, rec.list())
	}
	writeAttr(t, root, "fan2_input", "3120")
	c.Tick(ctx)
	if st := c.Status(); *st.MaxRPM != 3120 {
		t.Errorf("fallback 255 at 3120 rpm: maxRpm = %v, want 3120", *st.MaxRPM)
	}
	if got := rec.list(); len(got) != 1 || got[0] != 3120 {
		t.Errorf("OnMaxRPM = %v, want [3120]", got)
	}
}
