package fan_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"ryzen-admin/internal/fan"
)

// Tctl 99 °C with a curve at 40 % from 80 °C up gives 40 %, not 100 %.
func TestCurveExecutedAsSetWithoutEmergency(t *testing.T) {
	root := hwmonFixture(t)
	tctl := &tctlSource{v: 99}
	clk := &clock{t: time.Unix(0, 0)}
	c, _ := newController(t, root, tctl, clk)
	cfg := fan.Config{Mode: fan.ModeCurve, Curve: []fan.Point{{TempC: 40, Pct: 10}, {TempC: 80, Pct: 40}}}

	if err := c.Apply(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}

	if got := readAttr(t, root, "pwm2"); got != "102" {
		t.Errorf("Tctl 99 °C, last point 40 %%: pwm2 = %s, want 102", got)
	}
}

// pwm3/pwm5 and fans left in BIOS mode by default must stay as they were.
func TestStopLeavesUntouchedChannelAlone(t *testing.T) {
	root := hwmonFixture(t)
	writeAttr(t, root, "pwm2_enable", "1")
	writeAttr(t, root, "pwm2", "90")
	c, _ := newController(t, root, &tctlSource{v: 50}, &clock{t: time.Unix(0, 0)})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	time.Sleep(20 * time.Millisecond)

	cancel()
	<-done

	if got := readAttr(t, root, "pwm2_enable"); got != "1" {
		t.Errorf("untouched channel after stop: pwm2_enable = %s, want 1 (not written)", got)
	}
	if got := readAttr(t, root, "pwm2_auto_start"); got != "30" {
		t.Errorf("untouched channel after stop: pwm2_auto_start = %s, want 30", got)
	}
}

// pwm5 without fan5_input is not a fan.
func TestDiscoverAllFindsEveryChannel(t *testing.T) {
	root := hwmonFixture(t)
	dir := filepath.Join(root, "hwmon3")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]string{"name": "nct6798", "fan1_input": "1200", "pwm1": "128", "pwm1_enable": "5"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	devs, err := fan.DiscoverAll(root)
	if err != nil {
		t.Fatal(err)
	}

	var ids []string
	for _, d := range devs {
		ids = append(ids, d.ID())
	}
	if want := []string{"it8613:2", "it8613:3", "nct6798:1"}; !slices.Equal(ids, want) {
		t.Errorf("ids = %v, want %v", ids, want)
	}
	if _, err := fan.DiscoverAll(t.TempDir()); err == nil {
		t.Error("empty root: want ErrNotFound")
	}
}

func TestCurveSourceIsPartOfConfig(t *testing.T) {
	root := hwmonFixture(t)
	c, _ := newController(t, root, &tctlSource{v: 70}, &clock{t: time.Unix(0, 0)})
	cfg := fan.Config{Mode: fan.ModeCurve, Source: fan.SourceChip3, Curve: []fan.Point{{TempC: 0, Pct: 0}, {TempC: 100, Pct: 100}}}

	if err := c.Apply(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}

	if got := readAttr(t, root, "pwm2"); got != "115" { // temp3 = 45 °C → 45 %
		t.Errorf("curve source chip3 (45 °C): pwm2 = %s, want 115", got)
	}
	if st := c.Status(); st.Source != fan.SourceChip3 || st.TempC == nil || *st.TempC != 45 {
		t.Errorf("status source/temp = %s/%v, want chip3/45", st.Source, st.TempC)
	}
	if errs := fan.ValidateConfig(fan.Config{Mode: fan.ModeCurve, Source: "gpu", Curve: cfg.Curve}); len(errs) != 1 || errs[0].Field != "source" {
		t.Errorf("source gpu: errs = %+v, want source invalid", errs)
	}
	if n := (fan.Config{Mode: fan.ModeCurve, Curve: cfg.Curve}).Normalize(); n.Source != fan.SourceTctl {
		t.Errorf("curve without source: Normalize().Source = %q, want tctl", n.Source)
	}
	if n := (fan.Config{Mode: fan.ModeFixed, FixedPct: pct(30), Source: fan.SourceChip1}).Normalize(); n.Source != "" {
		t.Errorf("fixed: Normalize().Source = %q, want empty", n.Source)
	}
}

func TestCurveLeftOfFirstPointUsesFirst(t *testing.T) {
	root := hwmonFixture(t)
	c, _ := newController(t, root, &tctlSource{v: 20}, &clock{t: time.Unix(0, 0)})
	cfg := fan.Config{Mode: fan.ModeCurve, Curve: []fan.Point{{TempC: 40, Pct: 30}, {TempC: 80, Pct: 90}}}

	if err := c.Apply(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}

	if got := readAttr(t, root, "pwm2"); got != "77" {
		t.Errorf("20 °C, first point 40 °C/30 %%: pwm2 = %s, want 77", got)
	}
}

// A channel known from state is connected immediately.
func TestConnectedFollowsSeenRPM(t *testing.T) {
	root := hwmonFixture(t)
	devs, err := fan.DiscoverAll(root)
	if err != nil {
		t.Fatal(err)
	}
	seen := make(chan string, 4)
	ctl := func(d fan.Device) *fan.Controller {
		return fan.NewController(d, fan.Options{Tctl: (&tctlSource{v: 50}).read, Log: quiet, OnSeen: func() { seen <- d.ID() }})
	}
	c2, c3 := ctl(devs[0]), ctl(devs[1])

	c2.Tick(context.Background())
	c3.Tick(context.Background())

	if st := c2.Status(); !st.Connected || st.ID != "it8613:2" || st.Chip != "it8613" || st.Channel != 2 {
		t.Errorf("fan2 (860 rpm) status = %+v, want connected it8613:2", st)
	}
	if st := c3.Status(); st.Connected {
		t.Errorf("fan3 (0 rpm) status = %+v, want not connected", st)
	}
	select {
	case id := <-seen:
		if id != "it8613:2" {
			t.Errorf("OnSeen for %s, want it8613:2", id)
		}
	default:
		t.Error("OnSeen not called for the spinning fan")
	}

	writeAttr(t, root, "fan2_input", "0")
	c := ctl(devs[0])
	c.SetSeen(true)
	if !c.Status().Connected {
		t.Error("seen before (state), stopped now: want connected")
	}
}

func TestFakesTwoFansOneConnected(t *testing.T) {
	devs := fan.NewFakes(func() (float64, bool) { return 50, true })
	if len(devs) != 2 || devs[0].ID() != "it8613:2" || devs[1].ID() != "it8613:3" {
		t.Fatalf("fakes = %d devices", len(devs))
	}
	_ = devs[1].SetManual(255)
	r2, _ := devs[0].Read()
	r3, _ := devs[1].Read()
	if !(r2.RPM > 0) || r3.RPM != 0 {
		t.Errorf("rpm = %v / %v, want >0 / 0", r2.RPM, r3.RPM)
	}
}
