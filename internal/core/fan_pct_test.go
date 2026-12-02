package core_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"ryzen-admin/internal/bench"
	"ryzen-admin/internal/core"
	"ryzen-admin/internal/fan"
	"ryzen-admin/internal/store"
)

// In BIOS mode pwm2 holds the curve start, not the duty cycle, so pct must be null.
func TestFanPctNullInChipModeAndInBench(t *testing.T) {
	root := fanFixture(t)
	setFanAttr(t, root, "pwm2", "30")
	setFanAttr(t, root, "fan2_input", "2064")
	opts := bench.Options{Fake: true, StressNgPath: filepath.Join(t.TempDir(), "none"), Second: 5 * time.Millisecond}
	s := runFanService(t, newFanStore(t), root, core.WithBootIDPath(writeBootID(t, "boot-1")), core.WithBench(opts))
	waitAttr(t, root, "pwm2_enable", "2")

	if f := s.svc.Status(context.Background()).Fan; f.Pct != nil || f.RPM == nil || *f.RPM != 2064 || f.Mode != fan.ModeBIOS {
		t.Errorf("bios: status.fan = %+v (pct %v), want pct null, rpm 2064", f, f.Pct)
	}
	if _, err := s.svc.BenchStart(context.Background(), bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 10}); err != nil {
		t.Fatal(err)
	}
	got := waitBench(t, s.svc)
	if len(got.Samples) == 0 {
		t.Fatal("no samples")
	}
	for i, p := range got.Samples {
		if p.FanRPM == nil || p.FanPct != nil {
			t.Fatalf("bios: sample %d fan = %v rpm, %v %%; want rpm, pct null", i, p.FanRPM, p.FanPct)
		}
	}

	if _, err := s.svc.SetFanMode(context.Background(), "it8613:2", core.FanModeRequest{Config: fan.Config{Mode: fan.ModeFixed, FixedPct: fixedPct(40)}}); err != nil {
		t.Fatal(err)
	}
	if f := s.svc.Status(context.Background()).Fan; f.Pct == nil || *f.Pct != 40 {
		t.Errorf("fixed 40: status.fan.pct = %v, want 40", f.Pct)
	}
}

func TestFanMaxRPMRememberedInState(t *testing.T) {
	root := fanFixture(t)
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	boot := writeBootID(t, "boot-1")
	first := runFanService(t, st, root, core.WithBootIDPath(boot))
	if f := first.svc.Status(context.Background()).Fan; f.MaxRPM != nil {
		t.Fatalf("unknown max: status.fan.maxRpm = %v, want null", *f.MaxRPM)
	}

	if _, err := first.svc.SetFanMode(context.Background(), "it8613:2", core.FanModeRequest{Config: fan.Config{Mode: fan.ModeFixed, FixedPct: fixedPct(100)}}); err != nil {
		t.Fatal(err)
	}
	waitAttr(t, root, "pwm2", "255")
	setFanAttr(t, root, "fan2_input", "3100")
	deadline := time.Now().Add(15 * time.Second)
	for st.Get().Fans["it8613:2"].MaxRPM != 3100 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := st.Get().Fans["it8613:2"].MaxRPM; got != 3100 {
		t.Fatalf("state fan.maxRpm = %v, want 3100", got)
	}
	setFanAttr(t, root, "fan2_input", "2900")
	time.Sleep(30 * time.Millisecond)
	if got := st.Get().Fans["it8613:2"].MaxRPM; got != 3100 {
		t.Errorf("lower observation lowered max: %v", got)
	}
	if f := first.svc.Status(context.Background()).Fan; f.MaxRPM == nil || *f.MaxRPM != 3100 {
		t.Errorf("status.fan.maxRpm = %v, want 3100", f.MaxRPM)
	}
	first.stop()

	reopened, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	setFanAttr(t, root, "fan2_input", "860")
	second := runFanService(t, reopened, root, core.WithBootIDPath(boot))
	if f := second.svc.Fan().Status; f.MaxRPM == nil || *f.MaxRPM != 3100 {
		t.Errorf("after restart: status.maxRpm = %v, want 3100", f.MaxRPM)
	}
}

func TestFallingCurveRejected(t *testing.T) {
	s := runFanService(t, newFanStore(t), fanFixture(t), core.WithBootIDPath(writeBootID(t, "boot-1")))
	falling := fan.Config{Mode: fan.ModeCurve, Curve: []fan.Point{{TempC: 40, Pct: 30}, {TempC: 72, Pct: 100}, {TempC: 84, Pct: 78}}}
	if _, err := s.svc.SetFanMode(context.Background(), "it8613:2", core.FanModeRequest{Config: falling}); !hasField(err, "curve.2.pct", "not_ascending") {
		t.Errorf("SetFanMode falling curve = %v, want curve.2.pct not_ascending", err)
	}
	if _, err := s.svc.CreateFanPreset("Падает", "", falling); !hasField(err, "curve.2.pct", "not_ascending") {
		t.Errorf("CreateFanPreset falling curve = %v, want curve.2.pct not_ascending", err)
	}
}
