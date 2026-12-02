package core_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"ryzen-admin/internal/bench"
	"ryzen-admin/internal/core"
	"ryzen-admin/internal/store"
)

func benchService(t *testing.T, b *board) (*core.Service, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	opts := bench.Options{Fake: true, StressNgPath: filepath.Join(t.TempDir(), "none"), Second: 5 * time.Millisecond}
	return core.New(b, st, slog.New(slog.NewTextHandler(io.Discard, nil)), core.WithBench(opts)), st
}

func waitBench(t *testing.T, svc *core.Service) core.BenchState {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if s := svc.BenchSnapshot(0); !s.Running && s.Summary != nil {
			return s
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("bench did not finish")
	return core.BenchState{}
}

func TestBenchRunGoesToHistoryWithModeAndLimits(t *testing.T) {
	b := newBoard()
	svc, st := benchService(t, b)
	if _, err := svc.ApplyPreset(ctx, "balance"); err != nil {
		t.Fatal(err)
	}
	_ = st.Update(func(s *store.State) error {
		s.Settings.BenchStopTempC = 95
		for i := range 20 {
			s.BenchHistory = append(s.BenchHistory, bench.Summary{ID: fmt.Sprint("old", i)})
		}
		return nil
	})

	run, err := svc.BenchStart(ctx, bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 10})
	if err != nil {
		t.Fatal(err)
	}
	if run.Mode != "balance" || run.StopTempC != 95 || run.Limits["stapm-limit"] != 35 || run.Limits["tctl-temp"] != 85 || len(run.Limits) != 4 {
		t.Fatalf("run = %+v", run)
	}
	if _, err := svc.BenchStart(ctx, bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 10}); !errors.Is(err, bench.ErrRunning) {
		t.Fatalf("second start = %v", err)
	}

	got := waitBench(t, svc)
	h := st.Get().BenchHistory
	if len(h) != 20 || h[0].ID != run.ID || h[1].ID != "old0" || h[0].Mode != "balance" || h[0].StopReason != "completed" {
		t.Fatalf("history len=%d first=%+v", len(h), h[0])
	}
	if len(got.History) != 20 || got.History[0].ID != run.ID || got.Summary.ID != run.ID {
		t.Fatalf("snapshot history/summary mismatch")
	}

	if err := svc.BenchClearHistory(""); err != nil {
		t.Fatal(err)
	}
	if h := st.Get().BenchHistory; len(h) != 0 || len(svc.BenchSnapshot(0).History) != 0 {
		t.Fatalf("history after clear = %d", len(h))
	}
}

func TestBenchWithNothingSelectedAndStop(t *testing.T) {
	b := newBoard()
	svc, _ := benchService(t, b)
	run, err := svc.BenchStart(ctx, bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 10})
	if err != nil {
		t.Fatal(err)
	}
	if run.Mode != "none" || run.StopTempC != 100 {
		t.Fatalf("run = %+v", run)
	}
	svc.BenchStop()
	if s := svc.BenchSnapshot(0); s.Running || s.Summary.StopReason != "stopped" {
		t.Fatalf("after stop: %+v", s.Summary)
	}
}

func TestBenchStartValidation(t *testing.T) {
	svc, _ := benchService(t, newBoard())
	_, err := svc.BenchStart(ctx, bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 5})
	var ve *core.ValidationError
	if !errors.As(err, &ve) || len(ve.Fields) != 1 || ve.Fields[0].Field != "durationSec" {
		t.Fatalf("err = %v", err)
	}
	_, err = svc.BenchStart(ctx, bench.Request{Load: bench.LoadStressNg, Threads: bench.ThreadsOne, DurationSec: 60})
	if !errors.Is(err, bench.ErrStressNgMissing) || svc.BenchSnapshot(0).StressNgAvailable {
		t.Fatalf("stress-ng err = %v", err)
	}
}

func TestRunExitStopsBench(t *testing.T) {
	svc, st := benchService(t, newBoard())
	runCtx, cancel := context.WithCancel(ctx)
	exited := make(chan struct{})
	go func() { svc.Run(runCtx); close(exited) }()
	if _, err := svc.BenchStart(ctx, bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsAll, DurationSec: 7200}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case <-exited:
	case <-time.After(15 * time.Second):
		t.Fatal("Run did not exit")
	}
	if s := svc.BenchSnapshot(0); s.Running {
		t.Fatal("bench still running after service stop")
	}
	if h := st.Get().BenchHistory; len(h) != 1 || h[0].StopReason != "stopped" {
		t.Fatalf("history = %+v", h)
	}
}

func TestBenchStopTempSetting(t *testing.T) {
	svc, _ := benchService(t, newBoard())
	for _, c := range []struct {
		v  int
		ok bool
	}{{59, false}, {106, false}, {60, true}, {105, true}} {
		in := svc.Settings()
		in.BenchStopTempC = c.v
		_, err := svc.UpdateSettings(in)
		var ve *core.ValidationError
		if c.ok != (err == nil) || (!c.ok && (!errors.As(err, &ve) || ve.Fields[0].Field != "benchStopTempC" || ve.Fields[0].Min != 60 || ve.Fields[0].Max != 105)) {
			t.Errorf("benchStopTempC=%d: err = %v", c.v, err)
		}
	}
	if svc.Settings().BenchStopTempC != 105 {
		t.Fatalf("saved = %d", svc.Settings().BenchStopTempC)
	}
}

func TestBenchClearHistoryDropsLastSummary(t *testing.T) {
	svc, _ := benchService(t, newBoard())
	if _, err := svc.BenchStart(ctx, bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 10}); err != nil {
		t.Fatal(err)
	}
	if s := waitBench(t, svc); s.Summary == nil {
		t.Fatal("no summary after run")
	}
	if err := svc.BenchClearHistory(""); err != nil {
		t.Fatal(err)
	}
	if s := svc.BenchSnapshot(0); s.Summary != nil || len(s.History) != 0 {
		t.Fatalf("after clear: summary = %+v history = %d", s.Summary, len(s.History))
	}
}

func TestBenchClearHistoryDuringRunKeepsRun(t *testing.T) {
	svc, st := benchService(t, newBoard())
	run, err := svc.BenchStart(ctx, bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 10})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.BenchClearHistory(""); err != nil {
		t.Fatal(err)
	}
	if s := svc.BenchSnapshot(0); !s.Running || s.Run == nil || s.Run.ID != run.ID {
		t.Fatalf("run lost after clear: %+v", s.Run)
	}
	s := waitBench(t, svc)
	if s.Summary.ID != run.ID || len(st.Get().BenchHistory) != 1 {
		t.Fatalf("summary = %+v history = %d", s.Summary, len(st.Get().BenchHistory))
	}
}

// A run that finished while the user clicked Clear history was not seen by the client, so it survives.
func TestBenchClearHistoryKeepsUnseenRun(t *testing.T) {
	svc, st := benchService(t, newBoard())
	runOnce := func() string {
		t.Helper()
		run, err := svc.BenchStart(ctx, bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 10})
		if err != nil {
			t.Fatal(err)
		}
		if s := waitBench(t, svc); s.Summary.ID != run.ID {
			t.Fatalf("summary = %s, want %s", s.Summary.ID, run.ID)
		}
		return run.ID
	}
	seen := runOnce()
	unseen := runOnce()

	if err := svc.BenchClearHistory(seen); err != nil {
		t.Fatal(err)
	}
	s := svc.BenchSnapshot(0)
	if s.Summary == nil || s.Summary.ID != unseen {
		t.Fatalf("after clear: summary = %+v, want the unseen run %s", s.Summary, unseen)
	}
	if h := st.Get().BenchHistory; len(h) != 1 || h[0].ID != unseen {
		t.Fatalf("after clear: history = %v, want only %s", h, unseen)
	}

	if err := svc.BenchClearHistory(unseen); err != nil {
		t.Fatal(err)
	}
	if s := svc.BenchSnapshot(0); s.Summary != nil || len(s.History) != 0 {
		t.Fatalf("second clear: summary = %+v history = %d", s.Summary, len(s.History))
	}
}

func TestBenchRecordsPresetChangeDuringRun(t *testing.T) {
	svc, st := benchService(t, newBoard())
	if _, err := svc.ApplyPreset(ctx, "performance"); err != nil {
		t.Fatal(err)
	}
	run, err := svc.BenchStart(ctx, bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 7200})
	if err != nil {
		t.Fatal(err)
	}
	if len(run.Changes) != 1 || run.Changes[0].T != 0 || run.Changes[0].Mode != "performance" || run.Changes[0].Limits["fast-limit"] != 65 {
		t.Fatalf("start changes = %+v", run.Changes)
	}
	waitFor(t, func() bool { return svc.BenchSnapshot(0).Next >= 3 })
	if _, err := svc.ApplyPreset(ctx, "balance"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		r := svc.BenchSnapshot(0).Run
		return r != nil && len(r.Changes) == 2 && r.Changes[1].Mode == "balance"
	})
	waitFor(t, func() bool { return len(svc.BenchSnapshot(0).Samples) >= 8 })
	svc.BenchStop()

	got := svc.BenchSnapshot(0)
	c := got.Run.Changes
	if c[1].T <= 0 || c[1].Limits["stapm-limit"] != 35 || c[1].Limits["fast-limit"] != 45 || c[1].Limits["tctl-temp"] != 85 {
		t.Fatalf("change = %+v", c[1])
	}
	if c[0].Mode != "performance" || c[0].Limits["fast-limit"] != 65 {
		t.Fatalf("start change rewritten: %+v", c[0])
	}
	sum := st.Get().BenchHistory[0]
	if sum.ID != run.ID || len(sum.Changes) != 2 || sum.Changes[1].Mode != "balance" || len(got.Summary.Changes) != 2 {
		t.Fatalf("history changes = %+v", sum.Changes)
	}
	if len(sum.Segments) != 2 || sum.Segments[0].Mode != "performance" || sum.Segments[1].Mode != "balance" ||
		sum.Segments[0].To != c[1].T || sum.Segments[1].From != c[1].T || sum.Segments[1].Limits["fast-limit"] != 45 {
		t.Fatalf("segments = %+v", sum.Segments)
	}
	if sum.Segments[0].Score == nil || sum.Segments[1].AvgTctlC == nil || *sum.Segments[1].AvgTctlC != 60 {
		t.Fatalf("segment values = %+v / %+v", sum.Segments[0], sum.Segments[1])
	}
}

func TestBenchWithoutChangesHasOnlyStartEvent(t *testing.T) {
	svc, st := benchService(t, newBoard())
	if _, err := svc.ApplyPreset(ctx, "balance"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.BenchStart(ctx, bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 10}); err != nil {
		t.Fatal(err)
	}
	waitBench(t, svc)
	sum := st.Get().BenchHistory[0]
	if len(sum.Changes) != 1 || sum.Changes[0].Mode != "balance" || len(sum.Segments) != 0 {
		t.Fatalf("changes = %+v segments = %+v", sum.Changes, sum.Segments)
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("condition not reached")
}
