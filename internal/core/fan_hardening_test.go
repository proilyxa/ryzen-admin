package core_test

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ryzen-admin/internal/core"
	"ryzen-admin/internal/fan"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/store"
)

// If the boot marker cannot be persisted, the channel must stay untouched: after a crash
// fan-restore would skip it and leave the fan at manual speed.
func TestStartLeavesChannelAloneWhenStateNotSaved(t *testing.T) {
	fixed40 := store.FanActive{Config: fan.Config{Mode: fan.ModeFixed, FixedPct: fixedPct(40)}}
	cases := map[string]func(*store.State){
		"selected": func(s *store.State) {
			s.Fans["it8613:2"] = store.FanChannel{Active: fixed40, Selected: true}
		},
		"limits preset link": func(s *store.State) {
			s.FanPresets = append(s.FanPresets, store.FanPreset{ID: "fp1", Name: "Тихо", Config: fixed40.Config})
			for i := range s.Presets {
				if s.Presets[i].ID == "eco" {
					s.Presets[i].Fans = map[string]store.FanChoice{"it8613:2": {PresetID: "fp1"}}
				}
			}
			s.Active = store.Active{Kind: store.KindPreset, PresetID: "eco"}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			root := fanFixture(t)
			dir := filepath.Join(t.TempDir(), "data")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			st, err := store.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			if err := st.Update(func(s *store.State) error { setup(s); return nil }); err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(dir); err != nil { // from here on every state write fails (even as root)
				t.Fatal(err)
			}

			s := runFanService(t, st, root, core.WithBootIDPath(writeBootID(t, "boot-1")))
			time.Sleep(50 * time.Millisecond)

			if got, pwm := fanAttr(t, root, "pwm2_enable"), fanAttr(t, root, "pwm2"); got != "2" || pwm != "75" {
				t.Errorf("state not saved, channel written: pwm2_enable = %s, pwm2 = %s, want 2 / 75", got, pwm)
			}
			s.stop()
			if got, pwm := fanAttr(t, root, "pwm2_enable"), fanAttr(t, root, "pwm2"); got != "2" || pwm != "75" {
				t.Errorf("after stop: pwm2_enable = %s, pwm2 = %s, want 2 / 75", got, pwm)
			}
		})
	}
}

func TestLimitsPresetChipCurveOnChannelWithoutAuto(t *testing.T) {
	root := twoFanFixture(t)
	for _, name := range []string{"start", "slope", "point1_temp", "point1_temp_hyst", "point2_temp", "point3_temp", "channels_temp"} {
		if err := os.Remove(filepath.Join(root, "hwmon6", "pwm3_auto_"+name)); err != nil {
			t.Fatal(err)
		}
	}
	s := runFansService(t, newFanStore(t), root, core.WithBootIDPath(writeBootID(t, "boot-1")))
	chip, err := s.svc.CreateFanPreset("Чип", "", fan.Config{Mode: fan.ModeChip, Chip: &fan.ChipCurve{Start: 50, Slope: 16, Points: [3]float64{35, 50, 80}}})
	if err != nil {
		t.Fatal(err)
	}

	links := map[string]store.FanChoice{"it8613:3": {PresetID: chip.ID}}
	_, err = s.svc.UpdatePresetWithFans("eco", nil, nil, &links)

	if !hasField(err, "fans.it8613:3", limits.CodeInvalid) {
		t.Errorf("chip preset on channel without auto curve: err = %v, want fans.it8613:3 invalid", err)
	}
	ok := map[string]store.FanChoice{"it8613:2": {PresetID: chip.ID}}
	if _, err := s.svc.UpdatePresetWithFans("eco", nil, nil, &ok); err != nil {
		t.Errorf("chip preset on channel with auto curve: %v", err)
	}
}

func TestMigrationDropsForeignSnapshot(t *testing.T) {
	root := twoFanFixture(t)
	dir := t.TempDir()
	raw := `{"active":{"kind":"none"},
	"fan":{"active":{"mode":"fixed","fixedPct":40,"presetId":""},"selected":true,
	"bios":{"start":99,"slope":8,"point1TempC":50,"point1HystC":45,"point2TempC":60,"point3TempC":90,"channelsTemp":1,"chip":"it8613","channel":4,"at":"2026-12-01T10:00:00Z"},
	"wroteBootId":"boot-0"}}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	runFansService(t, st, root, core.WithBootIDPath(writeBootID(t, "boot-1")))

	waitAttr(t, root, "pwm2", "102")
	ch, ok := st.Get().Fans["it8613:2"]
	if !ok || ch.Active.Mode != fan.ModeFixed {
		t.Fatalf("fans = %+v, want it8613:2 migrated", st.Get().Fans)
	}
	if b := ch.BIOS; b != nil && (b.Channel != 2 || b.Start == 99) {
		t.Errorf("it8613:2 BIOS = %+v, want foreign snapshot (it8613:4) dropped", b)
	}
}

// gatedDev blocks the auto-curve write on a gate so request interleaving is deterministic.
type gatedDev struct {
	fan.Device
	armed   atomic.Bool
	entered chan struct{}
	gate    chan struct{}
}

func (d *gatedDev) WriteAuto(a fan.AutoCurve) error {
	if d.armed.CompareAndSwap(true, false) {
		close(d.entered)
		<-d.gate
	}
	return d.Device.WriteAuto(a)
}

// waitBlockedIn orders the mutex queue by a signal rather than a sleep.
func waitBlockedIn(t *testing.T, fn string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		buf := make([]byte, 1<<20)
		buf = buf[:runtime.Stack(buf, true)]
		for _, g := range strings.Split(string(buf), "\n\n") {
			head, _, _ := strings.Cut(g, "\n")
			if strings.Contains(g, fn) && (strings.Contains(head, "Mutex") || strings.Contains(head, "semacquire")) {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no goroutine blocked on a mutex in %s", fn)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestUpdateFanPresetKeepsFreshUserChoice(t *testing.T) {
	root := twoFanFixture(t)
	devs, err := fan.DiscoverAll(root)
	if err != nil {
		t.Fatal(err)
	}
	g := &gatedDev{Device: devs[0], entered: make(chan struct{}), gate: make(chan struct{})}
	devs[0] = g
	st := newFanStore(t)
	svc := core.New(newBoard(), st, slog.New(slog.NewTextHandler(io.Discard, nil)),
		core.WithFans(devs, fan.Options{Interval: 5 * time.Millisecond}), core.WithBootIDPath(writeBootID(t, "boot-1")))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { svc.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	p, err := svc.CreateFanPreset("Тихо", "", fan.Config{Mode: fan.ModeFixed, FixedPct: fixedPct(40)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetFanMode(ctx, "it8613:3", core.FanModeRequest{PresetID: p.ID}); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	run := func(f func()) { wg.Add(1); go func() { defer wg.Done(); f() }() }
	g.armed.Store(true)
	run(func() {
		_, _ = svc.SetFanMode(ctx, "it8613:2", core.FanModeRequest{Config: fan.Config{Mode: fan.ModeBIOS}})
	})
	<-g.entered // mode selection held by channel 2
	run(func() {
		_, _ = svc.SetFanMode(ctx, "it8613:3", core.FanModeRequest{Config: fan.Config{Mode: fan.ModeFixed, FixedPct: fixedPct(20)}})
	})
	waitBlockedIn(t, "core.(*Service).applyFan(") // user waits in line
	run(func() {
		_, _ = svc.UpdateFanPreset(ctx, p.ID, nil, &fan.Config{Mode: fan.ModeFixed, FixedPct: fixedPct(60)})
	})
	waitBlockedIn(t, "core.(*Service).reapplyFanPreset(") // preset edit has picked channels and waits in line
	close(g.gate)
	wg.Wait()

	a := st.Get().Fans["it8613:3"].Active
	if a.PresetID != "" || a.FixedPct == nil || *a.FixedPct != 20 {
		t.Errorf("channel 3 active = %+v, want user's fixed 20 %% without preset", a)
	}
	waitAttr(t, root, "pwm3", "51") // 20 %
}
