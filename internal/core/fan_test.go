package core_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ryzen-admin/internal/core"
	"ryzen-admin/internal/fan"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/store"
)

func fanFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "hwmon6")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]string{
		"name": "it8613", "fan2_input": "860", "pwm2": "75", "pwm2_enable": "2",
		"pwm2_auto_start": "30", "pwm2_auto_slope": "24", "pwm2_auto_point1_temp": "30000",
		"pwm2_auto_point1_temp_hyst": "29000", "pwm2_auto_point2_temp": "40000",
		"pwm2_auto_point3_temp": "85000", "pwm2_auto_channels_temp": "3",
		"temp1_input": "41000", "temp2_input": "38000", "temp3_input": "45000",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func fanAttr(t *testing.T, root, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "hwmon6", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(raw))
}

func setFanAttr(t *testing.T, root, name, v string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, "hwmon6", name), []byte(v+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func waitAttr(t *testing.T, root, name, want string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if fanAttr(t, root, name) == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%s = %s, want %s", name, fanAttr(t, root, name), want)
}

type fanService struct {
	svc  *core.Service
	stop func()
}

func runFanService(t *testing.T, st *store.Store, root string, opts ...core.Option) fanService {
	t.Helper()
	dev, err := fan.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	opts = append([]core.Option{core.WithFan(dev, fan.Options{Interval: 5 * time.Millisecond})}, opts...)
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

func newFanStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func fixedPct(v float64) *float64 { return &v }

func waitSnapshot(t *testing.T, st *store.Store) *fan.Snapshot {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if b := st.Get().Fans["it8613:2"].BIOS; b != nil {
			return b
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("BIOS snapshot not saved")
	return nil
}

func TestFanBIOSSnapshotSavedOnce(t *testing.T) {
	root := fanFixture(t)
	st := newFanStore(t)
	boot := writeBootID(t, "boot-1")

	first := runFanService(t, st, root, core.WithBootIDPath(boot))
	snap := waitSnapshot(t, st)
	first.stop()
	if snap.Start != 30 || snap.Slope != 24 || snap.Point3TempC != 85 || snap.Chip != "it8613" || snap.Channel != 2 {
		t.Fatalf("snapshot = %+v", snap)
	}

	setFanAttr(t, root, "pwm2_auto_start", "77") // someone changed the curve; new host boot
	second := runFanService(t, st, root, core.WithBootIDPath(writeBootID(t, "boot-2")))
	time.Sleep(30 * time.Millisecond)
	second.stop()
	if got := st.Get().Fans["it8613:2"].BIOS.Start; got != 30 {
		t.Errorf("snapshot start after restart = %d, want 30 (never overwritten)", got)
	}
}

func TestFanSnapshotNotTakenInManualMode(t *testing.T) {
	root := fanFixture(t)
	setFanAttr(t, root, "pwm2_enable", "1")
	setFanAttr(t, root, "pwm2", "160")
	setFanAttr(t, root, "pwm2_auto_start", "160")
	st := newFanStore(t)

	svc := runFanService(t, st, root, core.WithBootIDPath(writeBootID(t, "boot-1")))
	time.Sleep(30 * time.Millisecond)
	svc.stop()

	if b := st.Get().Fans["it8613:2"].BIOS; b != nil {
		t.Errorf("snapshot taken in manual mode: %+v", b)
	}
	if got := fanAttr(t, root, "pwm2_enable"); got != "1" {
		t.Errorf("never selected channel written: pwm2_enable = %s, want 1", got)
	}
}

func TestFanModeSurvivesRestartAndStopRestoresBIOS(t *testing.T) {
	root := fanFixture(t)
	st := newFanStore(t)
	boot := writeBootID(t, "boot-1")
	first := runFanService(t, st, root, core.WithBootIDPath(boot))
	waitSnapshot(t, st)

	out, err := first.svc.SetFanMode(context.Background(), "it8613:2", core.FanModeRequest{Config: fan.Config{Mode: fan.ModeFixed, FixedPct: fixedPct(62.75)}})
	if err != nil {
		t.Fatal(err)
	}
	if f := out.Fans[0]; f.Active.Mode != fan.ModeFixed || f.Active.PresetID != "" || f.Mode != fan.ModeFixed {
		t.Errorf("SetFanMode = %+v", f.Active)
	}
	waitAttr(t, root, "pwm2", "160")
	waitAttr(t, root, "pwm2_enable", "1")
	setFanAttr(t, root, "pwm2_auto_start", "160") // shared register on the IT8613E

	first.stop()
	if got := fanAttr(t, root, "pwm2_enable"); got != "2" {
		t.Errorf("after stop: pwm2_enable = %s, want 2", got)
	}
	if got := fanAttr(t, root, "pwm2_auto_start"); got != "30" {
		t.Errorf("after stop: pwm2_auto_start = %s, want 30", got)
	}

	second := runFanService(t, st, root, core.WithBootIDPath(boot))
	waitAttr(t, root, "pwm2_enable", "1")
	waitAttr(t, root, "pwm2", "160")
	if s := second.svc.Status(context.Background()).Fan; s.Mode != fan.ModeFixed || !s.Available {
		t.Errorf("status.fan after restart = %+v", s)
	}
}

func TestStartAppliesLinkedFanPresetWhenNeverSelected(t *testing.T) {
	root := fanFixture(t)
	st := newFanStore(t)
	pct := 40.0
	if err := st.Update(func(s *store.State) error {
		s.FanPresets = append(s.FanPresets, store.FanPreset{ID: "quiet", Name: "Тихо", Config: fan.Config{Mode: fan.ModeFixed, FixedPct: &pct}})
		s.Presets[0].Fans = map[string]store.FanChoice{"it8613:2": {PresetID: "quiet"}}
		s.Active = store.Active{Kind: store.KindPreset, PresetID: "eco"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	runFanService(t, st, root, core.WithBootIDPath(writeBootID(t, "boot-1")))

	waitAttr(t, root, "pwm2", "102")
	waitAttr(t, root, "pwm2_enable", "1")
}

func TestFanPresetsCRUD(t *testing.T) {
	root := fanFixture(t)
	st := newFanStore(t)
	s := runFanService(t, st, root, core.WithBootIDPath(writeBootID(t, "boot-1")))
	ctx := context.Background()

	if _, err := s.svc.CreateFanPreset("", "", fan.Config{Mode: fan.ModeBIOS}); !hasField(err, "name", limits.CodeInvalid) {
		t.Errorf("empty name: %v", err)
	}
	if _, err := s.svc.CreateFanPreset("Кривая", "", fan.Config{Mode: fan.ModeCurve, Curve: []fan.Point{{TempC: 50, Pct: 20}}}); !hasField(err, "curve", limits.CodeInvalid) {
		t.Errorf("one-point curve: %v", err)
	}
	curve := fan.Config{Mode: fan.ModeCurve, Curve: []fan.Point{{TempC: 40, Pct: 20}, {TempC: 80, Pct: 100}}}
	p, err := s.svc.CreateFanPreset("Кривая", "", curve)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.svc.CreateFanPreset("кривая", "", curve); !errors.Is(err, core.ErrNameTaken) {
		t.Errorf("duplicate name: %v, want ErrNameTaken", err)
	}
	if _, err := s.svc.SetFanMode(ctx, "it8613:2", core.FanModeRequest{PresetID: p.ID}); err != nil {
		t.Fatal(err)
	}
	links := map[string]store.FanChoice{"it8613:2": {PresetID: p.ID}}
	if _, err := s.svc.UpdatePresetWithFans("balance", nil, nil, &links); err != nil {
		t.Fatal(err)
	}

	fixed := fan.Config{Mode: fan.ModeFixed, FixedPct: fixedPct(62.75)}
	if _, err := s.svc.UpdateFanPreset(ctx, p.ID, nil, &fixed); err != nil {
		t.Fatal(err)
	}
	waitAttr(t, root, "pwm2", "160")

	if err := s.svc.DeleteFanPreset(p.ID); err != nil {
		t.Fatal(err)
	}
	stt := st.Get()
	if a := stt.Fans["it8613:2"].Active; a.PresetID != "" || a.Mode != fan.ModeFixed {
		t.Errorf("deleted active preset: fan active = %+v, want the mode kept without preset", a)
	}
	if len(stt.Presets[1].Fans) != 0 {
		t.Errorf("deleted preset still linked from balance: %+v", stt.Presets[1].Fans)
	}
	if _, err := s.svc.SetFanMode(ctx, "it8613:2", core.FanModeRequest{PresetID: "nope"}); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("unknown fan preset: %v", err)
	}
}

func TestFanStatusAndUnavailable(t *testing.T) {
	root := fanFixture(t)
	s := runFanService(t, newFanStore(t), root, core.WithBootIDPath(writeBootID(t, "boot-1")))
	got := s.svc.Status(context.Background()).Fan
	if !got.Available || got.RPM == nil || *got.RPM != 860 || got.Mode != fan.ModeBIOS || got.PresetID != "" || got.Source != fan.SourceTctl {
		t.Errorf("status.fan = %+v", got)
	}

	none := core.New(newBoard(), newFanStore(t), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if f := none.Status(context.Background()).Fan; f.Available || f.RPM != nil {
		t.Errorf("no fan: status.fan = %+v", f)
	}
	if _, err := none.SetFanMode(context.Background(), "it8613:2", core.FanModeRequest{Config: fan.Config{Mode: fan.ModeBIOS}}); !errors.Is(err, core.ErrFanUnavailable) {
		t.Errorf("no fan: SetFanMode = %v, want ErrFanUnavailable", err)
	}
}

func hasField(err error, field, code string) bool {
	var ve *core.ValidationError
	if !errors.As(err, &ve) {
		return false
	}
	for _, f := range ve.Fields {
		if f.Field == field && f.Code == code {
			return true
		}
	}
	return false
}

func writeBootID(t *testing.T, id string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "boot_id")
	if err := os.WriteFile(p, []byte(id+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFanSnapshotNotTakenWithoutBootIDAfterWrite(t *testing.T) {
	root := fanFixture(t)
	setFanAttr(t, root, "pwm2_enable", "1") // first start: fan in manual mode, no snapshot
	setFanAttr(t, root, "pwm2", "160")
	setFanAttr(t, root, "pwm2_auto_start", "160")
	st := newFanStore(t)
	noBoot := core.WithBootIDPath(filepath.Join(t.TempDir(), "missing_boot_id"))

	first := runFanService(t, st, root, noBoot)
	if _, err := first.svc.SetFanMode(context.Background(), "it8613:2", core.FanModeRequest{Config: fan.Config{Mode: fan.ModeBIOS}}); err != nil {
		t.Fatal(err)
	}
	waitAttr(t, root, "pwm2_enable", "2") // the service wrote BIOS mode without a snapshot
	first.stop()
	if b := st.Get().Fans["it8613:2"].BIOS; b != nil {
		t.Fatalf("snapshot taken in manual mode: %+v", b)
	}

	second := runFanService(t, st, root, noBoot) // chip in auto, but the start is still 160
	time.Sleep(30 * time.Millisecond)
	second.stop()
	if b := st.Get().Fans["it8613:2"].BIOS; b != nil {
		t.Errorf("no boot_id, service already wrote: snapshot taken anyway: start %d", b.Start)
	}
}
