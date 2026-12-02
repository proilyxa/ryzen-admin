package core_test

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ryzen-admin/internal/bench"
	"ryzen-admin/internal/core"
	"ryzen-admin/internal/fan"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/store"
)

// pwm3 is in manual mode so any service write to channel 3 is visible.
func twoFanFixture(t *testing.T) string {
	t.Helper()
	root := fanFixture(t)
	for name, v := range map[string]string{
		"fan3_input": "0", "pwm3": "90", "pwm3_enable": "1",
		"pwm3_auto_start": "40", "pwm3_auto_slope": "16", "pwm3_auto_point1_temp": "35000",
		"pwm3_auto_point1_temp_hyst": "33000", "pwm3_auto_point2_temp": "50000",
		"pwm3_auto_point3_temp": "80000", "pwm3_auto_channels_temp": "1",
	} {
		setFanAttr(t, root, name, v)
	}
	return root
}

func runFansService(t *testing.T, st *store.Store, root string, opts ...core.Option) fanService {
	t.Helper()
	devs, err := fan.DiscoverAll(root)
	if err != nil {
		t.Fatal(err)
	}
	opts = append([]core.Option{core.WithFans(devs, fan.Options{Interval: 5 * time.Millisecond})}, opts...)
	svc := core.New(newBoard(), st, slog.New(slog.NewTextHandler(io.Discard, nil)), opts...)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { svc.Run(ctx); close(done) }()
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			cancel()
			<-done
		}
	}
	t.Cleanup(stop)
	return fanService{svc: svc, stop: stop}
}

func TestEachFanOwnModeUntouchedLeftAlone(t *testing.T) {
	root := twoFanFixture(t)
	st := newFanStore(t)
	s := runFansService(t, st, root, core.WithBootIDPath(writeBootID(t, "boot-1")))
	ctx := context.Background()

	if _, err := s.svc.SetFanMode(ctx, "it8613:2", core.FanModeRequest{Config: fan.Config{Mode: fan.ModeFixed, FixedPct: fixedPct(40)}}); err != nil {
		t.Fatal(err)
	}
	waitAttr(t, root, "pwm2", "102")

	status := s.svc.Status(ctx)
	if len(status.Fans) != 2 || status.Fans[0].ID != "it8613:2" || status.Fans[1].ID != "it8613:3" {
		t.Fatalf("status.fans = %+v", status.Fans)
	}
	if f := status.Fans[0]; !f.Connected || f.Mode != fan.ModeFixed || f.Pct == nil || *f.Pct != 40 {
		t.Errorf("fan2 = %+v, want connected fixed 40 %%", f)
	}
	if f := status.Fans[1]; f.Connected || f.Mode != fan.ModeBIOS {
		t.Errorf("fan3 = %+v, want not connected, bios", f)
	}
	if status.Fan.ID != "it8613:2" || !status.Fan.Available || status.Fan.Mode != fan.ModeFixed {
		t.Errorf("compat status.fan = %+v, want it8613:2", status.Fan)
	}

	s.stop()

	if got := fanAttr(t, root, "pwm2_enable"); got != "2" {
		t.Errorf("after stop: pwm2_enable = %s, want 2", got)
	}
	if got, got2 := fanAttr(t, root, "pwm3_enable"), fanAttr(t, root, "pwm3"); got != "1" || got2 != "90" {
		t.Errorf("untouched channel 3 written: pwm3_enable = %s, pwm3 = %s, want 1 / 90", got, got2)
	}
}

func TestStopRestoresEveryTouchedChannel(t *testing.T) {
	root := twoFanFixture(t)
	setFanAttr(t, root, "pwm3_enable", "2") // channel 3's snapshot is taken only in auto
	st := newFanStore(t)
	s := runFansService(t, st, root, core.WithBootIDPath(writeBootID(t, "boot-1")))
	ctx := context.Background()
	deadline := time.Now().Add(15 * time.Second)
	for (st.Get().Fans["it8613:2"].BIOS == nil || st.Get().Fans["it8613:3"].BIOS == nil) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if b := st.Get().Fans["it8613:3"].BIOS; b == nil || b.Start != 40 || b.Channel != 3 {
		t.Fatalf("channel 3 snapshot = %+v, want start 40", b)
	}

	for id, p := range map[string]float64{"it8613:2": 62.75, "it8613:3": 100} {
		if _, err := s.svc.SetFanMode(ctx, id, core.FanModeRequest{Config: fan.Config{Mode: fan.ModeFixed, FixedPct: fixedPct(p)}}); err != nil {
			t.Fatal(err)
		}
	}
	waitAttr(t, root, "pwm3", "255")
	setFanAttr(t, root, "pwm2_auto_start", "160") // shared register on the IT8613E
	setFanAttr(t, root, "pwm3_auto_start", "255")

	s.stop()

	for _, c := range []struct{ attr, want string }{
		{"pwm2_enable", "2"}, {"pwm2_auto_start", "30"}, {"pwm3_enable", "2"}, {"pwm3_auto_start", "40"},
	} {
		if got := fanAttr(t, root, c.attr); got != c.want {
			t.Errorf("after stop: %s = %s, want %s", c.attr, got, c.want)
		}
	}
	for id, ch := range st.Get().Fans {
		if ch.WroteBootID != "boot-1" {
			t.Errorf("%s wroteBootId = %q, want boot-1 (touched)", id, ch.WroteBootID)
		}
	}
}

func TestLimitsPresetSetsEachFan(t *testing.T) {
	root := twoFanFixture(t)
	s := runFansService(t, newFanStore(t), root, core.WithBootIDPath(writeBootID(t, "boot-1")))
	ctx := context.Background()
	quiet, err := s.svc.CreateFanPreset("Тихо", "", fan.Config{Mode: fan.ModeFixed, FixedPct: fixedPct(40)})
	if err != nil {
		t.Fatal(err)
	}
	only3, err := s.svc.CreateFanPreset("Третий", "it8613:3", fan.Config{Mode: fan.ModeFixed, FixedPct: fixedPct(20)})
	if err != nil {
		t.Fatal(err)
	}

	bad := map[string]store.FanChoice{"nct:9": {Mode: fan.ModeBIOS}, "it8613:2": {PresetID: only3.ID}}
	_, err = s.svc.UpdatePresetWithFans("eco", nil, nil, &bad)
	if !hasField(err, "fans.nct:9", limits.CodeUnknown) || !hasField(err, "fans.it8613:2", limits.CodeInvalid) {
		t.Errorf("bad links: err = %v, want fans.nct:9 unknown and fans.it8613:2 invalid", err)
	}
	links := map[string]store.FanChoice{"it8613:2": {PresetID: quiet.ID}, "it8613:3": {Mode: fan.ModeBIOS}}
	p, err := s.svc.UpdatePresetWithFans("eco", nil, nil, &links)
	if err != nil || p.Fans["it8613:2"].PresetID != quiet.ID {
		t.Fatalf("link eco: %+v, %v", p, err)
	}

	if _, err := s.svc.ApplyPreset(ctx, "eco"); err != nil {
		t.Fatal(err)
	}

	waitAttr(t, root, "pwm2", "102") // 40 %
	waitAttr(t, root, "pwm3_enable", "2")
	fans := s.svc.Fans().Fans
	if fans[0].Active.PresetID != quiet.ID || fans[1].Active.Mode != fan.ModeBIOS || fans[1].Active.PresetID != "" {
		t.Errorf("fans active = %+v / %+v", fans[0].Active, fans[1].Active)
	}
}

func TestFanPresetForChannelAndRename(t *testing.T) {
	root := twoFanFixture(t)
	s := runFansService(t, newFanStore(t), root, core.WithBootIDPath(writeBootID(t, "boot-1")))
	ctx := context.Background()
	only3, err := s.svc.CreateFanPreset("Третий", "it8613:3", fan.Config{Mode: fan.ModeFixed, FixedPct: fixedPct(20)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.svc.CreateFanPreset("Чужой", "nct:9", fan.Config{Mode: fan.ModeBIOS}); !hasField(err, "fanId", limits.CodeUnknown) {
		t.Errorf("preset for unknown fan: %v, want fanId unknown", err)
	}

	if _, err := s.svc.SetFanMode(ctx, "it8613:2", core.FanModeRequest{PresetID: only3.ID}); !hasField(err, "presetId", limits.CodeInvalid) {
		t.Errorf("channel 3 preset on channel 2: %v, want presetId invalid", err)
	}
	if _, err := s.svc.SetFanMode(ctx, "nct:9", core.FanModeRequest{Config: fan.Config{Mode: fan.ModeBIOS}}); err != core.ErrNotFound {
		t.Errorf("unknown fan: %v, want ErrNotFound", err)
	}

	out, err := s.svc.RenameFan("it8613:2", "  CPU  ")
	if err != nil || out.Fans[0].Name != "CPU" {
		t.Fatalf("rename: %+v, %v", out.Fans[0].Status, err)
	}
	if s.svc.Status(ctx).Fans[0].Name != "CPU" {
		t.Error("status.fans[0].name != CPU")
	}
	if out, err := s.svc.RenameFan("it8613:2", ""); err != nil || out.Fans[0].Name != "" {
		t.Errorf("reset name: %q, %v", out.Fans[0].Name, err)
	}
}

func TestStartMigratesSingleFanState(t *testing.T) {
	root := twoFanFixture(t)
	dir := t.TempDir()
	raw := `{"settings":{"fanTempSource":"chip3","fanMinPct":20,"fanEmergencyC":95},"active":{"kind":"none"},
	"fanPresets":[{"id":"bios","builtin":true,"mode":"bios"}],
	"fan":{"active":{"mode":"fixed","fixedPct":40,"presetId":""},"selected":true,
	"bios":{"start":30,"slope":24,"point1TempC":30,"point1HystC":29,"point2TempC":40,"point3TempC":85,"channelsTemp":3,"chip":"it8613","channel":2,"at":"2026-12-01T10:00:00Z"},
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
	s := st.Get()
	if ch, ok := s.Fans["it8613:2"]; !ok || ch.BIOS == nil || ch.Active.Mode != fan.ModeFixed {
		t.Errorf("fans = %+v, want it8613:2 migrated", s.Fans)
	}
	if s.LegacyFan != nil {
		t.Error("legacy fan block left after migration")
	}
	if got := fanAttr(t, root, "pwm3_enable"); got != "1" {
		t.Errorf("channel 3 touched by migration: pwm3_enable = %s", got)
	}
}

func TestBenchSamplesConnectedFans(t *testing.T) {
	root := twoFanFixture(t)
	opts := bench.Options{Fake: true, StressNgPath: filepath.Join(t.TempDir(), "none"), Second: 5 * time.Millisecond}
	s := runFansService(t, newFanStore(t), root, core.WithBootIDPath(writeBootID(t, "boot-1")), core.WithBench(opts))

	if _, err := s.svc.BenchStart(context.Background(), bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 10}); err != nil {
		t.Fatal(err)
	}
	got := waitBench(t, s.svc)

	if len(got.Samples) == 0 || len(got.Samples[0].Fans) != 1 || got.Samples[0].Fans[0].ID != "it8613:2" || *got.Samples[0].Fans[0].RPM != 860 {
		t.Fatalf("sample fans = %+v, want it8613:2 only", got.Samples[0].Fans)
	}
	if got.Summary == nil || len(got.Summary.Fans) != 1 || *got.Summary.Fans[0].MaxRPM != 860 {
		t.Errorf("summary fans = %+v", got.Summary)
	}
}
