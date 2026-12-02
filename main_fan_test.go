package main

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ryzen-admin/internal/fan"
	"ryzen-admin/internal/store"
)

// The service crashed in fixed 160: the fan is in manual mode and the auto-curve start is
// clobbered (IT8613E shared register).
func crashedHwmon(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "hwmon6")
	_ = os.MkdirAll(dir, 0o755)
	for name, v := range map[string]string{
		"name": "it8613", "fan2_input": "2351", "pwm2": "160", "pwm2_enable": "1",
		"pwm2_auto_start": "160", "pwm2_auto_slope": "24", "pwm2_auto_point1_temp": "30000",
		"pwm2_auto_point1_temp_hyst": "29000", "pwm2_auto_point2_temp": "40000",
		"pwm2_auto_point3_temp": "85000", "pwm2_auto_channels_temp": "3",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func hwmonAttr(t *testing.T, root, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "hwmon6", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(raw))
}

func TestFanRestoreWritesBIOSSnapshot(t *testing.T) {
	root := crashedHwmon(t)
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	snap := &fan.Snapshot{AutoCurve: fan.AutoCurve{Start: 30, Slope: 24, Point1TempC: 30, Point1HystC: 29, Point2TempC: 40, Point3TempC: 85, ChannelsTemp: 3}, Chip: "it8613", Channel: 2, At: time.Now().UTC()}
	if err := st.Update(func(s *store.State) error {
		s.Fans["it8613:2"] = store.FanChannel{BIOS: snap, WroteBootID: "b1"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	if err := fanRestore(config{DataDir: dir, HwmonRoot: root}, log); err != nil {
		t.Fatal(err)
	}

	if got := hwmonAttr(t, root, "pwm2_auto_start"); got != "30" {
		t.Errorf("pwm2_auto_start = %s, want 30", got)
	}
	if got := hwmonAttr(t, root, "pwm2_enable"); got != "2" {
		t.Errorf("pwm2_enable = %s, want 2", got)
	}
}

// In the demo hwmon is not touched.
func TestFanRestoreWithoutSnapshotAndInDemo(t *testing.T) {
	root := crashedHwmon(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	if err := fanRestore(config{DataDir: t.TempDir(), HwmonRoot: root, Fake: true}, log); err != nil {
		t.Fatal(err)
	}
	if got := hwmonAttr(t, root, "pwm2_enable"); got != "1" {
		t.Fatalf("demo touched hwmon: pwm2_enable = %s", got)
	}

	if err := fanRestore(config{DataDir: t.TempDir(), HwmonRoot: root}, log); err != nil {
		t.Fatal(err)
	}
	if got := hwmonAttr(t, root, "pwm2_enable"); got != "2" {
		t.Errorf("no state: pwm2_enable = %s, want 2", got)
	}

	if err := fanRestore(config{DataDir: t.TempDir(), HwmonRoot: t.TempDir()}, log); err != nil {
		t.Errorf("no fan must not be an error: %v", err)
	}
}

func crashedTwoFanHwmon(t *testing.T) string {
	t.Helper()
	root := crashedHwmon(t)
	dir := filepath.Join(root, "hwmon6")
	for name, v := range map[string]string{
		"fan3_input": "0", "pwm3": "255", "pwm3_enable": "1",
		"pwm3_auto_start": "255", "pwm3_auto_slope": "16", "pwm3_auto_point1_temp": "35000",
		"pwm3_auto_point1_temp_hyst": "33000", "pwm3_auto_point2_temp": "50000",
		"pwm3_auto_point3_temp": "80000", "pwm3_auto_channels_temp": "1",
		"fan4_input": "0", "pwm4": "70", "pwm4_enable": "1",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestFanRestoreEveryTouchedChannel(t *testing.T) {
	root := crashedTwoFanHwmon(t)
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	snap := func(ch, start int) *fan.Snapshot {
		return &fan.Snapshot{AutoCurve: fan.AutoCurve{Start: start, Slope: 24, Point1TempC: 30, Point1HystC: 29, Point2TempC: 40, Point3TempC: 85, ChannelsTemp: 3}, Chip: "it8613", Channel: ch}
	}
	if err := st.Update(func(s *store.State) error {
		s.Fans["it8613:2"] = store.FanChannel{BIOS: snap(2, 30), WroteBootID: "b1"}
		s.Fans["it8613:3"] = store.FanChannel{BIOS: snap(3, 40), WroteBootID: "b1"}
		s.Fans["it8613:4"] = store.FanChannel{Name: "не трогали"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	if err := fanRestore(config{DataDir: dir, HwmonRoot: root}, log); err != nil {
		t.Fatal(err)
	}

	for attr, want := range map[string]string{
		"pwm2_enable": "2", "pwm2_auto_start": "30", "pwm3_enable": "2", "pwm3_auto_start": "40",
		"pwm4_enable": "1", "pwm4": "70",
	} {
		if got := hwmonAttr(t, root, attr); got != want {
			t.Errorf("%s = %s, want %s", attr, got, want)
		}
	}
}

// If state is unreadable, every channel in manual mode goes to the chip.
func TestFanRestoreLegacyAndUnreadableState(t *testing.T) {
	root := crashedTwoFanHwmon(t)
	dir := t.TempDir()
	legacy := `{"fan":{"active":{"mode":"fixed","fixedPct":60},"selected":true,"wroteBootId":"b1",
	"bios":{"start":30,"slope":24,"point1TempC":30,"point1HystC":29,"point2TempC":40,"point3TempC":85,"channelsTemp":3,"chip":"it8613","channel":2}}}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	if err := fanRestore(config{DataDir: dir, HwmonRoot: root}, log); err != nil {
		t.Fatal(err)
	}
	if got, got3 := hwmonAttr(t, root, "pwm2_auto_start"), hwmonAttr(t, root, "pwm3_enable"); got != "30" || got3 != "1" {
		t.Errorf("legacy: pwm2_auto_start = %s (want 30), pwm3_enable = %s (want 1, untouched)", got, got3)
	}

	root = crashedTwoFanHwmon(t)
	broken := t.TempDir()
	if err := os.WriteFile(filepath.Join(broken, "state.json"), []byte("{oops"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fanRestore(config{DataDir: broken, HwmonRoot: root}, log); err != nil {
		t.Fatal(err)
	}
	for _, attr := range []string{"pwm2_enable", "pwm3_enable", "pwm4_enable"} {
		if got := hwmonAttr(t, root, attr); got != "2" {
			t.Errorf("unreadable state: %s = %s, want 2", attr, got)
		}
	}
}

// The service record exists only for it8613:2 (with a device path); fan-restore matches by
// (path, number), so channel 3 stays untouched.
func TestFanRestoreFindsChannelByDeviceAndNumber(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "hwmon6")
	devDir := filepath.Join(t.TempDir(), "it87.2592")
	for _, d := range []string{dir, devDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(devDir, filepath.Join(dir, "device")); err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]string{
		"name": "it8613", "fan2_input": "2351", "pwm2": "160", "pwm2_enable": "1",
		"fan3_input": "0", "pwm3": "90", "pwm3_enable": "1",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	devPath, err := filepath.EvalSymlinks(devDir)
	if err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	st, err := store.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(func(s *store.State) error {
		s.FanIDScheme = store.FanIDSchemeDevice
		s.Fans["it8613:2"] = store.FanChannel{Device: devPath, WroteBootID: "b1"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := fanRestore(config{DataDir: data, HwmonRoot: root}, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	if got := hwmonAttr(t, root, "pwm2_enable"); got != "2" {
		t.Errorf("pwm2_enable = %s, want 2 (channel 2 handed to the chip)", got)
	}
	if got := hwmonAttr(t, root, "pwm3_enable"); got != "1" {
		t.Errorf("pwm3_enable = %s, want 1 (channel 3 never touched by the service)", got)
	}
}
