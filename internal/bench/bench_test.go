package bench_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"ryzen-admin/internal/bench"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/ryzenadj"
)

type stubAdj struct {
	mu    sync.Mutex
	live  ryzenadj.Live
	loads []bool
}

func ptr(v float64) *float64 { return &v }

func newStub(fastW, tctlC float64) *stubAdj {
	return &stubAdj{live: ryzenadj.Live{StapmW: ptr(fastW - 5), FastW: ptr(fastW), SlowW: ptr(fastW - 2), TctlC: ptr(tctlC)}}
}

func (s *stubAdj) Info(context.Context) (ryzenadj.Info, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return ryzenadj.Info{Limits: map[string]float64{"stapm-limit": 35}, Live: s.live}, nil
}

func (s *stubAdj) Apply(context.Context, limits.Set) (ryzenadj.ApplyResult, error) {
	return ryzenadj.ApplyResult{}, nil
}

func (s *stubAdj) SetLoad(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loads = append(s.loads, on)
}

func (s *stubAdj) setTctl(v float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live.TctlC = ptr(v)
}

func (s *stubAdj) dropTctl() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live.TctlC = nil
}

func noStressNg(t *testing.T) string { return filepath.Join(t.TempDir(), "stress-ng") }

var meta = bench.StartMeta{Mode: "balance", Limits: map[string]float64{"stapm-limit": 35, "fast-limit": 45}, StopTempC: 100}

func waitDone(t *testing.T, r *bench.Runner, within time.Duration) bench.Summary {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		snap := r.Snapshot(0)
		if !snap.Running && snap.Summary != nil {
			return *snap.Summary
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("run did not finish within %v", within)
	return bench.Summary{}
}

func waitSamples(t *testing.T, r *bench.Runner, ok func([]bench.Sample) bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if ok(r.Snapshot(0).Samples) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("samples did not reach the expected state")
}

func TestStartValidatesRequest(t *testing.T) {
	r := bench.NewRunner(newStub(40, 70), bench.Options{StressNgPath: noStressNg(t), Second: 5 * time.Millisecond})
	cases := map[string]struct {
		req   bench.Request
		field string
		code  string
	}{
		"too short":   {bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 9}, "durationSec", limits.CodeOutOfRange},
		"too long":    {bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 365*86400 + 1}, "durationSec", limits.CodeOutOfRange},
		"bad load":    {bench.Request{Load: "gpu", Threads: bench.ThreadsOne, DurationSec: 60}, "load", limits.CodeInvalid},
		"bad threads": {bench.Request{Load: bench.LoadBuiltin, Threads: "half", DurationSec: 60}, "threads", limits.CodeInvalid},
	}
	for name, c := range cases {
		_, err := r.Start(context.Background(), c.req, meta)
		var ve *bench.ValidationError
		if !errors.As(err, &ve) || len(ve.Fields) != 1 || ve.Fields[0].Field != c.field || ve.Fields[0].Code != c.code {
			t.Errorf("%s: err = %v", name, err)
			continue
		}
		if c.field == "durationSec" && (ve.Fields[0].Min != 10 || ve.Fields[0].Max != 365*86400) {
			t.Errorf("%s: bounds = %+v", name, ve.Fields[0])
		}
	}
	if r.Snapshot(0).Running {
		t.Fatal("invalid request must not start a run")
	}
}

func TestBuiltinRunCompletesWithSummary(t *testing.T) {
	adj := newStub(40, 70)
	var (
		mu       sync.Mutex
		finished []bench.Summary
	)
	freqDir := t.TempDir()
	for i, khz := range []string{"3000000\n", "4000000\n"} {
		dir := filepath.Join(freqDir, "cpu"+string(rune('0'+i)), "cpufreq")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "scaling_cur_freq"), []byte(khz), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := bench.NewRunner(adj, bench.Options{
		StressNgPath: noStressNg(t),
		FreqGlob:     filepath.Join(freqDir, "cpu*", "cpufreq", "scaling_cur_freq"),
		Second:       10 * time.Millisecond,
		OnFinish: func(s bench.Summary) {
			mu.Lock()
			defer mu.Unlock()
			finished = append(finished, s)
		},
	})

	run, err := r.Start(context.Background(), bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 10}, meta)
	if err != nil {
		t.Fatal(err)
	}
	if run.Workers != 1 || run.Mode != "balance" || run.Limits["fast-limit"] != 45 || run.ID == "" {
		t.Fatalf("run = %+v", run)
	}
	if _, err := r.Start(context.Background(), bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 10}, meta); !errors.Is(err, bench.ErrRunning) {
		t.Fatalf("second start err = %v, want ErrRunning", err)
	}

	sum := waitDone(t, r, 15*time.Second)
	if sum.StopReason != "completed" || sum.Error != "" {
		t.Fatalf("reason = %q (%q)", sum.StopReason, sum.Error)
	}
	if sum.DurationSec < 9.5 || sum.DurationSec > 13 {
		t.Errorf("duration = %v, want ~10", sum.DurationSec)
	}
	if sum.AvgPowerW != 40 || sum.PeakPowerW != 40 || sum.MaxTctlC != 70 {
		t.Errorf("power avg/peak = %v/%v, tctl = %v; want 40/40, 70", sum.AvgPowerW, sum.PeakPowerW, sum.MaxTctlC)
	}
	if sum.AvgFreqMHz == nil || *sum.AvgFreqMHz != 3500 {
		t.Errorf("avg freq = %v, want 3500", sum.AvgFreqMHz)
	}
	if sum.Score <= 0 || sum.ScoreUnit != "ops/s" || sum.Load != bench.LoadBuiltin || sum.Threads != bench.ThreadsOne {
		t.Errorf("score = %v %q, load %q/%q", sum.Score, sum.ScoreUnit, sum.Load, sum.Threads)
	}
	if sum.Mode != "balance" || sum.Limits["stapm-limit"] != 35 || sum.ID != run.ID {
		t.Errorf("mode/limits/id = %q %v %q", sum.Mode, sum.Limits, sum.ID)
	}

	snap := r.Snapshot(0)
	// Under host load the ticker drops ticks and there can be well under ten samples; this
	// lower bound is only for the checks below (they need at least two).
	if n := len(snap.Samples); n < 2 || n > 12 || snap.Next != n {
		t.Fatalf("samples = %d next = %d, want 2..12 (~10)", n, snap.Next)
	}
	first := snap.Samples[0]
	if first.T <= 0 || first.FastW == nil || *first.FastW != 40 || first.Rate == nil || *first.Rate <= 0 || first.FreqMHz == nil || *first.FreqMHz != 3500 {
		t.Errorf("first sample = %+v", first)
	}
	if tail := r.Snapshot(snap.Next - 2); len(tail.Samples) != 2 || tail.Samples[1].T != snap.Samples[len(snap.Samples)-1].T {
		t.Errorf("since: got %d samples", len(tail.Samples))
	}
	if len(r.Snapshot(snap.Next+5).Samples) != 0 {
		t.Error("since beyond the end must give no samples")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(finished) != 1 || finished[0].ID != run.ID {
		t.Errorf("OnFinish calls = %d", len(finished))
	}
}

func TestFrequencyUnavailableIsNull(t *testing.T) {
	r := bench.NewRunner(newStub(40, 70), bench.Options{
		StressNgPath: noStressNg(t), FreqGlob: filepath.Join(t.TempDir(), "nothing*"), Second: 5 * time.Millisecond,
	})
	if _, err := r.Start(context.Background(), bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 10}, meta); err != nil {
		t.Fatal(err)
	}
	sum := waitDone(t, r, 15*time.Second)
	if sum.AvgFreqMHz != nil || sum.StopReason != "completed" {
		t.Errorf("avg freq = %v reason = %q, want null and completed", sum.AvgFreqMHz, sum.StopReason)
	}
	for _, s := range r.Snapshot(0).Samples {
		if s.FreqMHz != nil {
			t.Fatalf("sample freq = %v, want null", *s.FreqMHz)
		}
	}
}

func TestStopEndsRunQuickly(t *testing.T) {
	r := bench.NewRunner(newStub(40, 70), bench.Options{StressNgPath: noStressNg(t), Second: 20 * time.Millisecond})
	if _, err := r.Start(context.Background(), bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsAll, DurationSec: 7200}, meta); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	began := time.Now()
	if err := r.Stop(); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > 15*time.Second {
		t.Fatalf("stop took %v", took)
	}
	snap := r.Snapshot(0)
	if snap.Running || snap.Summary == nil || snap.Summary.StopReason != "stopped" || snap.Summary.Threads != bench.ThreadsAll {
		t.Fatalf("after stop: running=%v summary=%+v", snap.Running, snap.Summary)
	}
	if err := r.Stop(); err != nil {
		t.Fatalf("second stop: %v", err)
	}
}

func TestOverheatStopsRun(t *testing.T) {
	adj := newStub(40, 70)
	r := bench.NewRunner(adj, bench.Options{StressNgPath: noStressNg(t), Second: 10 * time.Millisecond})
	m := meta
	m.StopTempC = 90
	if _, err := r.Start(context.Background(), bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 600}, m); err != nil {
		t.Fatal(err)
	}
	time.Sleep(35 * time.Millisecond)
	adj.setTctl(90)
	sum := waitDone(t, r, 15*time.Second)
	if sum.StopReason != "overheat" || sum.MaxTctlC != 90 {
		t.Fatalf("reason = %q max tctl = %v, want overheat at 90", sum.StopReason, sum.MaxTctlC)
	}
}

func TestStressNgMissing(t *testing.T) {
	r := bench.NewRunner(newStub(40, 70), bench.Options{StressNgPath: noStressNg(t), Second: 5 * time.Millisecond})
	if r.StressNgAvailable() || r.Snapshot(0).StressNgAvailable {
		t.Fatal("stress-ng must be reported missing")
	}
	_, err := r.Start(context.Background(), bench.Request{Load: bench.LoadStressNg, Threads: bench.ThreadsAll, DurationSec: 60}, meta)
	if !errors.Is(err, bench.ErrStressNgMissing) {
		t.Fatalf("err = %v, want ErrStressNgMissing", err)
	}
}

func TestStartRefusedWithoutTemperature(t *testing.T) {
	adj := newStub(40, 70)
	adj.dropTctl()
	r := bench.NewRunner(adj, bench.Options{StressNgPath: noStressNg(t), Second: 5 * time.Millisecond})
	_, err := r.Start(context.Background(), bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 60}, meta)
	var ve *bench.ValidationError
	if !errors.As(err, &ve) || len(ve.Fields) != 1 || ve.Fields[0].Field != "tctlC" || ve.Fields[0].Code != "no_temperature" {
		t.Fatalf("err = %v, want validation tctlC:no_temperature", err)
	}
	if r.Snapshot(0).Running {
		t.Fatal("run must not start without temperature")
	}
}

// 5 consecutive samples without Tctl.
func TestTemperatureLostStopsRun(t *testing.T) {
	adj := newStub(40, 70)
	r := bench.NewRunner(adj, bench.Options{StressNgPath: noStressNg(t), Second: 10 * time.Millisecond})
	if _, err := r.Start(context.Background(), bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 600}, meta); err != nil {
		t.Fatal(err)
	}
	time.Sleep(35 * time.Millisecond)
	adj.dropTctl()
	sum := waitDone(t, r, 15*time.Second)
	if sum.StopReason != "error" || sum.Error != "no_temperature" {
		t.Fatalf("reason = %q error = %q, want error/no_temperature", sum.StopReason, sum.Error)
	}
	missing := 0
	for _, s := range r.Snapshot(0).Samples {
		if s.TctlC == nil {
			missing++
		}
	}
	if missing != 5 {
		t.Errorf("samples without Tctl = %d, want exactly 5 before the stop", missing)
	}
}

func TestShortTemperatureGapKeepsRunning(t *testing.T) {
	adj := newStub(40, 70)
	r := bench.NewRunner(adj, bench.Options{StressNgPath: noStressNg(t), Second: 30 * time.Millisecond})
	if _, err := r.Start(context.Background(), bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 10}, meta); err != nil {
		t.Fatal(err)
	}
	waitSamples(t, r, func(ss []bench.Sample) bool { return len(ss) >= 1 })
	adj.dropTctl()
	// Count samples, not milliseconds, or a slowed test goroutine would stretch the gap to
	// the limit.
	waitSamples(t, r, func(ss []bench.Sample) bool {
		missing := 0
		for _, s := range ss {
			if s.TctlC == nil {
				missing++
			}
		}
		return missing >= 2
	})
	adj.setTctl(70)
	sum := waitDone(t, r, 15*time.Second)
	if sum.StopReason != "completed" {
		t.Fatalf("reason = %q (%q), want completed", sum.StopReason, sum.Error)
	}
}

// Only overflow protection (365 days) bounds the duration.
func TestStartAcceptsLongDurations(t *testing.T) {
	for _, sec := range []int{7201, 86400} {
		r := bench.NewRunner(newStub(40, 70), bench.Options{StressNgPath: noStressNg(t), Second: 5 * time.Millisecond})
		run, err := r.Start(context.Background(), bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: sec}, meta)
		if err != nil {
			t.Fatalf("%d s: %v", sec, err)
		}
		if run.DurationSec != sec {
			t.Errorf("%d s: run duration = %d", sec, run.DurationSec)
		}
		_ = r.Stop()
	}
}
