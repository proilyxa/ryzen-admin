package bench_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"ryzen-admin/internal/bench"
	"ryzen-admin/internal/cpufreq"
)

// Mode and limits stay the same; only the frequency change makes the event.
func TestFreqChangeIsRecorded(t *testing.T) {
	var mu sync.Mutex
	maxMHz, profile := 5137.904, cpufreq.ProfilePerformance
	current := func() bench.Current {
		mu.Lock()
		defer mu.Unlock()
		v := maxMHz
		return bench.Current{Mode: "balance", Freq: &cpufreq.Setting{MaxMHz: &v, Profile: profile}}
	}
	adj := &scriptAdj{fastW: 40, afterAt: 1 << 30, before: map[string]float64{"stapm-limit": 35, "fast-limit": 45}}
	r := bench.NewRunner(adj, bench.Options{StressNgPath: noStressNg(t), Second: 5 * time.Millisecond, Current: current})
	m := meta
	m.Freq = current().Freq
	run, err := r.Start(context.Background(), bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 7200}, m)
	if err != nil {
		t.Fatal(err)
	}
	if run.Freq == nil || *run.Freq.MaxMHz != 5137.904 || run.Changes[0].Freq == nil || run.Changes[0].Freq.Profile != cpufreq.ProfilePerformance {
		t.Fatalf("start freq = %+v, changes = %+v", run.Freq, run.Changes)
	}
	waitRun(t, r, func(s bench.Snapshot) bool { return len(s.Samples) >= 3 })
	mu.Lock()
	maxMHz, profile = 3000, cpufreq.ProfileSaving
	mu.Unlock()
	waitRun(t, r, func(s bench.Snapshot) bool { return s.Run != nil && len(s.Run.Changes) == 2 })
	waitRun(t, r, func(s bench.Snapshot) bool { return len(s.Samples) >= 8 })
	_ = r.Stop()

	snap := r.Snapshot(0)
	c := snap.Run.Changes
	if len(c) != 2 || c[1].Mode != "balance" || c[1].Freq == nil || *c[1].Freq.MaxMHz != 3000 || c[1].Freq.Profile != cpufreq.ProfileSaving {
		t.Fatalf("changes = %+v", c)
	}
	if snap.Summary == nil || snap.Summary.Freq == nil || *snap.Summary.Freq.MaxMHz != 5137.904 || len(snap.Summary.Changes) != 2 {
		t.Fatalf("summary = %+v", snap.Summary)
	}
}
