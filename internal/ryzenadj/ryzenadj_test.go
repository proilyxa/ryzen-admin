package ryzenadj_test

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/ryzenadj"
)

func readFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func val(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestParseInfoHawkPoint(t *testing.T) {
	info, err := ryzenadj.ParseInfo(readFixture(t, "info_hawkpoint.txt"))
	if err != nil {
		t.Fatalf("ParseInfo: %v", err)
	}
	if info.Family != "Hawk Point" || info.Version != "v0.19.0" {
		t.Fatalf("family/version = %q/%q", info.Family, info.Version)
	}
	want := map[string]float64{
		"stapm-limit": 35, "fast-limit": 45, "slow-limit": 35,
		"stapm-time": 200, "slow-time": 5, "apu-slow-limit": 54,
		"vrm-current": 80, "vrmsoc-current": 15, "vrmmax-current": 120, "vrmsocmax-current": 20,
		"tctl-temp": 95, "apu-skin-temp": 50,
	}
	if !maps.Equal(info.Limits, want) {
		t.Fatalf("Limits = %v\nwant     %v", info.Limits, want)
	}
	live := []any{val(info.Live.StapmW), val(info.Live.FastW), val(info.Live.SlowW), val(info.Live.TctlC)}
	if wantLive := []any{7.412, 9.118, 7.53, 52.375}; !slices.Equal(live, wantLive) {
		t.Fatalf("Live = %v, want %v", live, wantLive)
	}
}

func TestParseInfoSkipsNanAndGarbage(t *testing.T) {
	info, err := ryzenadj.ParseInfo(readFixture(t, "info_noisy.txt"))
	if err != nil {
		t.Fatalf("ParseInfo: %v", err)
	}
	if info.Family != "Phoenix" {
		t.Fatalf("Family = %q", info.Family)
	}
	if want := map[string]float64{"stapm-limit": 25, "tctl-temp": 90}; !maps.Equal(info.Limits, want) {
		t.Fatalf("Limits = %v, want %v", info.Limits, want)
	}
	live := []any{val(info.Live.StapmW), val(info.Live.FastW), val(info.Live.SlowW), val(info.Live.TctlC)}
	if wantLive := []any{nil, 11.25, nil, nil}; !slices.Equal(live, wantLive) {
		t.Fatalf("Live = %v, want %v", live, wantLive)
	}
}

func TestParseInfoRejectsForeignOutput(t *testing.T) {
	if _, err := ryzenadj.ParseInfo("Unable to init ryzenadj, check permission\n"); err == nil {
		t.Fatal("want error for output without header and table")
	}
}

func TestArgsUnits(t *testing.T) {
	s := limits.Set{
		Values: map[string]float64{
			"stapm-limit": 15, "fast-limit": 20.5, "tctl-temp": 80, "vrm-current": 80,
			"stapm-time": 200, "max-gfxclk": 2700, "prochot-deassertion-ramp": 2,
		},
		PerfMode: limits.PerfPowerSaving,
	}

	got := ryzenadj.Args(s)

	want := []string{
		"--stapm-limit=15000", "--fast-limit=20500", "--tctl-temp=80", "--stapm-time=200",
		"--vrm-current=80000", "--max-gfxclk=2700", "--prochot-deassertion-ramp=2", "--power-saving",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Args = %v\nwant   %v", got, want)
	}
	if got := ryzenadj.Args(limits.Set{PerfMode: limits.PerfMaxPerf}); !slices.Equal(got, []string{"--max-performance"}) {
		t.Fatalf("Args(max-performance) = %v", got)
	}
	if got := ryzenadj.Args(limits.Set{}); len(got) != 0 {
		t.Fatalf("Args(empty) = %v", got)
	}
}

// stubBinary stands in for ryzenadj: tests never call the real binary.
func stubBinary(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("sh stub")
	}
	p := filepath.Join(t.TempDir(), "ryzenadj")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// Verbatim ryzenadj v0.19.0 lines, one per refusal kind; on any refusal it exits 255.
func TestCLIApplyReportsFailedParameter(t *testing.T) {
	fixture, err := filepath.Abs(filepath.Join("testdata", "apply_refusals_v0.19.0.txt"))
	if err != nil {
		t.Fatal(err)
	}
	bin := stubBinary(t, "cat '"+fixture+"'\nexit 255\n")
	a := ryzenadj.NewCLI(bin)

	res, err := a.Apply(context.Background(), limits.Set{
		Values: map[string]float64{
			"stapm-limit": 15, "fast-limit": 20, "slow-limit": 15, "tctl-temp": 90,
			"apu-skin-temp": 60, "max-gfxclk": 2000,
		},
		PerfMode: limits.PerfPowerSaving,
	})

	if err != nil {
		t.Fatalf("Apply error = %v, want per-parameter failures", err)
	}
	want := map[string]string{
		"fast-limit":    "set_fast_limit is not supported on this family",
		"slow-limit":    "set_slow_limit is not supported on this SMU",
		"apu-skin-temp": "set_apu_skin_temp_limit is rejected by SMU",
		"max-gfxclk":    "Failed to setmax_gfxclk_freq",
		"perfMode":      "set_power_saving is not supported on this family",
	}
	if !maps.Equal(res.Failed, want) {
		t.Fatalf("Failed = %v, want %v", res.Failed, want)
	}
}

func TestCLIApplyUnrecognizedRefusal(t *testing.T) {
	bin := stubBinary(t, `echo "set_vrmgfx_current is rejected by SMU"
exit 255
`)
	res, err := ryzenadj.NewCLI(bin).Apply(context.Background(), limits.Set{Values: map[string]float64{"stapm-limit": 15}})
	if err != nil {
		t.Fatalf("Apply error = %v", err)
	}
	if got := res.Failed[ryzenadj.UnknownFailure]; got != "set_vrmgfx_current is rejected by SMU" {
		t.Fatalf("Failed = %v", res.Failed)
	}
}

func TestCLIApplyPassesArgs(t *testing.T) {
	out := filepath.Join(t.TempDir(), "args")
	bin := stubBinary(t, `echo "$@" > `+out+"\n")
	a := ryzenadj.NewCLI(bin)

	if _, err := a.Apply(context.Background(), limits.Set{Values: map[string]float64{"slow-limit": 35}}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(out)
	if got := strings.TrimSpace(string(b)); got != "--slow-limit=35000" {
		t.Fatalf("args = %q", got)
	}
}

func TestCLINonZeroExitIsError(t *testing.T) {
	bin := stubBinary(t, `echo "Unable to init ryzenadj, check permission" >&2
exit 1
`)
	a := ryzenadj.NewCLI(bin)

	_, err := a.Info(context.Background())
	if err == nil || !strings.Contains(err.Error(), "Unable to init ryzenadj") {
		t.Fatalf("Info error = %v", err)
	}
	if _, err := a.Apply(context.Background(), limits.Set{Values: map[string]float64{"stapm-limit": 15}}); err == nil {
		t.Fatal("Apply: want error on non-zero exit without Failed lines")
	}
}

func TestCLIErrorTextIsTruncated(t *testing.T) {
	bin := stubBinary(t, `i=0; while [ $i -lt 100 ]; do printf 'xxxxxxxxxx' >&2; i=$((i+1)); done
exit 1
`)
	_, err := ryzenadj.NewCLI(bin).Info(context.Background())
	if err == nil {
		t.Fatal("want error")
	}
	if n := strings.Count(err.Error(), "x"); n > 500 {
		t.Fatalf("error text carries %d chars of stderr, want ≤500", n)
	}
}

func TestCLIMissingBinary(t *testing.T) {
	a := ryzenadj.NewCLI(filepath.Join(t.TempDir(), "no-such-ryzenadj"))
	if _, err := a.Info(context.Background()); err == nil {
		t.Fatal("want error for missing binary")
	}
}

func TestFakeApplyChangesLimits(t *testing.T) {
	a := ryzenadj.NewFake()
	ctx := context.Background()

	before, err := a.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if before.Limits["stapm-limit"] != 35 || before.Limits["fast-limit"] != 45 || before.Limits["tctl-temp"] != 95 {
		t.Fatalf("fake start limits = %v", before.Limits)
	}
	if _, err := a.Apply(ctx, limits.Set{Values: map[string]float64{"stapm-limit": 15, "tctl-temp": 80}}); err != nil {
		t.Fatal(err)
	}
	after, _ := a.Info(ctx)
	if after.Limits["stapm-limit"] != 15 || after.Limits["tctl-temp"] != 80 || after.Limits["fast-limit"] != 45 {
		t.Fatalf("fake limits after apply = %v", after.Limits)
	}
	if after.Live.StapmW == nil || *after.Live.StapmW >= 15 || after.Live.TctlC == nil || *after.Live.TctlC >= 80 {
		t.Fatalf("fake live must stay below limits: %+v", after.Live)
	}
	if !ryzenadj.IsFake(a) || !ryzenadj.IsFake(ryzenadj.NewSerialized(a, time.Second)) || ryzenadj.IsFake(ryzenadj.NewCLI("x")) {
		t.Fatal("IsFake must see the fake through the serializer only")
	}
}

type countingAdjuster struct {
	inFlight, maxInFlight, infoCalls atomic.Int32
}

func (c *countingAdjuster) enter() {
	n := c.inFlight.Add(1)
	for {
		m := c.maxInFlight.Load()
		if n <= m || c.maxInFlight.CompareAndSwap(m, n) {
			break
		}
	}
	time.Sleep(5 * time.Millisecond)
	c.inFlight.Add(-1)
}

func (c *countingAdjuster) Info(context.Context) (ryzenadj.Info, error) {
	c.infoCalls.Add(1)
	c.enter()
	return ryzenadj.Info{Limits: map[string]float64{"stapm-limit": 35}}, nil
}

func (c *countingAdjuster) Apply(context.Context, limits.Set) (ryzenadj.ApplyResult, error) {
	c.enter()
	return ryzenadj.ApplyResult{}, nil
}

func TestSerializedNoParallelCallsAndInfoCache(t *testing.T) {
	inner := &countingAdjuster{}
	a := ryzenadj.NewSerialized(inner, time.Hour)
	ctx := context.Background()

	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { _, _ = a.Apply(ctx, limits.Set{}) })
		wg.Go(func() { _, _ = a.Info(ctx) })
	}
	wg.Wait()
	if m := inner.maxInFlight.Load(); m != 1 {
		t.Fatalf("max parallel calls = %d, want 1", m)
	}

	_, _ = a.Apply(ctx, limits.Set{})
	before := inner.infoCalls.Load()
	for range 5 {
		info, _ := a.Info(ctx)
		info.Limits["stapm-limit"] = 1 // a copy: the cache must not change
	}
	if got := inner.infoCalls.Load() - before; got != 1 {
		t.Fatalf("Info calls within TTL = %d, want 1", got)
	}
	if info, _ := a.Info(ctx); info.Limits["stapm-limit"] != 35 {
		t.Fatalf("cached Info was mutated through a returned copy")
	}
	_, _ = a.Apply(ctx, limits.Set{})
	_, _ = a.Info(ctx)
	if got := inner.infoCalls.Load() - before; got != 2 {
		t.Fatalf("Apply must drop the Info cache: calls = %d, want 2", got)
	}
}

const infoNoTable = `CPU Family: Hawk Point
SMU BIOS Interface Version: 25
Version: v0.19.0
PM Table Version: 4c0009
|        Name         |   Value   |     Parameter      |
|---------------------|-----------|--------------------|
| STAPM LIMIT         |       nan | stapm-limit        |
| STAPM VALUE         |     7.412 |                    |
`

func TestParseInfoWithoutLimitsIsErrNoTable(t *testing.T) {
	_, err := ryzenadj.ParseInfo(infoNoTable)
	if !errors.Is(err, ryzenadj.ErrNoTable) {
		t.Fatalf("ParseInfo error = %v, want ErrNoTable", err)
	}
	if !strings.Contains(err.Error(), "PM Table Version: 4c0009") {
		t.Fatalf("error text must carry the output: %q", err)
	}
}

func TestCLIInfoExitZeroWithoutLimitsIsError(t *testing.T) {
	out := filepath.Join(t.TempDir(), "info.txt")
	if err := os.WriteFile(out, []byte(infoNoTable), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := stubBinary(t, "cat '"+out+"'\nexit 0\n")

	_, err := ryzenadj.NewCLI(bin).Info(context.Background())
	if !errors.Is(err, ryzenadj.ErrNoTable) {
		t.Fatalf("Info error = %v, want ErrNoTable", err)
	}
}

func TestCLIInfoExitZeroWithoutLimitsCarriesStdoutAndStderr(t *testing.T) {
	bin := stubBinary(t, "echo 'out-marker PM Table Version: 4c0009'\necho 'err-marker cannot open /dev/mem' >&2\nexit 0\n")

	_, err := ryzenadj.NewCLI(bin).Info(context.Background())
	if !errors.Is(err, ryzenadj.ErrNoTable) {
		t.Fatalf("Info error = %v, want ErrNoTable", err)
	}
	for _, want := range []string{"out-marker", "err-marker"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error must carry %q from both streams: %q", want, err)
		}
	}
	if n := len([]rune(err.Error())); n > 600 {
		t.Fatalf("error text too long: %d runes", n)
	}
}

func TestCLIApplyKeepsEveryUnrecognizedRefusal(t *testing.T) {
	bin := stubBinary(t, `echo "set_vrmgfx_current is rejected by SMU"
echo "Successfully set stapm_limit to 15000"
echo "set_oc_volt_all is not supported on this family"
exit 255
`)
	res, err := ryzenadj.NewCLI(bin).Apply(context.Background(), limits.Set{Values: map[string]float64{"stapm-limit": 15}})
	if err != nil {
		t.Fatalf("Apply error = %v", err)
	}
	want := "set_vrmgfx_current is rejected by SMU\nset_oc_volt_all is not supported on this family"
	if got := res.Failed[ryzenadj.UnknownFailure]; got != want {
		t.Fatalf("Failed[unknown] = %q, want %q", got, want)
	}
}

// Expected numbers were computed by hand: 0x100000 + n for negative n.
func TestArgsCurveOptimizerEncoding(t *testing.T) {
	cases := []struct {
		n    float64
		want string
	}{
		{-1, "1048575"},  // 0xFFFFF
		{-20, "1048556"}, // 0xFFFEC
		{-30, "1048546"}, // 0xFFFE2
		{0, "0"},
	}
	for _, c := range cases {
		got := ryzenadj.Args(limits.Set{Values: map[string]float64{"set-coall": c.n, "set-cogfx": c.n}})
		want := []string{"--set-coall=" + c.want, "--set-cogfx=" + c.want}
		if !slices.Equal(got, want) {
			t.Errorf("Args(%v) = %v, want %v", c.n, got, want)
		}
	}
	// Offsets go after the limits, in the same call.
	got := ryzenadj.Args(limits.Set{Values: map[string]float64{"set-coall": -5, "stapm-limit": 15}})
	if want := []string{"--stapm-limit=15000", "--set-coall=1048571"}; !slices.Equal(got, want) {
		t.Fatalf("Args = %v, want %v", got, want)
	}
}

func TestCLIApplyCurveOptimizerRefusal(t *testing.T) {
	bin := stubBinary(t, `echo "set_coall is rejected by SMU"
echo "set_cogfx is not supported on this family"
exit 255
`)
	res, err := ryzenadj.NewCLI(bin).Apply(context.Background(), limits.Set{Values: map[string]float64{"set-coall": -10, "set-cogfx": -5}})
	if err != nil {
		t.Fatalf("Apply error = %v", err)
	}
	want := map[string]string{
		"set-coall": "set_coall is rejected by SMU",
		"set-cogfx": "set_cogfx is not supported on this family",
	}
	if !maps.Equal(res.Failed, want) {
		t.Fatalf("Failed = %v, want %v", res.Failed, want)
	}
}
