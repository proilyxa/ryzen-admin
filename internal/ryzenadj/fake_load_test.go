package ryzenadj

import (
	"context"
	"testing"
	"time"

	"ryzen-admin/internal/limits"
)

// The clock is faked to avoid waiting.
func TestFakeLoadRaisesLiveTowardLimits(t *testing.T) {
	clock := time.Unix(1_000_000, 0)
	f := NewFake().(*fake)
	f.now = func() time.Time { return clock }
	var a Adjuster = NewSerialized(f, 0)

	ls, ok := a.(LoadSimulator)
	if !ok {
		t.Fatal("serialized fake must implement LoadSimulator")
	}
	read := func() Live {
		t.Helper()
		info, err := a.Info(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return info.Live
	}

	idle := read()
	if *idle.FastW > 45*0.95 || *idle.TctlC > 95*0.9 {
		t.Fatalf("idle too high: fast=%v tctl=%v", *idle.FastW, *idle.TctlC)
	}

	ls.SetLoad(true)
	clock = clock.Add(30 * time.Second)
	loaded := read()
	for name, got := range map[string]struct{ v, limit float64 }{
		"stapm": {*loaded.StapmW, 35}, "fast": {*loaded.FastW, 45}, "slow": {*loaded.SlowW, 35}, "tctl": {*loaded.TctlC, 95},
	} {
		if got.v < got.limit*0.93 || got.v > got.limit {
			t.Errorf("under load %s = %v, want close to limit %v", name, got.v, got.limit)
		}
	}

	ls.SetLoad(false)
	clock = clock.Add(60 * time.Second)
	after := read()
	if *after.FastW > 45*0.8 || *after.TctlC > 95*0.75 {
		t.Errorf("after load fast=%v tctl=%v, want back down", *after.FastW, *after.TctlC)
	}
}

// Under load Tctl is about 0.3 °C lower per all-core step; offsets never show in --info.
func TestFakeUndervoltLowersLoadedTemperature(t *testing.T) {
	loadedTctl := func(co float64) (float64, Info) {
		clock := time.Unix(1_000_000, 0)
		f := NewFake().(*fake)
		f.now = func() time.Time { return clock }
		f.limits["tctl-temp"] = 100 // limit above the heated temperature, so the difference shows
		if co != 0 {
			if _, err := f.Apply(context.Background(), limits.Set{Values: map[string]float64{"set-coall": co}}); err != nil {
				t.Fatal(err)
			}
		}
		f.SetLoad(true)
		clock = clock.Add(60 * time.Second)
		info, _ := f.Info(context.Background())
		return *info.Live.TctlC, info
	}
	base, _ := loadedTctl(0)
	under, info := loadedTctl(-20)
	if d := base - under; d < 4 || d > 8 {
		t.Fatalf("tctl base=%v under=%v: diff %v, want ≈6 (0.3 °C × 20)", base, under, d)
	}
	if _, ok := info.Limits["set-coall"]; ok {
		t.Fatal("offset must not appear in Info.Limits")
	}
}
