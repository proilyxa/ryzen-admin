package fan_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"ryzen-admin/internal/fan"
)

// hwmonFixture mirrors the real host: acpitz without a fan, it8613 (hwmon6) with the CPU
// fan on fan2/pwm2.
func hwmonFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write := func(dir string, files map[string]string) {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		for name, v := range files {
			if err := os.WriteFile(filepath.Join(root, dir, name), []byte(v+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	write("hwmon0", map[string]string{"name": "acpitz", "temp1_input": "27800"})
	write("hwmon6", map[string]string{
		"name":        "it8613",
		"fan2_input":  "860",
		"fan3_input":  "0",
		"pwm2":        "75",
		"pwm2_enable": "2",
		"pwm3":        "0",
		"pwm3_enable": "2",
		"pwm5":        "0",
		"pwm5_enable": "2",

		"pwm2_auto_start":            "30",
		"pwm2_auto_slope":            "24",
		"pwm2_auto_point1_temp":      "30000",
		"pwm2_auto_point1_temp_hyst": "29000",
		"pwm2_auto_point2_temp":      "40000",
		"pwm2_auto_point3_temp":      "85000",
		"pwm2_auto_channels_temp":    "3",

		"temp1_input": "41000",
		"temp2_input": "38000",
		"temp3_input": "45000",
	})
	return root
}

func readAttr(t *testing.T, root, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "hwmon6", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(raw))
}

func writeAttr(t *testing.T, root, name, v string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, "hwmon6", name), []byte(v+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// chipSharesRegister mimics IT8613E, where manual pwm2 and the auto-curve start are one
// register; a file fixture cannot do that by itself.
func chipSharesRegister(t *testing.T, root string) {
	writeAttr(t, root, "pwm2_auto_start", readAttr(t, root, "pwm2"))
}

type tctlSource struct {
	mu  sync.Mutex
	v   float64
	err error
}

func (s *tctlSource) set(v float64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.v, s.err = v, err
}

func (s *tctlSource) read(context.Context) (float64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.v, s.err
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func newController(t *testing.T, root string, tctl *tctlSource, clk *clock) (*fan.Controller, fan.Device) {
	t.Helper()
	dev, err := fan.Discover(root)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	snap, err := dev.ReadAuto()
	if err != nil {
		t.Fatalf("ReadAuto: %v", err)
	}
	c := fan.NewController(dev, fan.Options{Tctl: tctl.read, Now: clk.now, Log: quiet, Interval: 5 * time.Millisecond})
	c.SetBIOS(&fan.Snapshot{AutoCurve: snap, Chip: dev.Chip(), Channel: dev.Channel()})
	return c, dev
}

func pct(v float64) *float64 { return &v }

func atoi(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatalf("not a number: %q", s)
	}
	return n
}

func TestDiscoverFindsIt8613ByName(t *testing.T) {
	root := hwmonFixture(t)

	dev, err := fan.Discover(root)

	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if dev.Chip() != "it8613" || dev.Channel() != 2 {
		t.Fatalf("found %s channel %d, want it8613 channel 2", dev.Chip(), dev.Channel())
	}
	r, err := dev.Read()
	if err != nil {
		t.Fatal(err)
	}
	if r.RPM != 860 || r.PWM != 75 || r.Enable != 2 {
		t.Errorf("reading = %+v, want 860 rpm, pwm 75, enable 2", r)
	}
	if r.Temps["chip1"] != 41 || r.Temps["chip2"] != 38 || r.Temps["chip3"] != 45 {
		t.Errorf("chip temps = %v", r.Temps)
	}
	a, err := dev.ReadAuto()
	if err != nil {
		t.Fatal(err)
	}
	want := fan.AutoCurve{Start: 30, Slope: 24, Point1TempC: 30, Point1HystC: 29, Point2TempC: 40, Point3TempC: 85, ChannelsTemp: 3}
	if a != want {
		t.Errorf("auto curve = %+v, want %+v", a, want)
	}
}

func TestDiscoverAnyHwmonWithFanAndPWM(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "hwmon3")
	_ = os.MkdirAll(dir, 0o755)
	for name, v := range map[string]string{"name": "nct6798", "fan1_input": "0", "fan4_input": "1200", "pwm4": "128", "pwm4_enable": "5"} {
		_ = os.WriteFile(filepath.Join(dir, name), []byte(v+"\n"), 0o644)
	}

	dev, err := fan.Discover(root)

	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if dev.Chip() != "nct6798" || dev.Channel() != 4 {
		t.Fatalf("found %s channel %d, want nct6798 channel 4 (fan1 has no pwm1)", dev.Chip(), dev.Channel())
	}
	if _, err := dev.ReadAuto(); !errors.Is(err, fan.ErrNoChipCurve) {
		t.Errorf("ReadAuto without auto attrs = %v, want ErrNoChipCurve", err)
	}
}

func TestDiscoverNoFan(t *testing.T) {
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "hwmon0"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "hwmon0", "name"), []byte("k10temp\n"), 0o644)
	if _, err := fan.Discover(root); !errors.Is(err, fan.ErrNotFound) {
		t.Fatalf("Discover = %v, want ErrNotFound", err)
	}
	if _, err := fan.Discover(filepath.Join(root, "missing")); !errors.Is(err, fan.ErrNotFound) {
		t.Fatalf("Discover(missing root) = %v, want ErrNotFound", err)
	}
}

// pwm2=160 in fixed mode overwrote the auto-curve start; BIOS mode must restore it (30)
// before switching to chip auto.
func TestBIOSAfterFixedRestoresSharedRegister(t *testing.T) {
	root := hwmonFixture(t)
	tctl := &tctlSource{v: 50}
	c, _ := newController(t, root, tctl, &clock{t: time.Unix(0, 0)})
	ctx := context.Background()

	if err := c.Apply(ctx, fan.Config{Mode: fan.ModeFixed, FixedPct: pct(62.75)}); err != nil {
		t.Fatal(err)
	}
	if got := readAttr(t, root, "pwm2"); got != "160" {
		t.Fatalf("fixed 62.75 %%: pwm2 = %s, want 160", got)
	}
	if got := readAttr(t, root, "pwm2_enable"); got != "1" {
		t.Fatalf("fixed: pwm2_enable = %s, want 1", got)
	}
	chipSharesRegister(t, root)

	if err := c.Apply(ctx, fan.Config{Mode: fan.ModeBIOS}); err != nil {
		t.Fatal(err)
	}

	if got := readAttr(t, root, "pwm2_auto_start"); got != "30" {
		t.Errorf("after BIOS: pwm2_auto_start = %s, want 30 (BIOS snapshot)", got)
	}
	if got := readAttr(t, root, "pwm2_enable"); got != "2" {
		t.Errorf("after BIOS: pwm2_enable = %s, want 2", got)
	}
	for name, want := range map[string]string{
		"pwm2_auto_slope": "24", "pwm2_auto_point1_temp": "30000", "pwm2_auto_point1_temp_hyst": "29000",
		"pwm2_auto_point2_temp": "40000", "pwm2_auto_point3_temp": "85000", "pwm2_auto_channels_temp": "3",
	} {
		if got := readAttr(t, root, name); got != want {
			t.Errorf("%s = %s, want %s", name, got, want)
		}
	}
}

func TestChipCurveWritesRegisters(t *testing.T) {
	root := hwmonFixture(t)
	c, _ := newController(t, root, &tctlSource{v: 50}, &clock{})
	writeAttr(t, root, "pwm2_enable", "1")

	err := c.Apply(context.Background(), fan.Config{Mode: fan.ModeChip, Chip: &fan.ChipCurve{Start: 50, Slope: 16, Points: [3]float64{35, 50, 80}}})

	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"pwm2_auto_start": "50", "pwm2_auto_slope": "16", "pwm2_auto_point1_temp": "35000",
		"pwm2_auto_point1_temp_hyst": "34000", // BIOS hysteresis (1 °C) is kept
		"pwm2_auto_point2_temp":      "50000", "pwm2_auto_point3_temp": "80000",
		"pwm2_auto_channels_temp": "3", "pwm2_enable": "2",
	} {
		if got := readAttr(t, root, name); got != want {
			t.Errorf("%s = %s, want %s", name, got, want)
		}
	}
}

func TestValidateConfig(t *testing.T) {
	curve := func(ps ...float64) []fan.Point {
		var out []fan.Point
		for i := 0; i+1 < len(ps); i += 2 {
			out = append(out, fan.Point{TempC: ps[i], Pct: ps[i+1]})
		}
		return out
	}
	sixteen := make([]fan.Point, 17)
	for i := range sixteen {
		sixteen[i] = fan.Point{TempC: float64(i * 5), Pct: 50}
	}
	cases := []struct {
		name  string
		cfg   fan.Config
		field string
		code  string
	}{
		{"bios", fan.Config{Mode: fan.ModeBIOS}, "", ""},
		{"unknown mode", fan.Config{Mode: "turbo"}, "mode", "invalid"},
		{"curve ok", fan.Config{Mode: fan.ModeCurve, Curve: curve(30, 20, 60, 50, 85, 100)}, "", ""},
		{"curve one point", fan.Config{Mode: fan.ModeCurve, Curve: curve(30, 20)}, "curve", "invalid"},
		{"curve 17 points", fan.Config{Mode: fan.ModeCurve, Curve: sixteen}, "curve", "invalid"},
		{"curve not ascending", fan.Config{Mode: fan.ModeCurve, Curve: curve(60, 20, 50, 50)}, "curve.1.tempC", "not_ascending"},
		{"curve speed falls", fan.Config{Mode: fan.ModeCurve, Curve: curve(30, 20, 72, 100, 84, 78)}, "curve.2.pct", "not_ascending"},
		{"curve speed flat", fan.Config{Mode: fan.ModeCurve, Curve: curve(30, 50, 60, 50, 85, 100)}, "", ""},
		{"curve temp > 100", fan.Config{Mode: fan.ModeCurve, Curve: curve(30, 20, 101, 50)}, "curve.1.tempC", "out_of_range"},
		{"curve pct > 100", fan.Config{Mode: fan.ModeCurve, Curve: curve(30, 20, 60, 120)}, "curve.1.pct", "out_of_range"},
		{"fixed missing", fan.Config{Mode: fan.ModeFixed}, "fixedPct", "empty"},
		{"fixed 150", fan.Config{Mode: fan.ModeFixed, FixedPct: pct(150)}, "fixedPct", "out_of_range"},
		{"chip missing", fan.Config{Mode: fan.ModeChip}, "chip", "empty"},
		{"chip start 300", fan.Config{Mode: fan.ModeChip, Chip: &fan.ChipCurve{Start: 300, Slope: 10, Points: [3]float64{30, 40, 80}}}, "chip.start", "out_of_range"},
		{"chip points down", fan.Config{Mode: fan.ModeChip, Chip: &fan.ChipCurve{Start: 30, Slope: 10, Points: [3]float64{30, 50, 40}}}, "chip.points.2", "not_ascending"},
		{"chip point 120", fan.Config{Mode: fan.ModeChip, Chip: &fan.ChipCurve{Start: 30, Slope: 10, Points: [3]float64{30, 50, 120}}}, "chip.points.2", "out_of_range"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := fan.ValidateConfig(tc.cfg)
			if tc.field == "" {
				if len(errs) > 0 {
					t.Fatalf("errors = %+v, want none", errs)
				}
				return
			}
			for _, e := range errs {
				if e.Field == tc.field && e.Code == tc.code {
					return
				}
			}
			t.Fatalf("errors = %+v, want %s:%s", errs, tc.field, tc.code)
		})
	}
}

func TestCurveInterpolation(t *testing.T) {
	root := hwmonFixture(t)
	tctl := &tctlSource{v: 50}
	clk := &clock{t: time.Unix(0, 0)}
	c, _ := newController(t, root, tctl, clk)
	cfg := fan.Config{Mode: fan.ModeCurve, Curve: []fan.Point{{TempC: 40, Pct: 20}, {TempC: 60, Pct: 60}, {TempC: 80, Pct: 100}}}

	if err := c.Apply(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}

	// 50 °C is halfway between 20 % and 60 % = 40 % = PWM 102.
	if got := readAttr(t, root, "pwm2"); got != "102" {
		t.Errorf("50 °C: pwm2 = %s, want 102 (40 %%)", got)
	}
	if got := readAttr(t, root, "pwm2_enable"); got != "1" {
		t.Errorf("curve: pwm2_enable = %s, want 1", got)
	}
}

func TestCurveSmoothingAndHysteresis(t *testing.T) {
	root := hwmonFixture(t)
	tctl := &tctlSource{v: 40}
	clk := &clock{t: time.Unix(0, 0)}
	c, _ := newController(t, root, tctl, clk)
	ctx := context.Background()
	// 0 °C → 0 %, 100 °C → 100 %: PWM tracks the temperature directly.
	cfg := fan.Config{Mode: fan.ModeCurve, Curve: []fan.Point{{TempC: 0, Pct: 0}, {TempC: 100, Pct: 100}}}
	if err := c.Apply(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if got := readAttr(t, root, "pwm2"); got != "102" {
		t.Fatalf("start 40 °C: pwm2 = %s, want 102", got)
	}

	tctl.set(60, nil)
	clk.add(2 * time.Second)
	c.Tick(ctx)
	// EMA: 40 + 20·(1−e^(−2/5)) = 46.59 °C → 46.59 % → PWM 119.
	if got := readAttr(t, root, "pwm2"); got != "119" {
		t.Errorf("after 2 s at 60 °C: pwm2 = %s, want 119 (smoothed 46.6 °C)", got)
	}
	for range 20 {
		clk.add(2 * time.Second)
		c.Tick(ctx)
	}
	if got := atoi(t, readAttr(t, root, "pwm2")); got != 153 {
		t.Fatalf("settled at 60 °C: pwm2 = %d, want 153", got)
	}

	tctl.set(58.5, nil) // drop below the hysteresis: speed holds
	for range 20 {
		clk.add(2 * time.Second)
		c.Tick(ctx)
	}
	if got := readAttr(t, root, "pwm2"); got != "153" {
		t.Errorf("drop by 1.5 °C: pwm2 = %s, want 153 (hysteresis)", got)
	}

	tctl.set(50, nil) // drop above the hysteresis: speed goes down
	for range 20 {
		clk.add(2 * time.Second)
		c.Tick(ctx)
	}
	// Going down keeps the 2 °C hysteresis: 50 + 2 = 52 % → PWM 133.
	if got := readAttr(t, root, "pwm2"); got != "133" {
		t.Errorf("drop to 50 °C: pwm2 = %s, want 133 (52 %%)", got)
	}
}

func TestFixedAsSetAtAnyTemperature(t *testing.T) {
	root := hwmonFixture(t)
	tctl := &tctlSource{v: 50}
	clk := &clock{t: time.Unix(0, 0)}
	c, _ := newController(t, root, tctl, clk)
	ctx := context.Background()

	if err := c.Apply(ctx, fan.Config{Mode: fan.ModeFixed, FixedPct: pct(10)}); err != nil {
		t.Fatal(err)
	}
	tctl.set(99, nil)
	clk.add(2 * time.Second)
	c.Tick(ctx)

	if got := readAttr(t, root, "pwm2"); got != "26" {
		t.Errorf("fixed 10 %% at Tctl 99 °C: pwm2 = %s, want 26", got)
	}
}

func TestTempFailureFallsBackToBIOSAndRecovers(t *testing.T) {
	root := hwmonFixture(t)
	tctl := &tctlSource{v: 50}
	clk := &clock{t: time.Unix(0, 0)}
	c, _ := newController(t, root, tctl, clk)
	ctx := context.Background()
	if err := c.Apply(ctx, fan.Config{Mode: fan.ModeFixed, FixedPct: pct(62.75)}); err != nil {
		t.Fatal(err)
	}
	chipSharesRegister(t, root)

	tctl.set(0, errors.New("ryzenadj: no table"))
	for i := range 2 {
		clk.add(2 * time.Second)
		c.Tick(ctx)
		if got := readAttr(t, root, "pwm2_enable"); got != "1" || c.Status().Fallback != nil {
			t.Fatalf("failure %d: enable %s, fallback %+v — must keep the mode until 3 failures", i+1, got, c.Status().Fallback)
		}
	}
	clk.add(2 * time.Second)
	c.Tick(ctx)
	if got := readAttr(t, root, "pwm2_enable"); got != "2" {
		t.Fatalf("3 failures: pwm2_enable = %s, want 2 (chip)", got)
	}
	if got := readAttr(t, root, "pwm2_auto_start"); got != "30" {
		t.Errorf("3 failures: pwm2_auto_start = %s, want 30 (BIOS snapshot)", got)
	}
	fb := c.Status().Fallback
	if fb == nil || fb.Reason != fan.ReasonTempUnavailable {
		t.Fatalf("status.fallback = %+v, want temp_unavailable", fb)
	}

	tctl.set(50, nil)
	clk.add(2 * time.Second)
	c.Tick(ctx)
	if got := readAttr(t, root, "pwm2_enable"); got != "1" {
		t.Errorf("sensor back: pwm2_enable = %s, want 1", got)
	}
	if got := readAttr(t, root, "pwm2"); got != "160" {
		t.Errorf("sensor back: pwm2 = %s, want 160", got)
	}
	if fb := c.Status().Fallback; fb != nil {
		t.Errorf("sensor back: fallback = %+v, want nil", fb)
	}
}

func TestRunRestoresBIOSOnStop(t *testing.T) {
	root := hwmonFixture(t)
	c, _ := newController(t, root, &tctlSource{v: 50}, &clock{t: time.Unix(0, 0)})
	ctx, cancel := context.WithCancel(context.Background())
	if err := c.Apply(ctx, fan.Config{Mode: fan.ModeFixed, FixedPct: pct(62.75)}); err != nil {
		t.Fatal(err)
	}
	chipSharesRegister(t, root)
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	time.Sleep(20 * time.Millisecond)

	cancel()
	<-done

	if got := readAttr(t, root, "pwm2_enable"); got != "2" {
		t.Errorf("after stop: pwm2_enable = %s, want 2", got)
	}
	if got := readAttr(t, root, "pwm2_auto_start"); got != "30" {
		t.Errorf("after stop: pwm2_auto_start = %s, want 30", got)
	}
}

// Chip auto has no percentage (TestPctNullWhileChipDrivesFan).
func TestStatusReadsRPMAndPct(t *testing.T) {
	root := hwmonFixture(t)
	writeAttr(t, root, "pwm2_enable", "1")
	c, _ := newController(t, root, &tctlSource{v: 52.5}, &clock{t: time.Unix(0, 0)})
	c.Tick(context.Background())

	st := c.Status()

	if !st.Available || st.RPM == nil || *st.RPM != 860 || st.Pct == nil || *st.Pct != 29 {
		t.Fatalf("status = %+v, want available, 860 rpm, 29 %%", st)
	}
	if st.TempC == nil || *st.TempC != 52.5 || st.Source != fan.SourceTctl {
		t.Errorf("status temp = %v (%s), want 52.5 tctl", st.TempC, st.Source)
	}
	rpm, p := c.Sample()
	if rpm == nil || *rpm != 860 || p == nil || *p != 29 {
		t.Errorf("Sample = %v, %v", rpm, p)
	}
}

func TestFakeFollowsPctAndTemperature(t *testing.T) {
	temp := 45.0
	dev := fan.NewFake(func() (float64, bool) { return temp, true })
	if err := dev.SetManual(128); err != nil {
		t.Fatal(err)
	}
	r, err := dev.Read()
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(r.RPM-1500) > 100 || r.PWM != 128 || r.Enable != 1 {
		t.Errorf("manual 50 %%: %+v, want ≈1500 rpm", r)
	}
	if a, _ := dev.ReadAuto(); a.Start != 128 {
		t.Errorf("fake must share pwm and auto_start like IT8613E: start = %d", a.Start)
	}
	if err := dev.WriteAuto(fan.AutoCurve{Start: 30, Slope: 24, Point1TempC: 30, Point1HystC: 29, Point2TempC: 40, Point3TempC: 85, ChannelsTemp: 3}); err != nil {
		t.Fatal(err)
	}
	cool, _ := dev.Read()
	temp = 70
	hot, _ := dev.Read()
	if cool.Enable != 2 || !(hot.RPM > cool.RPM) || cool.RPM <= 0 {
		t.Errorf("auto: rpm at 45 °C %v, at 70 °C %v — must grow with temperature", cool.RPM, hot.RPM)
	}
}
