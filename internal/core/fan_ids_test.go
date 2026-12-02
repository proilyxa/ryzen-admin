package core_test

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"ryzen-admin/internal/core"
	"ryzen-admin/internal/fan"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/store"
)

func twinHwmon(t *testing.T, devices string, layout map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for hw, dev := range layout {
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
		for name, v := range map[string]string{"name": "it8613", "fan2_input": "900", "pwm2": "80", "pwm2_enable": "2"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(v+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return root
}

func startOn(t *testing.T, st *store.Store, root string) {
	t.Helper()
	devs, err := fan.DiscoverAll(root)
	if err != nil {
		t.Fatal(err)
	}
	core.New(newBoard(), st, slog.New(slog.NewTextHandler(io.Discard, nil)), core.WithFans(devs, fan.Options{}))
}

func TestTwinFanIDsMigrateAndFollowDevice(t *testing.T) {
	devices := t.TempDir()
	const a, b = "it87.2592", "it87.2608"
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Old rule: hwmon2 (b) is it8613:2, hwmon4 (a) is it8613-2:2.
	if err := st.Update(func(s *store.State) error {
		s.Fans["it8613:2"] = store.FanChannel{Name: "B", Active: store.DefaultFanActive()}
		s.Fans["it8613-2:2"] = store.FanChannel{Name: "A", Active: store.DefaultFanActive()}
		s.FanPresets = append(s.FanPresets, store.FanPreset{ID: "quiet", Name: "Тихий", FanID: "it8613:2", Config: fan.Config{Mode: fan.ModeFixed, FixedPct: fixedPct(40)}})
		s.Presets = append(s.Presets, store.Preset{ID: "mine", Name: "Мой", Set: limits.Set{Values: map[string]float64{"stapm-limit": 20}},
			Fans: map[string]store.FanChoice{"it8613:2": {PresetID: "quiet"}}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	pathOf := func(dev string) string {
		p, err := filepath.EvalSymlinks(filepath.Join(devices, dev))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	check := func(stage, id, name, dev string) {
		t.Helper()
		ch, ok := st.Get().Fans[id]
		if !ok || ch.Name != name || ch.Device != pathOf(dev) {
			t.Fatalf("%s: fans[%s] = %+v (ok %v), want name %s on %s", stage, id, ch, ok, name, dev)
		}
	}

	startOn(t, st, twinHwmon(t, devices, map[string]string{"hwmon2": b, "hwmon4": a}))
	check("migrated", "it8613:2", "A", a)
	check("migrated", "it8613-2:2", "B", b)
	s := st.Get()
	if p := s.FanPresets[len(s.FanPresets)-1]; p.FanID != "it8613-2:2" {
		t.Errorf("fan preset of B: fanId = %q, want it8613-2:2", p.FanID)
	}
	for _, p := range s.Presets {
		if p.ID == "mine" {
			if _, ok := p.Fans["it8613-2:2"]; !ok || len(p.Fans) != 1 {
				t.Errorf("limits preset fans = %v, want the link moved to it8613-2:2", p.Fans)
			}
		}
	}

	startOn(t, st, twinHwmon(t, devices, map[string]string{"hwmon9": b, "hwmon1": a}))
	check("renumbered", "it8613:2", "A", a)
	check("renumbered", "it8613-2:2", "B", b)

	startOn(t, st, twinHwmon(t, devices, map[string]string{"hwmon3": b}))
	check("a gone", "it8613:2", "B", b)

	startOn(t, st, twinHwmon(t, devices, map[string]string{"hwmon5": b, "hwmon6": a}))
	check("a back", "it8613:2", "A", a)
	check("a back", "it8613-2:2", "B", b)
}

func TestFanDriverMissing(t *testing.T) {
	cases := []struct {
		name string
		ch   *store.FanChannel
		devs bool
		want bool
	}{
		{"never had fans", nil, false, false},
		{"known fan, no hwmon", &store.FanChannel{Seen: true, Active: store.DefaultFanActive()}, false, true},
		{"selected fan, no hwmon", &store.FanChannel{Selected: true, Active: store.DefaultFanActive()}, false, true},
		{"known fan, hwmon present", &store.FanChannel{Seen: true, Active: store.DefaultFanActive()}, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := newFanStore(t)
			if tc.ch != nil {
				_ = st.Update(func(s *store.State) error { s.Fans["it8613:2"] = *tc.ch; return nil })
			}
			var opts []core.Option
			if tc.devs {
				devs, err := fan.DiscoverAll(fanFixture(t))
				if err != nil {
					t.Fatal(err)
				}
				opts = append(opts, core.WithFans(devs, fan.Options{}))
			}
			svc := core.New(newBoard(), st, slog.New(slog.NewTextHandler(io.Discard, nil)), opts...)
			if got := svc.Status(ctx).FanDriverMissing; got != tc.want {
				t.Fatalf("fanDriverMissing = %v, want %v", got, tc.want)
			}
		})
	}
}

func hostHwmon(t *testing.T, devices string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "hwmon6")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(devices, "it87.2592"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(devices, "it87.2592"), filepath.Join(dir, "device")); err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]string{
		"name": "it8613", "fan2_input": "900", "pwm2": "80", "pwm2_enable": "2",
		"fan3_input": "0", "pwm3": "0", "pwm3_enable": "2",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// Channels of one chip share the device path, so a record is matched by (path, channel).
func TestFanRecordStaysOnItsChannelOfSameChip(t *testing.T) {
	devices := t.TempDir()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(func(s *store.State) error {
		s.Fans["it8613:2"] = store.FanChannel{Name: "CPU", Seen: true, WroteBootID: "b1", Active: store.DefaultFanActive()}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for start := 1; start <= 3; start++ {
		startOn(t, st, hostHwmon(t, devices))
		fans := st.Get().Fans
		if ch := fans["it8613:2"]; ch.Name != "CPU" || ch.Device == "" {
			t.Fatalf("start %d: fans[it8613:2] = %+v, want the CPU record bound to the device", start, ch)
		}
		if ch, ok := fans["it8613:3"]; ok && ch.Name == "CPU" {
			t.Fatalf("start %d: CPU record moved to it8613:3: %v", start, fans)
		}
	}
}
