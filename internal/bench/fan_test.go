package bench_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"ryzen-admin/internal/bench"
)

func TestSamplesCarryFanAndSummaryAveragesRPM(t *testing.T) {
	var mu sync.Mutex
	rpms := []float64{900, 1500, 2100}
	n := 0
	sampler := func() []bench.FanSample {
		mu.Lock()
		defer mu.Unlock()
		rpm := rpms[n%len(rpms)]
		n++
		pct := rpm / 30
		return []bench.FanSample{{ID: "it8613:2", RPM: &rpm, Pct: &pct}}
	}
	r := bench.NewRunner(newStub(40, 70), bench.Options{Fake: true, StressNgPath: noStressNg(t), Second: 5 * time.Millisecond, Fans: sampler})
	if _, err := r.Start(context.Background(), bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 12}, meta); err != nil {
		t.Fatal(err)
	}
	sum := waitDone(t, r, 15*time.Second)

	samples := r.Snapshot(0).Samples
	if len(samples) == 0 || samples[0].FanRPM == nil || samples[0].FanPct == nil {
		t.Fatalf("samples without fan: %+v", samples)
	}
	if *samples[0].FanRPM != 900 || *samples[0].FanPct != 30 {
		t.Errorf("first sample fan = %v rpm %v %%, want 900 / 30", *samples[0].FanRPM, *samples[0].FanPct)
	}
	if sum.MaxFanRPM == nil || *sum.MaxFanRPM != 2100 {
		t.Errorf("maxFanRPM = %v, want 2100", sum.MaxFanRPM)
	}
	var total float64
	for _, s := range samples {
		total += *s.FanRPM
	}
	want := float64(int(total/float64(len(samples)) + 0.5))
	if sum.AvgFanRPM == nil || *sum.AvgFanRPM != want {
		t.Errorf("avgFanRPM = %v, want %v", sum.AvgFanRPM, want)
	}
}

func TestNoFanLeavesFanFieldsNull(t *testing.T) {
	r := bench.NewRunner(newStub(40, 70), bench.Options{Fake: true, StressNgPath: noStressNg(t), Second: 5 * time.Millisecond})
	if _, err := r.Start(context.Background(), bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 10}, meta); err != nil {
		t.Fatal(err)
	}
	sum := waitDone(t, r, 15*time.Second)
	if sum.AvgFanRPM != nil || sum.MaxFanRPM != nil || r.Snapshot(0).Samples[0].FanRPM != nil {
		t.Errorf("no fan: summary %v/%v", sum.AvgFanRPM, sum.MaxFanRPM)
	}
}

// The legacy fields describe the first fan.
func TestSamplesCarryEveryFan(t *testing.T) {
	var mu sync.Mutex
	n := 0.0
	sampler := func() []bench.FanSample {
		mu.Lock()
		defer mu.Unlock()
		n++
		a, b := 1000+100*n, 500.0
		return []bench.FanSample{{ID: "it8613:2", RPM: &a}, {ID: "nct6798:1", RPM: &b}}
	}
	r := bench.NewRunner(newStub(40, 70), bench.Options{Fake: true, StressNgPath: noStressNg(t), Second: 5 * time.Millisecond, Fans: sampler})
	if _, err := r.Start(context.Background(), bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 10}, meta); err != nil {
		t.Fatal(err)
	}
	sum := waitDone(t, r, 15*time.Second)

	samples := r.Snapshot(0).Samples
	if len(samples[0].Fans) != 2 || samples[0].Fans[1].ID != "nct6798:1" || *samples[0].Fans[1].RPM != 500 {
		t.Fatalf("first sample fans = %+v", samples[0].Fans)
	}
	last := *samples[len(samples)-1].Fans[0].RPM
	if len(sum.Fans) != 2 || sum.Fans[0].ID != "it8613:2" || sum.Fans[0].MaxRPM == nil || *sum.Fans[0].MaxRPM != last {
		t.Fatalf("summary fans = %+v, want it8613:2 max %v", sum.Fans, last)
	}
	if s := sum.Fans[1]; s.ID != "nct6798:1" || s.AvgRPM == nil || *s.AvgRPM != 500 || *s.MaxRPM != 500 {
		t.Errorf("summary nct6798:1 = %+v, want avg/max 500", s)
	}
	if sum.MaxFanRPM == nil || *sum.MaxFanRPM != last {
		t.Errorf("compat maxFanRPM = %v, want the first fan's %v", sum.MaxFanRPM, last)
	}
}
