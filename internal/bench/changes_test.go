package bench_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"ryzen-admin/internal/bench"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/ryzenadj"
)

// scriptAdj changes limits from a given Info call on (call 0 is the run start).
type scriptAdj struct {
	mu      sync.Mutex
	calls   int
	fastW   float64
	before  map[string]float64
	after   map[string]float64
	afterAt int
}

func (s *scriptAdj) Info(context.Context) (ryzenadj.Info, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lim := s.before
	if s.calls >= s.afterAt {
		lim = s.after
		s.fastW = 25
	}
	s.calls++
	tctl, fast := 70.0, s.fastW
	return ryzenadj.Info{Limits: lim, Live: ryzenadj.Live{FastW: &fast, TctlC: &tctl}}, nil
}

func (s *scriptAdj) Apply(context.Context, limits.Set) (ryzenadj.ApplyResult, error) {
	return ryzenadj.ApplyResult{}, nil
}

func waitRun(t *testing.T, r *bench.Runner, ok func(bench.Snapshot) bool) bench.Snapshot {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if s := r.Snapshot(0); ok(s) {
			return s
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("run did not reach the expected state")
	return bench.Snapshot{}
}

func TestLimitsChangeFromInfoIsRecorded(t *testing.T) {
	adj := &scriptAdj{fastW: 40, afterAt: 4,
		before: map[string]float64{"stapm-limit": 35, "fast-limit": 45},
		after:  map[string]float64{"stapm-limit": 25, "fast-limit": 30}}
	r := bench.NewRunner(adj, bench.Options{StressNgPath: noStressNg(t), Second: 5 * time.Millisecond})
	if _, err := r.Start(context.Background(), bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 7200}, meta); err != nil {
		t.Fatal(err)
	}
	waitRun(t, r, func(s bench.Snapshot) bool { return len(s.Samples) >= 8 })
	_ = r.Stop()
	snap := r.Snapshot(0)
	c := snap.Run.Changes
	// Info call 4 is the third sample (call 0 is the start).
	if len(c) != 2 || c[0].T != 0 || c[0].Limits["fast-limit"] != 45 || c[1].T != snap.Samples[3].T ||
		c[1].Mode != "balance" || c[1].Limits["fast-limit"] != 30 || c[1].Limits["stapm-limit"] != 25 {
		t.Fatalf("changes = %+v", c)
	}
	sum := snap.Summary
	if len(sum.Changes) != 2 || len(sum.Segments) != 2 {
		t.Fatalf("summary changes/segments = %d/%d", len(sum.Changes), len(sum.Segments))
	}
	a, b := sum.Segments[0], sum.Segments[1]
	if a.AvgPowerW == nil || *a.AvgPowerW != 40 || b.AvgPowerW == nil || *b.AvgPowerW != 25 || a.To != b.From || b.From != c[1].T {
		t.Fatalf("segments = %+v / %+v", a, b)
	}
	if a.AvgTctlC == nil || *a.AvgTctlC != 70 || a.Score == nil || b.Score == nil || b.Limits["fast-limit"] != 30 {
		t.Fatalf("segment values = %+v / %+v", a, b)
	}
}

func TestChangeInNextSampleMergesWithPrevious(t *testing.T) {
	adj := &scriptAdj{fastW: 40, afterAt: 4,
		before: map[string]float64{"stapm-limit": 35, "fast-limit": 45},
		after:  map[string]float64{"stapm-limit": 25, "fast-limit": 30}}
	var (
		mu    sync.Mutex
		calls int
	)
	current := func() bench.Current {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if calls >= 5 { // one sample after the limits
			return bench.Current{Mode: "quiet"}
		}
		return bench.Current{Mode: "balance"}
	}
	r := bench.NewRunner(adj, bench.Options{StressNgPath: noStressNg(t), Second: 5 * time.Millisecond, Current: current})
	if _, err := r.Start(context.Background(), bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 7200}, meta); err != nil {
		t.Fatal(err)
	}
	waitRun(t, r, func(s bench.Snapshot) bool { return len(s.Samples) >= 8 })
	_ = r.Stop()
	snap := r.Snapshot(0)
	c := snap.Run.Changes
	if len(c) != 2 || c[1].T != snap.Samples[3].T || c[1].Mode != "quiet" || c[1].Limits["fast-limit"] != 30 {
		t.Fatalf("changes = %+v", c)
	}
}
